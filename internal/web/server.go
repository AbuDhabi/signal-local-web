package web

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"io"
	"log"
	"net"
	"net/http"
	"os"
	"path/filepath"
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
type Server struct {
	cfg    *config.Config
	client signal.Client
	store  *store.Store

	mu   sync.Mutex
	subs map[chan broadcastEvent]struct{}

	contactsMu    sync.Mutex
	contacts      map[string]signal.Contact // by UUID
	contactsByNo  map[string]signal.Contact // by phone number
	groups        map[string]signal.Group   // by group id (no "group:" prefix)
	syncRequested bool                      // sendSyncRequest sent once when contacts came back empty

	sendMu                sync.Mutex
	lastSendTimestamp     int64 // highest send timestamp ever returned
	lastReturnedTimestamp int64 // last send timestamp returned

	runCtx     context.Context // set by Run; used to start daemon/events after setup
	eventsOnce sync.Once

	avatarMu   sync.Mutex
	avatars    map[string][]byte // chat id -> avatar bytes (cached)
	avatarMiss map[string]bool   // chats with no avatar (cached misses)
}

// broadcastEvent is one UI refresh hint: which chat changed
// ("" = everything changed, e.g. after a reconnect).
type broadcastEvent struct {
	ChatID       string `json:"chat_id,omitempty"`
	TypingAuthor string `json:"typing_author,omitempty"`
	TypingAction string `json:"typing_action,omitempty"` // "STARTED" / "STOPPED"
}

func New(cfg *config.Config, client signal.Client, st *store.Store) *Server {
	return &Server{
		cfg: cfg, client: client, store: st, subs: map[chan broadcastEvent]struct{}{},
		contacts: map[string]signal.Contact{}, contactsByNo: map[string]signal.Contact{},
		groups:  map[string]signal.Group{},
		avatars: map[string][]byte{}, avatarMiss: map[string]bool{},
	}
}

func (s *Server) Handler() http.Handler {
	mux := http.NewServeMux()
	mux.HandleFunc("/", s.handleIndex)
	mux.HandleFunc("/static/", s.handleStatic)
	mux.HandleFunc("/api/health", s.handleHealth)
	mux.HandleFunc("/api/status", s.handleStatus)
	mux.HandleFunc("/api/register", s.handleRegister)
	mux.HandleFunc("/api/verify", s.handleVerify)
	mux.HandleFunc("/api/link", s.handleLink)
	mux.HandleFunc("/api/link/status", s.handleLinkStatus)
	mux.HandleFunc("/api/devices", s.handleDevices)
	mux.HandleFunc("/api/conversations", s.handleConversations)
	mux.HandleFunc("/api/messages", s.handleMessages)
	mux.HandleFunc("/api/chat-state", s.handleChatState)
	mux.HandleFunc("/api/contacts", s.handleContacts)
	mux.HandleFunc("/api/user-status", s.handleUserStatus)
	mux.HandleFunc("/api/read", s.handleRead)
	mux.HandleFunc("/api/retry", s.handleRetry)
	mux.HandleFunc("/api/typing", s.handleTyping)
	mux.HandleFunc("/api/attachment", s.handleAttachment)
	mux.HandleFunc("/api/upload", s.handleUpload)
	mux.HandleFunc("/api/react", s.handleReact)
	mux.HandleFunc("/api/edit", s.handleEdit)
	mux.HandleFunc("/api/delete", s.handleDelete)
	mux.HandleFunc("/api/avatar", s.handleAvatar)
	mux.HandleFunc("/api/chat-details", s.handleChatDetails)
	mux.HandleFunc("/api/block", s.handleBlock)
	mux.HandleFunc("/api/group", s.handleGroup)
	mux.HandleFunc("/api/search", s.handleSearch)
	mux.HandleFunc("/api/send", s.handleSend)
	mux.HandleFunc("/api/events", s.handleEvents)
	return s.middleware(mux)
}

// Run starts the HTTP listener and, when an account is configured,
// consumes the daemon's /api/v1/events SSE feed (replacing polling).
// It blocks until ctx is cancelled.
func (s *Server) Run(ctx context.Context) error {
	s.runCtx = ctx
	// Purge expired disappearing messages at startup, then hourly
	// (roadmap 4.9).
	if s.store.PurgeExpired(time.Now().UnixMilli()) > 0 {
		s.broadcast("")
	}
	go func() {
		ticker := time.NewTicker(60 * time.Second)
		defer ticker.Stop()
		for {
			select {
			case <-ctx.Done():
				return
			case <-ticker.C:
				if s.store.PurgeExpired(time.Now().UnixMilli()) > 0 {
					s.broadcast("")
				}
			}
		}
	}()
	s.startEvents()
	srv := &http.Server{Addr: s.cfg.Addr, Handler: s.Handler()}
	go func() {
		<-ctx.Done()
		_ = srv.Shutdown(context.Background())
	}()
	log.Printf("signal-local-web listening on http://%s (loopback only)", s.cfg.Addr)
	return srv.ListenAndServe()
}

// startEvents starts the daemon event feed once, if an account is
// configured. Called at startup and again after a link/verify.
func (s *Server) startEvents() {
	if s.cfg.Account == "" || s.runCtx == nil {
		return
	}
	s.eventsOnce.Do(func() {
		go func() {
			s.loadContactsGroups(s.runCtx)
			if err := s.client.SubscribeEvents(s.runCtx, func(env signal.Envelope) {
				ownUUID, _ := s.client.OwnUUID(s.runCtx)
				result, err := s.store.ApplyEnvelope(env, ownUUID)
				if err != nil {
					log.Printf("apply envelope: %v", err)
				}
				if env.Typing != nil && env.Typing.Action != "" {
					chatID := env.Typing.GroupID
					if chatID != "" {
						chatID = signal.GroupChatID(chatID)
					} else {
						chatID = env.SourceUUID
					}
					if chatID != "" {
						s.broadcastTyping(chatID, env.SourceUUID, env.Typing.Action)
					}
				}
				if result.Changed {
					s.broadcast(result.ChatID)
				}
				if result.ReloadContacts || result.ReloadGroups ||
					(env.SourceUUID != "" && env.SourceUUID != ownUUID && !s.hasContact(env.SourceUUID)) {
					go s.loadContactsGroups(s.runCtx)
				}
			}); err != nil && s.runCtx.Err() == nil {
				log.Printf("events feed stopped: %v", err)
			}
		}()
	})
}

// activateAccount persists a freshly linked/verified account to
// settings.json, adopts it in memory, and starts the daemon and
// event feed — so setup ends in the chat list without a restart.
func (s *Server) activateAccount(account string) {
	if account == "" || account == s.cfg.Account {
		return
	}
	if err := s.cfg.SaveAccount(account); err != nil {
		log.Printf("warning: failed to save account %q: %v", account, err)
	}
	s.cfg.Account = account
	if s.runCtx != nil {
		_ = s.client.StartDaemon(s.runCtx)
		s.startEvents()
	}
}

// loadContactsGroups refreshes the contacts/groups cache from
// the daemon. If contacts come back empty, sendSyncRequest is
// called once (the phone then sends them, triggering a reload).
// Errors are logged, never fatal: the chat list still works
// with UUIDs as names.
func (s *Server) loadContactsGroups(ctx context.Context) {
	contacts, err := s.client.Contacts(ctx, true)
	if err != nil {
		log.Printf("load contacts: %v", err)
		return
	}
	groups, err := s.client.Groups(ctx)
	if err != nil {
		log.Printf("load groups: %v", err)
	}
	s.contactsMu.Lock()
	s.contacts = map[string]signal.Contact{}
	s.contactsByNo = map[string]signal.Contact{}
	for _, c := range contacts {
		if c.UUID != "" {
			s.contacts[c.UUID] = c
		}
		if c.Number != "" {
			s.contactsByNo[c.Number] = c
		}
	}
	s.groups = map[string]signal.Group{}
	for _, g := range groups {
		if g.ID != "" {
			s.groups[g.ID] = g
		}
	}
	needSync := len(contacts) == 0 && !s.syncRequested
	if needSync {
		s.syncRequested = true
	}
	s.contactsMu.Unlock()
	if needSync {
		if err := s.client.SendSyncRequest(ctx); err != nil {
			log.Printf("sendSyncRequest: %v", err)
		}
	}
}

func (s *Server) hasContact(uuid string) bool {
	s.contactsMu.Lock()
	defer s.contactsMu.Unlock()
	_, ok := s.contacts[uuid]
	return ok
}

func (s *Server) lookupContact(chatID string) (signal.Contact, bool) {
	s.contactsMu.Lock()
	defer s.contactsMu.Unlock()
	if c, ok := s.contacts[chatID]; ok {
		return c, true
	}
	c, ok := s.contactsByNo[chatID]
	return c, ok
}

func (s *Server) lookupGroup(groupID string) (signal.Group, bool) {
	s.contactsMu.Lock()
	defer s.contactsMu.Unlock()
	g, ok := s.groups[groupID]
	return g, ok
}

// broadcast tells UI subscribers which chat changed (""
// means everything changed). The UI refreshes only that part.
func (s *Server) broadcast(chatID string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	for ch := range s.subs {
		select {
		case ch <- broadcastEvent{ChatID: chatID}:
		default: // drop if client is slow; next poll will retry
		}
	}
}

// broadcastTyping tells UI subscribers that someone is typing
// (or stopped), without touching stored messages.
func (s *Server) broadcastTyping(chatID, author, action string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	for ch := range s.subs {
		select {
		case ch <- broadcastEvent{ChatID: chatID, TypingAuthor: author, TypingAction: action}:
		default:
		}
	}
}

// handleTyping forwards an outgoing typing indicator to the daemon.
func (s *Server) handleTyping(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		methodNotAllowed(w)
		return
	}
	var req struct {
		ChatID string `json:"chat_id"`
		Stop   bool   `json:"stop"`
	}
	if err := decodeJSON(r, &req); err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "invalid JSON"})
		return
	}
	if req.ChatID == "" {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "chat_id is required"})
		return
	}
	if err := s.client.SendTyping(r.Context(), req.ChatID, req.Stop); err != nil {
		writeJSON(w, http.StatusBadGateway, map[string]string{"error": err.Error()})
		return
	}
	writeJSON(w, http.StatusOK, map[string]string{"status": "ok"})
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
	case strings.HasSuffix(name, ".html"):
		ct = "text/html; charset=utf-8"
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
		"account":            s.cfg.Account,
		"signalCliCommand":   strings.Join(s.cfg.CLICommand, " "),
		"signalCliDaemon":    s.cfg.RPCAddr,
		"signalCliAvailable": s.client.Available(),
		"daemonState":        state,
		"daemonDetail":       detail,
		"storePath":          filepathJoin(s.cfg.DataDir, "messages.json"),
	})
}

func (s *Server) handleRegister(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		methodNotAllowed(w)
		return
	}
	var req struct {
		Number  string `json:"number"`
		Captcha string `json:"captcha,omitempty"`
	}
	if err := decodeJSON(r, &req); err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "invalid JSON"})
		return
	}
	if err := s.client.Register(r.Context(), req.Number, req.Captcha); err != nil {
		writeJSON(w, http.StatusBadGateway, map[string]string{"error": err.Error()})
		return
	}
	writeJSON(w, http.StatusOK, map[string]string{"status": "registered", "number": req.Number})
}

func (s *Server) handleVerify(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		methodNotAllowed(w)
		return
	}
	var req struct {
		PIN string `json:"pin"`
	}
	if err := decodeJSON(r, &req); err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "invalid JSON"})
		return
	}
	if err := s.client.Verify(r.Context(), req.PIN); err != nil {
		writeJSON(w, http.StatusBadGateway, map[string]string{"error": err.Error()})
		return
	}
	// Verify uses the just-registered number; adopt it without a restart.
	s.activateAccount(s.client.RegisteredNumber())
	writeJSON(w, http.StatusOK, map[string]string{"status": "verified"})
}

// handleLink starts `signal-cli link` for an existing account (phone /
// Signal Desktop) and returns the sgnl://linkdevice URI to scan with
// the Signal app. The link subprocess keeps waiting in the background;
// poll /api/link/status until it reports "linked".
func (s *Server) handleLink(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		methodNotAllowed(w)
		return
	}
	var req struct {
		Name string `json:"name"`
	}
	if err := decodeJSON(r, &req); err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "invalid JSON"})
		return
	}
	uri, qr, err := s.client.StartLink(req.Name)
	if err != nil {
		writeJSON(w, http.StatusBadGateway, map[string]string{"error": err.Error()})
		return
	}
	resp := map[string]string{"status": "linking", "uri": uri}
	if qr != "" {
		resp["qr"] = qr
	}
	writeJSON(w, http.StatusOK, resp)
}

func (s *Server) handleLinkStatus(w http.ResponseWriter, _ *http.Request) {
	st := s.client.LinkStatus()
	if st.State == "linked" && st.Account != "" {
		s.activateAccount(st.Account)
	}
	writeJSON(w, http.StatusOK, st)
}

func (s *Server) handleDevices(w http.ResponseWriter, r *http.Request) {
	devs, err := s.client.Devices(r.Context())
	if err != nil {
		writeJSON(w, http.StatusBadGateway, map[string]string{"error": err.Error()})
		return
	}
	writeJSON(w, http.StatusOK, devs)
}

func (s *Server) handleConversations(w http.ResponseWriter, r *http.Request) {
	// Load contacts/groups lazily when the daemon is up but the
	// cache is still empty (e.g. the daemon came up after
	// startEvents tried).
	s.contactsMu.Lock()
	empty := len(s.contacts) == 0 && len(s.groups) == 0
	s.contactsMu.Unlock()
	if empty && s.client.Available() {
		s.loadContactsGroups(r.Context())
	}
	ownUUID, _ := s.client.OwnUUID(r.Context())
	convs := s.store.Conversations()
	for i := range convs {
		c := &convs[i]
		switch {
		case signal.IsGroupChat(c.ChatID):
			c.Type = "group"
			if g, ok := s.lookupGroup(strings.TrimPrefix(c.ChatID, "group:")); ok && g.Name != "" {
				c.Name = g.Name
			}
		case ownUUID != "" && c.ChatID == ownUUID:
			c.Type = "self"
			c.Name = "Note to Self"
		default:
			c.Type = "direct"
			if contact, ok := s.lookupContact(c.ChatID); ok {
				c.Name = signal.DisplayName(contact)
			}
		}
	}
	writeJSON(w, http.StatusOK, convs)
}

func (s *Server) handleMessages(w http.ResponseWriter, r *http.Request) {
	chatID := r.URL.Query().Get("chat_id")
	if chatID == "" {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "chat_id query parameter required"})
		return
	}
	limit := 100
	if raw := r.URL.Query().Get("limit"); raw != "" {
		if n, err := parseInt(raw); err == nil && n > 0 {
			limit = int(n)
			if limit > 500 {
				limit = 500
			}
		}
	}
	var before int64
	if raw := r.URL.Query().Get("before"); raw != "" {
		if n, err := parseInt(raw); err == nil {
			before = n
		}
	}
	writeJSON(w, http.StatusOK, s.store.MessagesWindow(chatID, limit, before))
}

// handleChatState serves per-chat local state (draft, last read,
// muted/pinned/archived). GET returns it; POST sets the draft
// (composer) or the other flags.
func (s *Server) handleChatState(w http.ResponseWriter, r *http.Request) {
	chatID := r.URL.Query().Get("chat_id")
	if chatID == "" {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "chat_id query parameter required"})
		return
	}
	if r.Method == http.MethodPost {
		var req struct {
			Draft    *string `json:"draft,omitempty"`
			Muted    *bool   `json:"muted,omitempty"`
			Pinned   *bool   `json:"pinned,omitempty"`
			Archived *bool   `json:"archived,omitempty"`
		}
		if err := decodeJSON(r, &req); err != nil {
			writeJSON(w, http.StatusBadRequest, map[string]string{"error": "invalid JSON"})
			return
		}
		state := s.store.GetChatState(chatID)
		state.ChatID = chatID
		if req.Draft != nil {
			state.Draft = *req.Draft
		}
		if req.Muted != nil {
			state.Muted = *req.Muted
		}
		if req.Pinned != nil {
			state.Pinned = *req.Pinned
		}
		if req.Archived != nil {
			state.Archived = *req.Archived
		}
		if err := s.store.SetChatState(chatID, state); err != nil {
			log.Printf("store persist error: %v", err)
		}
		writeJSON(w, http.StatusOK, state)
		return
	}
	if r.Method != http.MethodGet {
		methodNotAllowed(w)
		return
	}
	writeJSON(w, http.StatusOK, s.store.GetChatState(chatID))
}

// handleContacts returns the cached contacts for the new-chat
// panel (loading them first if the cache is empty and the
// daemon is up).
func (s *Server) handleContacts(w http.ResponseWriter, r *http.Request) {
	s.contactsMu.Lock()
	empty := len(s.contacts) == 0
	s.contactsMu.Unlock()
	if empty && s.client.Available() {
		s.loadContactsGroups(r.Context())
	}
	s.contactsMu.Lock()
	out := make([]signal.Contact, 0, len(s.contacts))
	for _, c := range s.contacts {
		out = append(out, c)
	}
	s.contactsMu.Unlock()
	writeJSON(w, http.StatusOK, out)
}

// handleUserStatus looks up a typed phone number with
// getUserStatus (new-chat panel: is it on Signal, and what is
// its UUID?).
func (s *Server) handleUserStatus(w http.ResponseWriter, r *http.Request) {
	number := r.URL.Query().Get("number")
	if number == "" {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "number query parameter required"})
		return
	}
	st, err := s.client.GetUserStatus(r.Context(), number)
	if err != nil {
		writeJSON(w, http.StatusBadGateway, map[string]string{"error": err.Error()})
		return
	}
	writeJSON(w, http.StatusOK, st)
}

// handleRead marks a chat read up to its newest unread incoming
// message and sends a read receipt, one call per author
// (roadmap 4.1). A failed receipt is only logged: the local
// last-read still advances.
func (s *Server) handleRead(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		methodNotAllowed(w)
		return
	}
	var req struct {
		ChatID string `json:"chat_id"`
	}
	if err := decodeJSON(r, &req); err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "invalid JSON"})
		return
	}
	if req.ChatID == "" {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "chat_id is required"})
		return
	}
	unread := s.store.UnreadByAuthor(req.ChatID)
	var max int64
	for author, timestamps := range unread {
		for _, ts := range timestamps {
			if ts > max {
				max = ts
			}
		}
		if err := s.client.SendReceipt(r.Context(), author, timestamps, "read"); err != nil {
			log.Printf("sendReceipt for %s: %v", author, err)
		}
	}
	if max > 0 {
		if err := s.store.MarkRead(req.ChatID, max); err != nil {
			log.Printf("store persist error: %v", err)
		}
		s.broadcast(req.ChatID)
	}
	writeJSON(w, http.StatusOK, map[string]string{"status": "read"})
}

// handleRetry resends a failed outgoing message (roadmap 4.2) with
// a fresh timestamp, replacing the failed entry so the thread shows
// one message.
func (s *Server) handleRetry(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		methodNotAllowed(w)
		return
	}
	var req struct {
		ChatID    string `json:"chat_id"`
		Timestamp int64  `json:"timestamp"`
	}
	if err := decodeJSON(r, &req); err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "invalid JSON"})
		return
	}
	if req.ChatID == "" || req.Timestamp == 0 {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "chat_id and timestamp are required"})
		return
	}
	var old signal.Message
	found := false
	for _, m := range s.store.MessagesFor(req.ChatID) {
		if m.Direction == "outgoing" && m.Status == "failed" && m.Timestamp == req.Timestamp {
			old = m
			found = true
			break
		}
	}
	if !found {
		writeJSON(w, http.StatusNotFound, map[string]string{"error": "no failed message with that timestamp"})
		return
	}
	author := old.Author
	if author == "" {
		author, _ = s.client.OwnUUID(r.Context())
	}
	ts := s.nextSendTimestamp()
	msg := signal.Message{
		ID: signal.MessageID(author, ts), ChatID: req.ChatID, Author: author,
		Text: old.Text, Timestamp: ts, Direction: "outgoing", Status: "sending",
	}
	if _, err := s.store.Add([]signal.Message{msg}); err != nil {
		log.Printf("store persist error: %v", err)
	}
	s.store.Remove(old.ID)
	if err := s.client.SendMessage(r.Context(), req.ChatID, signal.SendRequest{Text: old.Text, Timestamp: msg.Timestamp}); err != nil {
		msg.Status = "failed"
		if err := s.store.Update(msg); err != nil {
			log.Printf("store persist error: %v", err)
		}
		s.broadcast(req.ChatID)
		writeJSON(w, http.StatusBadGateway, map[string]string{"error": err.Error()})
		return
	}
	msg.Status = "sent"
	if err := s.store.Update(msg); err != nil {
		log.Printf("store persist error: %v", err)
	}
	s.broadcast(req.ChatID)
	writeJSON(w, http.StatusOK, map[string]string{"status": "sent"})
}

// inlineAttachmentTypes are the only attachment types served
// inline (roadmap 4.4 security): common raster images, audio
// and video. Everything else — especially HTML and SVG — is a
// download with Content-Disposition: attachment.
var inlineAttachmentTypes = map[string]bool{
	"image/png": true, "image/jpeg": true, "image/gif": true, "image/webp": true,
	"audio/mpeg": true, "audio/ogg": true, "audio/opus": true,
	"audio/wav": true, "audio/x-wav": true,
	"video/mp4": true, "video/webm": true, "video/x-m4v": true,
}

// handleAttachment serves one attachment of a stored message via
// the daemon's getAttachment.
func (s *Server) handleAttachment(w http.ResponseWriter, r *http.Request) {
	msgID := r.URL.Query().Get("message_id")
	idx := 0
	if raw := r.URL.Query().Get("index"); raw != "" {
		if n, err := parseInt(raw); err == nil && n >= 0 {
			idx = int(n)
		}
	}
	if msgID == "" {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "message_id query parameter required"})
		return
	}
	msg, ok := s.store.GetByID(msgID)
	if !ok || idx >= len(msg.Attachments) {
		writeJSON(w, http.StatusNotFound, map[string]string{"error": "attachment not found"})
		return
	}
	att := msg.Attachments[idx]
	data, err := s.client.GetAttachment(r.Context(), att.ID, msg.ChatID)
	if err != nil {
		writeJSON(w, http.StatusBadGateway, map[string]string{"error": err.Error()})
		return
	}
	ct := strings.ToLower(att.ContentType)
	if inlineAttachmentTypes[ct] {
		w.Header().Set("Content-Type", ct)
		w.Header().Set("Content-Length", fmt.Sprint(len(data)))
		w.Write(data)
		return
	}
	name := att.Filename
	if name == "" {
		name = "download"
	}
	w.Header().Set("Content-Type", "application/octet-stream")
	w.Header().Set("Content-Disposition", `attachment; filename="`+sanitizeFilename(name)+`"`)
	w.Header().Set("Content-Length", fmt.Sprint(len(data)))
	w.Write(data)
}

func sanitizeFilename(name string) string {
	var out strings.Builder
	for _, r := range name {
		switch {
		case r == '"' || r == '\\' || r < 0x20:
			continue
		default:
			out.WriteRune(r)
		}
	}
	if out.Len() == 0 {
		return "download"
	}
	return out.String()
}

// handleReact sends a reaction (roadmap 4.7) and updates the
// stored message locally (one reaction per person; a new one
// replaces the old, remove removes it).
func (s *Server) handleReact(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		methodNotAllowed(w)
		return
	}
	var req struct {
		ChatID    string `json:"chat_id"`
		Author    string `json:"author"`
		Timestamp int64  `json:"timestamp"`
		Emoji     string `json:"emoji,omitempty"`
		Remove    bool   `json:"remove"`
	}
	if err := decodeJSON(r, &req); err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "invalid JSON"})
		return
	}
	if req.ChatID == "" || req.Author == "" || req.Timestamp == 0 || (!req.Remove && req.Emoji == "") {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "chat_id, author, timestamp and emoji (unless remove) are required"})
		return
	}
	ownUUID, _ := s.client.OwnUUID(r.Context())
	target, ok := s.store.Lookup(req.Author, req.Timestamp)
	if !ok {
		writeJSON(w, http.StatusNotFound, map[string]string{"error": "message not found"})
		return
	}
	if err := s.client.SendReaction(r.Context(), req.ChatID, req.Emoji, req.Author, req.Timestamp, req.Remove); err != nil {
		writeJSON(w, http.StatusBadGateway, map[string]string{"error": err.Error()})
		return
	}
	kept := make([]signal.ReactionEntry, 0, len(target.Reactions)+1)
	for _, rentry := range target.Reactions {
		if rentry.Author != ownUUID {
			kept = append(kept, rentry)
		}
	}
	if !req.Remove {
		kept = append(kept, signal.ReactionEntry{Author: ownUUID, Emoji: req.Emoji})
	}
	target.Reactions = kept
	if err := s.store.Update(target); err != nil {
		log.Printf("store persist error: %v", err)
	}
	s.broadcast(req.ChatID)
	writeJSON(w, http.StatusOK, map[string]string{"status": "ok"})
}

// editableWithin24h reports whether a message can still be edited
// or deleted for everyone (roadmap 4.8).
func editableWithin24h(timestamp int64) bool {
	return time.Now().UnixMilli()-timestamp <= 24*60*60*1000
}

// handleEdit edits one of our own messages (roadmap 4.8).
// editTimestamp is the timestamp of the latest version.
func (s *Server) handleEdit(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		methodNotAllowed(w)
		return
	}
	var req struct {
		ChatID    string `json:"chat_id"`
		Timestamp int64  `json:"timestamp"`
		Text      string `json:"text"`
	}
	if err := decodeJSON(r, &req); err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "invalid JSON"})
		return
	}
	if req.ChatID == "" || req.Timestamp == 0 || req.Text == "" || len(req.Text) > 64<<10 {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "chat_id, timestamp and text (1-65536 bytes) are required"})
		return
	}
	ownUUID, _ := s.client.OwnUUID(r.Context())
	target, ok := s.store.Lookup(ownUUID, req.Timestamp)
	if !ok || target.Direction != "outgoing" || target.Deleted {
		writeJSON(w, http.StatusNotFound, map[string]string{"error": "own message not found"})
		return
	}
	if !editableWithin24h(target.Timestamp) {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "message is older than 24 hours"})
		return
	}
	latest := target.Timestamp
	if len(target.EditTimestamps) > 0 {
		latest = target.EditTimestamps[len(target.EditTimestamps)-1]
	}
	ts := s.nextSendTimestamp()
	if err := s.client.SendMessage(r.Context(), req.ChatID, signal.SendRequest{
		Text: req.Text, Timestamp: ts, EditTimestamp: latest,
	}); err != nil {
		writeJSON(w, http.StatusBadGateway, map[string]string{"error": err.Error()})
		return
	}
	target.Text = req.Text
	target.EditTimestamps = append(target.EditTimestamps, ts)
	if err := s.store.Update(target); err != nil {
		log.Printf("store persist error: %v", err)
	}
	s.broadcast(req.ChatID)
	writeJSON(w, http.StatusOK, map[string]string{"status": "edited"})
}

// handleDelete deletes a message: "everyone" via remoteDelete
// (author-only), "me" locally only (roadmap 4.8).
func (s *Server) handleDelete(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		methodNotAllowed(w)
		return
	}
	var req struct {
		ChatID    string `json:"chat_id"`
		Timestamp int64  `json:"timestamp"`
		Scope     string `json:"scope"`
	}
	if err := decodeJSON(r, &req); err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "invalid JSON"})
		return
	}
	if req.ChatID == "" || req.Timestamp == 0 || (req.Scope != "everyone" && req.Scope != "me") {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "chat_id, timestamp and scope (everyone|me) are required"})
		return
	}
	ownUUID, _ := s.client.OwnUUID(r.Context())
	target, ok := s.store.Lookup(ownUUID, req.Timestamp)
	if !ok || target.Direction != "outgoing" || target.Deleted {
		writeJSON(w, http.StatusNotFound, map[string]string{"error": "own message not found"})
		return
	}
	if req.Scope == "everyone" {
		if !editableWithin24h(target.Timestamp) {
			writeJSON(w, http.StatusBadRequest, map[string]string{"error": "message is older than 24 hours"})
			return
		}
		if err := s.client.RemoteDelete(r.Context(), req.ChatID, target.Timestamp); err != nil {
			writeJSON(w, http.StatusBadGateway, map[string]string{"error": err.Error()})
			return
		}
		target.Deleted = true
		if err := s.store.Update(target); err != nil {
			log.Printf("store persist error: %v", err)
		}
	} else {
		s.store.Remove(target.ID)
	}
	s.broadcast(req.ChatID)
	writeJSON(w, http.StatusOK, map[string]string{"status": "deleted"})
}

// handleAvatar serves a chat's avatar via getAvatar, cached
// (roadmap 5.1). A missing avatar is a 404 so the UI keeps
// the initials fallback.
func (s *Server) handleAvatar(w http.ResponseWriter, r *http.Request) {
	chatID := r.URL.Query().Get("chat_id")
	if chatID == "" {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "chat_id query parameter required"})
		return
	}
	s.avatarMu.Lock()
	data, ok := s.avatars[chatID]
	missed := s.avatarMiss[chatID]
	s.avatarMu.Unlock()
	if !ok && !missed {
		var err error
		data, err = s.client.GetAvatar(r.Context(), chatID)
		if err != nil || len(data) == 0 {
			s.avatarMu.Lock()
			s.avatarMiss[chatID] = true
			s.avatarMu.Unlock()
			writeJSON(w, http.StatusNotFound, map[string]string{"error": "no avatar"})
			return
		}
		s.avatarMu.Lock()
		s.avatars[chatID] = data
		s.avatarMu.Unlock()
	}
	if missed {
		writeJSON(w, http.StatusNotFound, map[string]string{"error": "no avatar"})
		return
	}
	w.Header().Set("Content-Type", sniffImageType(data))
	w.Header().Set("Content-Length", fmt.Sprint(len(data)))
	w.Write(data)
}

func sniffImageType(data []byte) string {
	if len(data) >= 8 && data[0] == 0x89 && data[1] == 'P' && data[2] == 'N' && data[3] == 'G' {
		return "image/png"
	}
	if len(data) >= 3 && data[0] == 0xff && data[1] == 0xd8 {
		return "image/jpeg"
	}
	if len(data) >= 6 && string(data[:6]) == "GIF87a" || len(data) >= 6 && string(data[:6]) == "GIF89a" {
		return "image/gif"
	}
	return "application/octet-stream"
}

// handleChatDetails returns contact/group details for one chat
// (roadmap 5.2) from the contacts/groups cache.
func (s *Server) handleChatDetails(w http.ResponseWriter, r *http.Request) {
	s.contactsMu.Lock()
	empty := len(s.contacts) == 0 && len(s.groups) == 0
	s.contactsMu.Unlock()
	if empty && s.client.Available() {
		s.loadContactsGroups(r.Context())
	}
	chatID := r.URL.Query().Get("chat_id")
	if chatID == "" {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "chat_id query parameter required"})
		return
	}
	ownUUID, _ := s.client.OwnUUID(r.Context())
	out := map[string]any{"chat_id": chatID}
	switch {
	case signal.IsGroupChat(chatID):
		out["type"] = "group"
		if g, ok := s.lookupGroup(strings.TrimPrefix(chatID, "group:")); ok {
			out["name"] = g.Name
			out["description"] = g.Description
			out["is_blocked"] = g.IsBlocked
			out["members"] = g.Members
		}
	case ownUUID != "" && chatID == ownUUID:
		out["type"] = "self"
		out["name"] = "Note to Self"
		out["number"] = s.cfg.Account
	default:
		out["type"] = "direct"
		if c, ok := s.lookupContact(chatID); ok {
			out["name"] = signal.DisplayName(c)
			out["number"] = c.Number
			if c.Profile != nil {
				out["about"] = c.Profile.About
			}
			out["is_blocked"] = c.IsBlocked
			out["is_archived"] = c.IsArchived
		}
	}
	writeJSON(w, http.StatusOK, out)
}

// handleBlock blocks or unblocks a chat (roadmap 5.4).
func (s *Server) handleBlock(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		methodNotAllowed(w)
		return
	}
	var req struct {
		ChatID  string `json:"chat_id"`
		Blocked bool   `json:"blocked"`
	}
	if err := decodeJSON(r, &req); err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "invalid JSON"})
		return
	}
	if req.ChatID == "" {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "chat_id is required"})
		return
	}
	if err := s.client.Block(r.Context(), req.ChatID, req.Blocked); err != nil {
		writeJSON(w, http.StatusBadGateway, map[string]string{"error": err.Error()})
		return
	}
	s.loadContactsGroups(r.Context())
	writeJSON(w, http.StatusOK, map[string]string{"status": "ok"})
}

// handleGroup manages groups (roadmap 5.5): create, rename,
// add members, leave. Test only on a test group the user made.
func (s *Server) handleGroup(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		methodNotAllowed(w)
		return
	}
	var req struct {
		Action  string   `json:"action"` // create | rename | add | leave
		GroupID string   `json:"group_id,omitempty"`
		Name    string   `json:"name,omitempty"`
		Members []string `json:"members,omitempty"`
	}
	if err := decodeJSON(r, &req); err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "invalid JSON"})
		return
	}
	switch req.Action {
	case "create":
		if req.Name == "" || len(req.Members) == 0 {
			writeJSON(w, http.StatusBadRequest, map[string]string{"error": "create needs a name and members"})
			return
		}
		id, err := s.client.UpdateGroup(r.Context(), "", req.Name, req.Members)
		if err != nil {
			writeJSON(w, http.StatusBadGateway, map[string]string{"error": err.Error()})
			return
		}
		s.loadContactsGroups(r.Context())
		writeJSON(w, http.StatusOK, map[string]string{"chat_id": signal.GroupChatID(id)})
	case "rename":
		if req.GroupID == "" || req.Name == "" {
			writeJSON(w, http.StatusBadRequest, map[string]string{"error": "rename needs group_id and name"})
			return
		}
		if _, err := s.client.UpdateGroup(r.Context(), req.GroupID, req.Name, nil); err != nil {
			writeJSON(w, http.StatusBadGateway, map[string]string{"error": err.Error()})
			return
		}
		s.loadContactsGroups(r.Context())
		writeJSON(w, http.StatusOK, map[string]string{"status": "ok"})
	case "add":
		if req.GroupID == "" || len(req.Members) == 0 {
			writeJSON(w, http.StatusBadRequest, map[string]string{"error": "add needs group_id and members"})
			return
		}
		if _, err := s.client.UpdateGroup(r.Context(), req.GroupID, "", req.Members); err != nil {
			writeJSON(w, http.StatusBadGateway, map[string]string{"error": err.Error()})
			return
		}
		s.loadContactsGroups(r.Context())
		writeJSON(w, http.StatusOK, map[string]string{"status": "ok"})
	case "leave":
		if req.GroupID == "" {
			writeJSON(w, http.StatusBadRequest, map[string]string{"error": "leave needs group_id"})
			return
		}
		if err := s.client.QuitGroup(r.Context(), req.GroupID); err != nil {
			writeJSON(w, http.StatusBadGateway, map[string]string{"error": err.Error()})
			return
		}
		s.loadContactsGroups(r.Context())
		writeJSON(w, http.StatusOK, map[string]string{"status": "ok"})
	default:
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "unknown action"})
	}
}

// handleSearch searches message text across all chats (roadmap 5.6).
func (s *Server) handleSearch(w http.ResponseWriter, r *http.Request) {
	q := r.URL.Query().Get("q")
	writeJSON(w, http.StatusOK, s.store.Search(q))
}

func parseInt(raw string) (int64, error) {
	var n int64
	_, err := fmt.Sscanf(raw, "%d", &n)
	return n, err
}

// nextSendTimestamp picks a send timestamp strictly in the past
// (now minus a few milliseconds) that is never reused, so the
// message id is known before sending. Rapid sends (same clock
// millisecond) step backwards from the last returned value, so
// a decremented value is never handed out again even though the
// clock has not advanced.
func (s *Server) nextSendTimestamp() int64 {
	s.sendMu.Lock()
	defer s.sendMu.Unlock()
	ts := time.Now().UnixMilli() - 5
	if ts <= s.lastSendTimestamp {
		ts = s.lastReturnedTimestamp - 1
	}
	if ts > s.lastSendTimestamp {
		s.lastSendTimestamp = ts
	}
	s.lastReturnedTimestamp = ts
	return ts
}

// handleUpload stores an uploaded file under data_dir/attachments
// (roadmap 4.5) and returns its filename for /api/send. The file
// is kept as our own copy because send returns no attachment id.
func (s *Server) handleUpload(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		methodNotAllowed(w)
		return
	}
	if err := r.ParseMultipartForm(32 << 20); err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "invalid multipart form"})
		return
	}
	if r.MultipartForm == nil {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "missing multipart form"})
		return
	}
	fhs := r.MultipartForm.File["file"]
	if len(fhs) == 0 {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "missing file field"})
		return
	}
	fh := fhs[0]
	if fh.Size > 100<<20 {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "file exceeds 100 MB"})
		return
	}
	dir := filepath.Join(s.cfg.DataDir, "attachments")
	if err := os.MkdirAll(dir, 0o755); err != nil {
		writeJSON(w, http.StatusInternalServerError, map[string]string{"error": err.Error()})
		return
	}
	name := fmt.Sprintf("%d-%s", time.Now().UnixMilli(), sanitizeFilename(filepath.Base(fh.Filename)))
	if name == fmt.Sprintf("%d-", time.Now().UnixMilli()) {
		name = fmt.Sprintf("%d-file", time.Now().UnixMilli())
	}
	dst := filepath.Join(dir, name)
	f, err := fh.Open()
	if err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "cannot open uploaded file"})
		return
	}
	defer f.Close()
	data, err := io.ReadAll(f)
	if err != nil {
		writeJSON(w, http.StatusInternalServerError, map[string]string{"error": err.Error()})
		return
	}
	if err := os.WriteFile(dst, data, 0o600); err != nil {
		writeJSON(w, http.StatusInternalServerError, map[string]string{"error": err.Error()})
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"filename": name, "size": fh.Size,
		"content_type": contentTypeForFilename(fh.Filename),
	})
}

func contentTypeForFilename(name string) string {
	switch strings.ToLower(filepath.Ext(name)) {
	case ".png":
		return "image/png"
	case ".jpg", ".jpeg":
		return "image/jpeg"
	case ".gif":
		return "image/gif"
	case ".webp":
		return "image/webp"
	case ".mp4":
		return "video/mp4"
	case ".webm":
		return "video/webm"
	case ".mp3":
		return "audio/mpeg"
	case ".ogg", ".opus":
		return "audio/ogg"
	case ".wav":
		return "audio/wav"
	case ".pdf":
		return "application/pdf"
	default:
		return "application/octet-stream"
	}
}

// dataURIForFile reads an uploaded file and builds the data URI
// signal-cli expects (roadmap 4.5). Returns the URI and the
// stored attachment metadata.
func (s *Server) dataURIForFile(filename string) (string, signal.Attachment, error) {
	// Only files under our attachments dir, by bare filename.
	if filename == "" || strings.Contains(filename, "/") || strings.Contains(filename, "..") {
		return "", signal.Attachment{}, fmt.Errorf("invalid attachment filename")
	}
	path := filepath.Join(s.cfg.DataDir, "attachments", filename)
	data, err := os.ReadFile(path)
	if err != nil {
		return "", signal.Attachment{}, err
	}
	orig := filename
	if i := strings.Index(filename, "-"); i >= 0 {
		orig = filename[i+1:]
	}
	ct := contentTypeForFilename(orig)
	uri := fmt.Sprintf("data:%s;filename=%s;base64,%s", ct, sanitizeFilename(orig), base64.StdEncoding.EncodeToString(data))
	att := signal.Attachment{
		ContentType: ct, Filename: orig, LocalPath: path,
		Size: func() *int64 { v := int64(len(data)); return &v }(),
	}
	return uri, att, nil
}

func (s *Server) handleSend(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		methodNotAllowed(w)
		return
	}
	var req struct {
		ChatID      string        `json:"chat_id"`
		Text        string        `json:"text,omitempty"`
		Attachments []string      `json:"attachments,omitempty"` // uploaded filenames
		Quote       *signal.Quote `json:"quote,omitempty"`
	}
	if err := decodeJSON(r, &req); err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "invalid JSON"})
		return
	}
	if req.ChatID == "" {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "chat_id is required"})
		return
	}
	if len(req.Text) > 64<<10 || (req.Text == "" && len(req.Attachments) == 0) {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "text must be 1-65536 bytes or attachments are required"})
		return
	}
	var dataURIs []string
	var atts []signal.Attachment
	for _, name := range req.Attachments {
		uri, att, err := s.dataURIForFile(name)
		if err != nil {
			writeJSON(w, http.StatusBadRequest, map[string]string{"error": err.Error()})
			return
		}
		dataURIs = append(dataURIs, uri)
		atts = append(atts, att)
	}
	author, _ := s.client.OwnUUID(r.Context())
	if author == "" {
		author = s.cfg.Account
	}
	ts := s.nextSendTimestamp()
	msg := signal.Message{
		ID: signal.MessageID(author, ts), ChatID: req.ChatID, Author: author,
		Text: req.Text, Timestamp: ts, Direction: "outgoing", Status: "sending",
		Attachments: atts, Quote: req.Quote,
	}
	if _, err := s.store.Add([]signal.Message{msg}); err != nil {
		log.Printf("store persist error: %v", err)
	}
	if err := s.client.SendMessage(r.Context(), req.ChatID, signal.SendRequest{
		Text: req.Text, Timestamp: ts, Attachments: dataURIs, Quote: req.Quote,
	}); err != nil {
		// Keep the failed message (and show it) rather than losing it.
		msg.Status = "failed"
		if err := s.store.Update(msg); err != nil {
			log.Printf("store persist error: %v", err)
		}
		s.broadcast(req.ChatID)
		writeJSON(w, http.StatusBadGateway, map[string]string{"error": err.Error()})
		return
	}
	msg.Status = "sent"
	if err := s.store.Update(msg); err != nil {
		log.Printf("store persist error: %v", err)
	}
	s.broadcast(req.ChatID)
	writeJSON(w, http.StatusOK, map[string]string{"status": "sent"})
}

// handleEvents streams a Server-Sent Events feed. The UI uses it only
// as a "refresh now" hint naming the chat that changed; message
// bodies are fetched via /api/messages, so no message content is
// pushed over SSE.
func (s *Server) handleEvents(w http.ResponseWriter, r *http.Request) {
	flusher, ok := w.(http.Flusher)
	if !ok {
		http.Error(w, "SSE unsupported", http.StatusInternalServerError)
		return
	}
	ch := make(chan broadcastEvent, 4)
	s.mu.Lock()
	s.subs[ch] = struct{}{}
	s.mu.Unlock()
	defer func() {
		s.mu.Lock()
		delete(s.subs, ch)
		s.mu.Unlock()
	}()
	w.Header().Set("Content-Type", "text/event-stream")
	w.Header().Set("Cache-Control", "no-cache")
	w.Header().Set("Connection", "keep-alive")
	fmt.Fprintf(w, ": ping\n\n")
	flusher.Flush()
	for {
		select {
		case <-r.Context().Done():
			return
		case event := <-ch:
			data, _ := json.Marshal(event)
			fmt.Fprintf(w, "event: message\ndata: %s\n\n", data)
			flusher.Flush()
		}
	}
}

// --- helpers ---

func writeJSON(w http.ResponseWriter, status int, v any) {
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(v)
}

func decodeJSON(r *http.Request, dst any) error {
	if r.Body == nil {
		return fmt.Errorf("empty body")
	}
	dec := json.NewDecoder(r.Body)
	dec.DisallowUnknownFields()
	return dec.Decode(dst)
}

func methodNotAllowed(w http.ResponseWriter) {
	writeJSON(w, http.StatusMethodNotAllowed, map[string]string{"error": "method not allowed"})
}

func filepathJoin(dir, file string) string {
	// Avoid importing path/filepath in this file's hot path for a
	// single call site; os path join is equivalent here.
	if dir == "" {
		return file
	}
	return strings.TrimSuffix(dir, "/") + "/" + file
}
