package web

import (
	"context"
	"encoding/json"
	"fmt"
	"log"
	"net"
	"net/http"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/AbuDhabi/signal-local-web/internal/config"
	"github.com/AbuDhabi/signal-local-web/internal/signal"
	"github.com/AbuDhabi/signal-local-web/internal/store"
)

// Server wires the HTTP API, the static UI, and the signal-cli daemon
// event feed. All requests must come from a loopback address; the
// server only ever binds a loopback address (enforced in config.Validate).
//
// The handlers live in server.go (setup, status), directory.go (names,
// chat list, groups), messages.go and files.go.
type Server struct {
	cfg    *config.Config
	client signal.Client
	store  *store.Store

	runCtx     context.Context // set by Run before anything else starts
	eventsOnce sync.Once

	subsMu sync.Mutex
	subs   map[chan broadcastEvent]struct{}

	accountMu   sync.Mutex
	accountName string // the configured account; changes after link/verify
	linkWatched bool   // a goroutine follows the running link attempt
	linkError   string // why a finished link could not be used

	directory directory

	sendMu            sync.Mutex
	lastSendTimestamp int64

	avatarMu sync.Mutex
	avatars  map[string]picture // by chat id
	// avatarSlots limits how many pictures are asked for at a time.
	avatarSlots chan struct{}
}

// broadcastEvent tells the page what to refresh. It never carries
// message content.
type broadcastEvent struct {
	// Kind is "chat" (messages of ChatID changed), "names" (contacts or
	// groups changed), "picture" (ChatID has another one), "status" (see
	// /api/status) or "typing".
	Kind   string `json:"kind"`
	ChatID string `json:"chat_id,omitempty"`
	// New means that a new message arrived that deserves a notification.
	New    bool   `json:"new,omitempty"`
	Author string `json:"author,omitempty"` // who is typing
	Typing bool   `json:"typing,omitempty"` // started or stopped
}

func New(cfg *config.Config, client signal.Client, st *store.Store) *Server {
	s := &Server{
		cfg: cfg, client: client, store: st, accountName: cfg.Account,
		subs:    map[chan broadcastEvent]struct{}{},
		avatars: map[string]picture{}, avatarSlots: make(chan struct{}, 4),
	}
	s.directory.asked = map[string]time.Time{}
	if uuid := st.OwnUUID(cfg.Account); uuid != "" {
		client.SetOwnUUID(uuid)
	}
	return s
}

func (s *Server) Handler() http.Handler {
	mux := http.NewServeMux()
	mux.HandleFunc("/", s.handleIndex)
	mux.HandleFunc("/static/", s.handleStatic)
	for path, h := range map[string]http.HandlerFunc{
		"/api/health":        s.handleHealth,
		"/api/status":        s.handleStatus,
		"/api/link/status":   s.handleLinkStatus,
		"/api/devices":       s.handleDevices,
		"/api/conversations": s.handleConversations,
		"/api/messages":      s.handleMessages,
		"/api/contacts":      s.handleContacts,
		"/api/groups":        s.handleGroups,
		"/api/user-status":   s.handleUserStatus,
		"/api/attachment":    s.handleAttachment,
		"/api/avatar":        s.handleAvatar,
		"/api/chat-details":  s.handleChatDetails,
		"/api/search":        s.handleSearch,
		"/api/events":        s.handleEvents,
	} {
		mux.HandleFunc(path, only(http.MethodGet, h))
	}
	for path, h := range map[string]http.HandlerFunc{
		"/api/register":    s.handleRegister,
		"/api/verify":      s.handleVerify,
		"/api/link":        s.handleLink,
		"/api/link/cancel": s.handleLinkCancel,
		"/api/read":        s.handleRead,
		"/api/retry":       s.handleRetry,
		"/api/typing":      s.handleTyping,
		"/api/upload":      s.handleUpload,
		"/api/react":       s.handleReact,
		"/api/edit":        s.handleEdit,
		"/api/delete":      s.handleDelete,
		"/api/block":       s.handleBlock,
		"/api/group":       s.handleGroup,
		"/api/send":        s.handleSend,
	} {
		mux.HandleFunc(path, only(http.MethodPost, h))
	}
	mux.HandleFunc("/api/chat-state", s.handleChatState) // GET and POST
	return s.middleware(mux)
}

func only(method string, h http.HandlerFunc) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		if r.Method != method && !(method == http.MethodGet && r.Method == http.MethodHead) {
			writeError(w, http.StatusMethodNotAllowed, "method not allowed")
			return
		}
		h(w, r)
	}
}

// Run starts the background work and the HTTP listener. It blocks until
// ctx is cancelled.
func (s *Server) Run(ctx context.Context) error {
	s.runCtx = ctx
	s.store.RemoveUnusedFiles(24 * time.Hour)
	go every(ctx, 5*time.Second, s.purgeExpired)
	go every(ctx, 2*time.Second, s.daemonWatcher())
	s.startEvents()
	srv := &http.Server{Addr: s.cfg.Addr, Handler: s.Handler()}
	go func() {
		<-ctx.Done()
		_ = srv.Shutdown(context.Background())
	}()
	log.Printf("signal-local-web listening on http://%s (loopback only)", s.cfg.Addr)
	return srv.ListenAndServe()
}

// every calls f now and then again and again until ctx ends.
func every(ctx context.Context, interval time.Duration, f func()) {
	ticker := time.NewTicker(interval)
	defer ticker.Stop()
	for ctx.Err() == nil {
		f()
		select {
		case <-ctx.Done():
		case <-ticker.C:
		}
	}
}

// operation returns the context for a call to signal-cli on the user's
// behalf. It does not depend on the browser's request: closing the tab
// must not break off a send.
func (s *Server) operation() (context.Context, context.CancelFunc) {
	ctx := s.runCtx
	if ctx == nil { // not started with Run (tests)
		ctx = context.Background()
	}
	return context.WithTimeout(ctx, 5*time.Minute)
}

func (s *Server) purgeExpired() {
	chats, err := s.store.PurgeExpired(time.Now().UnixMilli())
	logStoreError(err)
	for _, chatID := range chats {
		s.broadcast(broadcastEvent{Kind: "chat", ChatID: chatID})
	}
}

// daemonWatcher returns a function that checks on the daemon. It loads
// contacts and groups when the daemon comes up, finds out our own UUID
// and tells the page when the connection state changes.
func (s *Server) daemonWatcher() func() {
	wasUp, lastState := false, ""
	var lookedUp time.Time
	return func() {
		up := s.client.Available()
		state, _ := s.client.DaemonState()
		if up && !wasUp {
			s.reloadDirectory()
		}
		if up != wasUp || state != lastState {
			s.broadcast(broadcastEvent{Kind: "status"})
		}
		wasUp, lastState = up, state
		// Normally the contact list has it. Asking Signal's servers is
		// rate limited.
		if account := s.account(); up && account != "" && s.client.OwnUUID() == "" && time.Since(lookedUp) > time.Minute {
			lookedUp = time.Now()
			ctx, cancel := s.operation()
			defer cancel()
			if st, err := s.client.GetUserStatus(ctx, account); err != nil {
				log.Printf("look up own account: %v", err)
			} else {
				s.adoptOwnUUID(st.UUID)
			}
		}
	}
}

// adoptOwnUUID records our own UUID once it is known.
func (s *Server) adoptOwnUUID(uuid string) {
	if uuid == "" || uuid == s.client.OwnUUID() {
		return
	}
	s.client.SetOwnUUID(uuid)
	_, err := s.store.SetOwnUUID(s.account(), uuid)
	logStoreError(err)
	s.broadcast(broadcastEvent{Kind: "names"})
}

// ownID is how our own messages are signed: our UUID, or the phone
// number as long as that is not known.
func (s *Server) ownID() string {
	if uuid := s.client.OwnUUID(); uuid != "" {
		return uuid
	}
	return s.account()
}

func (s *Server) account() string {
	s.accountMu.Lock()
	defer s.accountMu.Unlock()
	return s.accountName
}

// startEvents starts the daemon event feed once, if an account is
// configured. Called at startup and again after a link/verify.
func (s *Server) startEvents() {
	if s.account() == "" || s.runCtx == nil {
		return
	}
	s.eventsOnce.Do(func() {
		go func() {
			err := s.client.SubscribeEvents(s.runCtx, s.store.LastEventID(), s.handleEnvelope)
			if s.runCtx.Err() == nil {
				log.Printf("events feed stopped: %v", err)
			}
		}()
	})
}

// handleEnvelope applies one daemon event and tells the page.
func (s *Server) handleEnvelope(id string, env signal.Envelope) {
	now := time.Now().UnixMilli()
	if env.SyncMessage != nil {
		s.adoptOwnUUID(env.SourceUUID) // sync messages come from ourselves
	}
	result, err := s.store.ApplyEvent(id, env, s.ownID(), now)
	logStoreError(err)
	for _, chatID := range result.Chats {
		event := broadcastEvent{Kind: "chat", ChatID: chatID}
		if m := result.New; m != nil && m.ChatID == chatID {
			// Not for what was replayed after a while offline.
			event.New = now-m.Timestamp < 2*60*1000 && !s.store.GetChatState(chatID).Muted
		}
		s.broadcast(event)
	}
	author := env.SourceUUID
	if author == "" {
		author = env.SourceNumber
	}
	if t := env.Typing; t != nil && author != "" && now-t.Timestamp < 15*1000 {
		chatID := author
		if t.GroupID != "" {
			chatID = signal.GroupChatID(t.GroupID)
		}
		s.broadcast(broadcastEvent{Kind: "typing", ChatID: chatID, Author: author, Typing: t.Action == "STARTED"})
	}
	chatID := signal.ChatIDForEnvelope(env)
	if result.Reload || s.directory.unknown(author) || (signal.IsGroupChat(chatID) && s.directory.unknown(chatID)) {
		go s.reloadDirectory()
	}
}

// activateAccount saves a freshly linked/verified account to
// settings.json, adopts it, and starts the daemon and event feed — so
// setup ends in the chat list without a restart.
func (s *Server) activateAccount(account string) error {
	if account == "" {
		return fmt.Errorf("signal-cli did not say which account this is")
	}
	if account != s.account() {
		if err := s.cfg.SaveAccount(account); err != nil {
			return fmt.Errorf("could not save the account: %w", err)
		}
		s.accountMu.Lock()
		s.accountName = account
		s.accountMu.Unlock()
		s.client.SetAccount(account)
		s.client.SetOwnUUID(s.store.OwnUUID(account))
	}
	if s.runCtx != nil {
		_ = s.client.StartDaemon(s.runCtx)
		s.startEvents()
	}
	s.broadcast(broadcastEvent{Kind: "status"})
	return nil
}

// broadcast sends an event to every open page. One that does not keep
// up is disconnected: it then connects again and refreshes everything.
func (s *Server) broadcast(event broadcastEvent) {
	s.subsMu.Lock()
	defer s.subsMu.Unlock()
	for ch := range s.subs {
		select {
		case ch <- event:
		default:
			delete(s.subs, ch)
			close(ch)
		}
	}
}

// handleEvents streams a Server-Sent Events feed of broadcastEvents.
// The page fetches what changed through the other endpoints.
func (s *Server) handleEvents(w http.ResponseWriter, r *http.Request) {
	flusher, ok := w.(http.Flusher)
	if !ok {
		writeError(w, http.StatusInternalServerError, "SSE unsupported")
		return
	}
	ch := make(chan broadcastEvent, 64)
	s.subsMu.Lock()
	s.subs[ch] = struct{}{}
	s.subsMu.Unlock()
	defer func() {
		s.subsMu.Lock()
		delete(s.subs, ch)
		s.subsMu.Unlock()
	}()
	w.Header().Set("Content-Type", "text/event-stream")
	w.Header().Set("Cache-Control", "no-cache")
	fmt.Fprint(w, "retry: 2000\n\n")
	flusher.Flush()
	for {
		select {
		case <-r.Context().Done():
			return
		case event, open := <-ch:
			if !open {
				return
			}
			data, _ := json.Marshal(event)
			fmt.Fprintf(w, "data: %s\n\n", data)
			flusher.Flush()
		}
	}
}

// middleware enforces loopback-only access and (when configured) a
// bearer token for API routes, plus basic security headers.
func (s *Server) middleware(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if !isLoopbackRequest(r) {
			http.Error(w, "Forbidden: loopback only", http.StatusForbidden)
			return
		}
		if strings.HasPrefix(r.URL.Path, "/api/") {
			if isCrossSiteAPIRequest(r) {
				http.Error(w, "Forbidden: cross-site API request", http.StatusForbidden)
				return
			}
			if r.Method == http.MethodPost {
				if r.URL.Path == "/api/upload" {
					// Uploads are multipart and up to 100 MB
					// (roadmap 4.5).
					r.Body = http.MaxBytesReader(w, r.Body, 100<<20+1<<20)
				} else {
					if !strings.HasPrefix(strings.ToLower(r.Header.Get("Content-Type")), "application/json") {
						writeJSON(w, http.StatusBadRequest, map[string]string{"error": "Content-Type must be application/json"})
						return
					}
					// 128 KB bounds the body while allowing a 64 KB
					// message plus JSON overhead (roadmap 2.6).
					r.Body = http.MaxBytesReader(w, r.Body, 128<<10)
				}
			}
		}
		if strings.HasPrefix(r.URL.Path, "/api/") && r.URL.Path != "/api/health" && s.cfg.Token != "" {
			if !hasToken(r, s.cfg.Token) {
				writeJSON(w, http.StatusUnauthorized, map[string]string{"error": "unauthorized"})
				return
			}
		}
		w.Header().Set("X-Content-Type-Options", "nosniff")
		w.Header().Set("X-Frame-Options", "DENY")
		w.Header().Set("Referrer-Policy", "no-referrer")
		// blob: is allowed for attachment previews (roadmap 4.5).
		w.Header().Set("Content-Security-Policy", "default-src 'self'; img-src 'self' blob:; media-src 'self' blob:")
		next.ServeHTTP(w, r)
	})
}

func isLoopbackRequest(r *http.Request) bool {
	host := r.Host
	if h, _, err := net.SplitHostPort(host); err == nil {
		host = h
	}
	// Host header must also be loopback when present; this blocks DNS
	// rebinding attempts where a public name resolves to 127.0.0.1.
	if host != "" && host != "localhost" {
		ip := net.ParseIP(host)
		if ip == nil || !ip.IsLoopback() {
			return false
		}
	}
	ip, _, err := net.SplitHostPort(r.RemoteAddr)
	if err != nil {
		return false
	}
	parsed := net.ParseIP(ip)
	return parsed != nil && parsed.IsLoopback()
}

// isCrossSiteAPIRequest reports whether an /api/ request looks like
// it came from another website: a foreign Origin, or a
// Sec-Fetch-Site that is neither same-origin nor none (e.g. a
// cross-site POST from a page the user merely visited).
func isCrossSiteAPIRequest(r *http.Request) bool {
	if origin := r.Header.Get("Origin"); origin != "" &&
		origin != "http://"+r.Host && origin != "https://"+r.Host {
		return true
	}
	if site := r.Header.Get("Sec-Fetch-Site"); site != "" &&
		site != "same-origin" && site != "none" {
		return true
	}
	return false
}

func hasToken(r *http.Request, token string) bool {
	if auth := r.Header.Get("Authorization"); auth == "Bearer "+token {
		return true
	}
	return r.Header.Get("X-Token") == token
}

// --- handlers ---

func (s *Server) handleIndex(w http.ResponseWriter, r *http.Request) {
	if r.URL.Path != "/" {
		http.NotFound(w, r)
		return
	}
	data, err := staticFS.ReadFile("static/index.html")
	if err != nil {
		http.Error(w, "UI not embedded", http.StatusInternalServerError)
		return
	}
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	w.Write(data)
}

func (s *Server) handleStatic(w http.ResponseWriter, r *http.Request) {
	name := strings.TrimPrefix(r.URL.Path, "/static/")
	if name == "" || strings.Contains(name, "..") {
		http.NotFound(w, r)
		return
	}
	data, err := staticFS.ReadFile("static/" + name)
	if err != nil {
		http.NotFound(w, r)
		return
	}
	ct := "text/plain; charset=utf-8"
	switch {
	case strings.HasSuffix(name, ".css"):
		ct = "text/css; charset=utf-8"
	case strings.HasSuffix(name, ".js"):
		ct = "text/javascript; charset=utf-8"
	case strings.HasSuffix(name, ".svg"):
		ct = "image/svg+xml"
	}
	w.Header().Set("Content-Type", ct)
	w.Write(data)
}

func (s *Server) handleHealth(w http.ResponseWriter, _ *http.Request) {
	writeJSON(w, http.StatusOK, map[string]any{"status": "ok"})
}

func (s *Server) handleStatus(w http.ResponseWriter, _ *http.Request) {
	state, detail := s.client.DaemonState()
	writeJSON(w, http.StatusOK, map[string]any{
		"account":            s.account(),
		"ownUuid":            s.client.OwnUUID(),
		"signalCliCommand":   strings.Join(s.cfg.CLICommand, " "),
		"signalCliDaemon":    s.cfg.RPCAddr,
		"signalCliAvailable": s.client.Available(),
		"daemonState":        state,
		"daemonDetail":       detail,
		"storePath":          filepath.Join(s.cfg.DataDir, "messages.json"),
	})
}

func (s *Server) handleRegister(w http.ResponseWriter, r *http.Request) {
	var req struct {
		Number  string `json:"number"`
		Captcha string `json:"captcha,omitempty"`
	}
	if !readJSON(w, r, &req) {
		return
	}
	if err := s.client.Register(r.Context(), req.Number, req.Captcha); err != nil {
		writeError(w, http.StatusBadGateway, err.Error())
		return
	}
	writeJSON(w, http.StatusOK, map[string]string{"status": "registered", "number": req.Number})
}

func (s *Server) handleVerify(w http.ResponseWriter, r *http.Request) {
	var req struct {
		PIN string `json:"pin"`
	}
	if !readJSON(w, r, &req) {
		return
	}
	if err := s.client.Verify(r.Context(), req.PIN); err != nil {
		writeError(w, http.StatusBadGateway, err.Error())
		return
	}
	// Verify uses the just-registered number, or the configured one.
	account := s.client.RegisteredNumber()
	if account == "" {
		account = s.account()
	}
	if err := s.activateAccount(account); err != nil {
		writeError(w, http.StatusInternalServerError, err.Error())
		return
	}
	writeJSON(w, http.StatusOK, map[string]string{"status": "verified"})
}

// handleLink starts `signal-cli link` for an existing account (phone /
// Signal Desktop) and returns the sgnl://linkdevice URI to scan with
// the Signal app. The rest happens in the background, also when the
// page is closed; /api/link/status tells how it is going.
func (s *Server) handleLink(w http.ResponseWriter, r *http.Request) {
	var req struct {
		Name string `json:"name"`
	}
	if !readJSON(w, r, &req) {
		return
	}
	uri, qr, err := s.client.StartLink(req.Name)
	if err != nil {
		writeError(w, http.StatusBadGateway, err.Error())
		return
	}
	s.accountMu.Lock()
	if !s.linkWatched {
		s.linkWatched, s.linkError = true, ""
		go s.finishLink()
	}
	s.accountMu.Unlock()
	writeJSON(w, http.StatusOK, map[string]string{"status": "linking", "uri": uri, "qr": qr})
}

// handleLinkCancel ends a link attempt. The daemon is stopped for as
// long as one runs.
func (s *Server) handleLinkCancel(w http.ResponseWriter, _ *http.Request) {
	s.client.CancelLink()
	writeJSON(w, http.StatusOK, map[string]string{"status": "ok"})
}

// finishLink waits for the end of a link attempt and then starts using
// the account.
func (s *Server) finishLink() {
	st := s.client.LinkStatus()
	for ; st.State == "linking"; st = s.client.LinkStatus() {
		time.Sleep(200 * time.Millisecond)
	}
	problem := ""
	if st.State == "linked" {
		if err := s.activateAccount(st.Account); err != nil {
			log.Printf("warning: linked, but %v", err)
			problem = err.Error()
		}
	}
	s.accountMu.Lock()
	defer s.accountMu.Unlock()
	s.linkWatched, s.linkError = false, problem
}

func (s *Server) handleLinkStatus(w http.ResponseWriter, _ *http.Request) {
	st := s.client.LinkStatus()
	s.accountMu.Lock()
	defer s.accountMu.Unlock()
	if st.State == "linked" && s.linkWatched {
		st.State = "linking" // the account is not in use yet
	} else if st.State == "linked" && s.linkError != "" {
		st.State, st.Detail = "failed", s.linkError
	}
	writeJSON(w, http.StatusOK, st)
}

func (s *Server) handleDevices(w http.ResponseWriter, r *http.Request) {
	devs, err := s.client.Devices(r.Context())
	if err != nil {
		writeError(w, http.StatusBadGateway, err.Error())
		return
	}
	writeJSON(w, http.StatusOK, devs)
}

// --- helpers ---

func writeJSON(w http.ResponseWriter, status int, v any) {
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(v)
}

func writeError(w http.ResponseWriter, status int, message string) {
	writeJSON(w, status, map[string]string{"error": message})
}

// readJSON decodes the request body, or answers with an error and
// returns false.
func readJSON(w http.ResponseWriter, r *http.Request, dst any) bool {
	dec := json.NewDecoder(r.Body)
	dec.DisallowUnknownFields()
	err := dec.Decode(dst)
	if err == nil {
		return true
	}
	if isTooLarge(err) {
		writeError(w, http.StatusRequestEntityTooLarge, "too long")
	} else {
		writeError(w, http.StatusBadRequest, "invalid JSON")
	}
	return false
}

// isTooLarge recognizes http.MaxBytesReader's error (Go 1.18 has no type
// for it).
func isTooLarge(err error) bool {
	return err != nil && strings.Contains(err.Error(), "http: request body too large")
}

// chatIDParam returns the chat_id query parameter, or answers with an
// error and returns "".
func chatIDParam(w http.ResponseWriter, r *http.Request) string {
	chatID := r.URL.Query().Get("chat_id")
	if chatID == "" {
		writeError(w, http.StatusBadRequest, "chat_id query parameter required")
	}
	return chatID
}

// intParam returns a numeric query parameter, 0 when absent or invalid.
func intParam(r *http.Request, name string) int64 {
	n, err := strconv.ParseInt(r.URL.Query().Get(name), 10, 64)
	if err != nil || n < 0 {
		return 0
	}
	return n
}

func logStoreError(err error) {
	if err != nil {
		log.Printf("warning: could not save the message history: %v", err)
	}
}
