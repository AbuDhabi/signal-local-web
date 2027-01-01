package main

import (
	"bytes"
	"encoding/base64"
	"encoding/json"
	"flag"
	"fmt"
	"hash/fnv"
	"image"
	"image/color"
	"image/png"
	"io"
	"log"
	"net"
	"net/http"
	"net/url"
	"regexp"
	"strconv"
	"strings"
	"sync"
	"time"
)

// Fake daemon for development: mimics the signal-cli 0.14.11 HTTP
// daemon (GET /api/v1/check, POST /api/v1/rpc, GET /api/v1/events SSE)
// with canned contacts/groups. Answers and errors have the same shape
// as the real ones, because anything friendlier hides bugs.
// POST /inject pushes any envelope to connected event clients and
// POST /fault makes a method slow or failing. No real account is
// involved. RPC calls are logged to stderr. See README "Fake daemon".
type fakeServer struct {
	account  string // own account, used when /inject receives a bare envelope
	idPrefix string // "<start time>-": ids of an earlier run never match

	mu       sync.Mutex
	clients  map[chan storedEvent]struct{}
	events   []storedEvent
	nextID   int
	faults   map[string]fault
	contacts []*fakeContact
	groups   []*fakeGroup
}

type storedEvent struct {
	seq     int
	payload string // JSON event: {"account":..., "envelope":{...}}
}

// fault makes calls of one method slow and/or failing.
type fault struct {
	delay   time.Duration
	message string
}

type fakeProfile struct {
	GivenName  string `json:"givenName"`
	FamilyName string `json:"familyName"`
	About      string `json:"about"`
	HasAvatar  bool   `json:"hasAvatar"`
}

type fakeContact struct {
	Number                string       `json:"number"`
	UUID                  string       `json:"uuid"`
	Name                  string       `json:"name"`
	NickName              string       `json:"nickName"`
	IsBlocked             bool         `json:"isBlocked"`
	MessageExpirationTime int          `json:"messageExpirationTime"`
	Profile               *fakeProfile `json:"profile"`
}

type fakeMember struct {
	Number  string `json:"number"`
	UUID    string `json:"uuid"`
	IsAdmin bool   `json:"isAdmin"`
}

type fakeGroup struct {
	ID                    string       `json:"id"`
	Name                  string       `json:"name"`
	Description           string       `json:"description"`
	IsMember              bool         `json:"isMember"`
	IsBlocked             bool         `json:"isBlocked"`
	MessageExpirationTime int          `json:"messageExpirationTime"`
	Members               []fakeMember `json:"members"`
}

const (
	ownUUID   = "11111111-1111-1111-1111-111111111111"
	aliceUUID = "22222222-2222-2222-2222-222222222222"
	bobUUID   = "33333333-3333-3333-3333-333333333333"
)

func newFakeServer(account string) *fakeServer {
	return &fakeServer{
		account:  account,
		idPrefix: fmt.Sprintf("%d-", time.Now().UnixMilli()),
		clients:  map[chan storedEvent]struct{}{},
		nextID:   1,
		faults:   map[string]fault{},
		contacts: []*fakeContact{
			{Number: account, UUID: ownUUID, Profile: &fakeProfile{GivenName: "Me"}},
			{Number: "+12025550102", UUID: aliceUUID, Name: "Alice Fake", NickName: "Alice",
				Profile: &fakeProfile{GivenName: "Alice", FamilyName: "Fake", About: "Fake contact", HasAvatar: true}},
			{Number: "+12025550103", UUID: bobUUID, Name: "Bob Fake", NickName: "Bob", MessageExpirationTime: 3600,
				Profile: &fakeProfile{GivenName: "Bob", FamilyName: "Fake", About: "Fake contact with a 1 hour timer"}},
		},
		groups: []*fakeGroup{{
			ID: "Pmpi+EfPWmsxiomLe9Nx2XF9HOE483p6iKiFj65iMwI=", Name: "Fake Group", Description: "Fake group", IsMember: true,
			Members: []fakeMember{
				{Number: account, UUID: ownUUID, IsAdmin: true},
				{Number: "+12025550102", UUID: aliceUUID},
				{Number: "+12025550103", UUID: bobUUID},
			},
		}},
	}
}

func (s *fakeServer) Handler() http.Handler {
	mux := http.NewServeMux()
	mux.HandleFunc("/api/v1/check", s.handleCheck)
	mux.HandleFunc("/api/v1/rpc", s.handleRPC)
	mux.HandleFunc("/api/v1/events", s.handleEvents)
	mux.HandleFunc("/inject", s.handleInject)
	mux.HandleFunc("/fault", s.handleFault)
	return mux
}

func (s *fakeServer) handleCheck(w http.ResponseWriter, _ *http.Request) {
	w.WriteHeader(http.StatusOK)
}

// publish stores an event (keeping the last 1000, as signal-cli does)
// and forwards it to all connected event clients.
func (s *fakeServer) publish(payload string) string {
	s.mu.Lock()
	defer s.mu.Unlock()
	ev := storedEvent{seq: s.nextID, payload: payload}
	s.nextID++
	s.events = append(s.events, ev)
	if len(s.events) > 1000 {
		s.events = s.events[len(s.events)-1000:]
	}
	for ch := range s.clients {
		select {
		case ch <- ev:
		default: // drop if client is slow
		}
	}
	return s.idPrefix + strconv.Itoa(ev.seq)
}

// eventsAfter returns the kept events after lastID. An id that is not
// from this run counts as unknown and replays everything.
func (s *fakeServer) eventsAfter(lastID string) []storedEvent {
	last := 0
	if strings.HasPrefix(lastID, s.idPrefix) {
		last, _ = strconv.Atoi(strings.TrimPrefix(lastID, s.idPrefix))
	}
	var out []storedEvent
	for _, ev := range s.events {
		if ev.seq > last {
			out = append(out, ev)
		}
	}
	return out
}

func (s *fakeServer) handleEvents(w http.ResponseWriter, r *http.Request) {
	flusher, ok := w.(http.Flusher)
	if !ok {
		http.Error(w, "SSE unsupported", http.StatusInternalServerError)
		return
	}
	ch := make(chan storedEvent, 1000)
	s.mu.Lock()
	s.clients[ch] = struct{}{}
	var replay []storedEvent
	if lastID := r.Header.Get("Last-Event-ID"); lastID != "" {
		replay = s.eventsAfter(lastID)
	}
	s.mu.Unlock()
	defer func() {
		s.mu.Lock()
		delete(s.clients, ch)
		s.mu.Unlock()
	}()
	w.Header().Set("Content-Type", "text/event-stream")
	w.Header().Set("Cache-Control", "no-cache")
	w.Header().Set("Connection", "keep-alive")
	write := func(ev storedEvent) {
		fmt.Fprintf(w, "id:%s%d\nevent:receive\ndata:%s\n\n", s.idPrefix, ev.seq, ev.payload)
	}
	for _, ev := range replay {
		write(ev)
	}
	flusher.Flush()
	keepAlive := time.NewTicker(15 * time.Second)
	defer keepAlive.Stop()
	for {
		select {
		case <-r.Context().Done():
			return
		case <-keepAlive.C:
			fmt.Fprint(w, ":\n")
			flusher.Flush()
		case ev := <-ch:
			write(ev)
			flusher.Flush()
		}
	}
}

func (s *fakeServer) handleInject(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
		return
	}
	body, err := io.ReadAll(r.Body)
	if err != nil {
		http.Error(w, "invalid JSON body", http.StatusBadRequest)
		return
	}
	var top map[string]json.RawMessage
	if err := json.Unmarshal(body, &top); err != nil {
		http.Error(w, "invalid JSON body", http.StatusBadRequest)
		return
	}
	// A bare envelope is wrapped with the fake account.
	if _, ok := top["envelope"]; !ok {
		top = map[string]json.RawMessage{
			"account":  json.RawMessage(strconv.Quote(s.account)),
			"envelope": body,
		}
	}
	// Marshalling also puts the event on one line, as SSE needs.
	payload, err := json.Marshal(top)
	if err != nil {
		http.Error(w, "wrap failed", http.StatusInternalServerError)
		return
	}
	id := s.publish(string(payload))
	w.Header().Set("Content-Type", "application/json")
	fmt.Fprintf(w, `{"status":"injected","id":%q}`, id)
}

// handleFault sets a fault for one method: {"method":"send",
// "delay":"1s","error":"boom"} (delay and error are both optional; with
// neither the fault is cleared). {} clears all faults.
func (s *fakeServer) handleFault(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
		return
	}
	var req struct {
		Method string `json:"method"`
		Delay  string `json:"delay"`
		Error  string `json:"error"`
	}
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		http.Error(w, "invalid JSON body", http.StatusBadRequest)
		return
	}
	f := fault{message: req.Error}
	if req.Delay != "" {
		d, err := time.ParseDuration(req.Delay)
		if err != nil {
			http.Error(w, err.Error(), http.StatusBadRequest)
			return
		}
		f.delay = d
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	switch {
	case req.Method == "":
		s.faults = map[string]fault{}
	case f == fault{}:
		delete(s.faults, req.Method)
	default:
		s.faults[req.Method] = f
	}
	fmt.Fprintln(w, "ok")
}

// userError is the JSON-RPC error signal-cli answers for a mistake in
// the request (code -1).
type userError string

func (e userError) Error() string { return string(e) }

func (s *fakeServer) handleRPC(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
		return
	}
	var req struct {
		Method string          `json:"method"`
		Params json.RawMessage `json:"params"`
		ID     json.RawMessage `json:"id"`
	}
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		http.Error(w, "invalid JSON", http.StatusBadRequest)
		return
	}
	shown := string(req.Params)
	if len(shown) > 500 {
		shown = shown[:500] + "…"
	}
	log.Printf("rpc: method=%s params=%s", req.Method, shown)
	s.mu.Lock()
	f := s.faults[req.Method]
	s.mu.Unlock()
	time.Sleep(f.delay)

	answer := map[string]any{"jsonrpc": "2.0", "id": req.ID}
	result, err := any(nil), error(nil)
	if f.message != "" {
		err = userError(f.message)
	} else {
		result, err = s.call(req.Method, req.Params)
	}
	if err != nil {
		code := -32601
		if _, ok := err.(userError); ok {
			code = -1
		}
		log.Printf("rpc: %s failed: %v", req.Method, err)
		answer["error"] = map[string]any{"code": code, "message": err.Error(), "data": nil}
	} else if result == nil {
		answer["result"] = map[string]any{} // commands without output answer {}
	} else {
		answer["result"] = result
	}
	w.Header().Set("Content-Type", "application/json")
	_ = json.NewEncoder(w).Encode(answer)
}

// stringList reads a parameter that may be one string or a list.
type stringList []string

func (l *stringList) UnmarshalJSON(data []byte) error {
	var one string
	if json.Unmarshal(data, &one) == nil {
		*l = stringList{one}
		return nil
	}
	var many []string
	err := json.Unmarshal(data, &many)
	*l = many
	return err
}

type rpcParams struct {
	Recipient       stringList `json:"recipient"`
	GroupID         stringList `json:"groupId"`
	NoteToSelf      bool       `json:"noteToSelf"`
	Message         string     `json:"message"`
	Attachments     []string   `json:"attachments"`
	Timestamp       *int64     `json:"timestamp"`
	EditTimestamp   *int64     `json:"editTimestamp"`
	QuoteTimestamp  *int64     `json:"quoteTimestamp"`
	QuoteAuthor     string     `json:"quoteAuthor"`
	Emoji           string     `json:"emoji"`
	TargetAuthor    string     `json:"targetAuthor"`
	TargetTimestamp any        `json:"targetTimestamp"`
	ID              string     `json:"id"`
	Contact         string     `json:"contact"`
	Profile         string     `json:"profile"`
	Name            string     `json:"name"`
	Member          stringList `json:"member"`
	AllRecipients   bool       `json:"allRecipients"`
}

func (s *fakeServer) call(method string, raw json.RawMessage) (any, error) {
	var p rpcParams
	if len(raw) > 0 {
		if err := json.Unmarshal(raw, &p); err != nil {
			return nil, userError("Invalid parameters: " + err.Error())
		}
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	success := func(ts int64) map[string]any {
		return map[string]any{"timestamp": ts, "results": []any{map[string]any{"type": "SUCCESS"}}}
	}
	now := time.Now().UnixMilli()
	switch method {
	case "send":
		if err := s.checkAddress(p); err != nil {
			return nil, err
		}
		return s.send(p, now, success)
	case "sendReaction":
		if err := s.checkAddress(p); err != nil {
			return nil, err
		}
		if p.Emoji == "" || p.TargetTimestamp == nil || p.TargetAuthor == "" {
			return nil, userError("Missing emoji, target author or target timestamp")
		}
		return success(now), nil
	case "remoteDelete":
		if err := s.checkAddress(p); err != nil {
			return nil, err
		}
		return success(now), nil
	case "sendReceipt":
		return success(now), nil
	case "sendTyping":
		if err := s.checkAddress(p); err != nil {
			return nil, err
		}
		return nil, nil
	case "sendSyncRequest":
		return nil, nil
	case "listDevices":
		return []any{map[string]any{"id": 1, "name": nil, "createdTimestamp": 1700000000000, "lastSeenTimestamp": 1700000000000},
			map[string]any{"id": 2, "name": "web", "createdTimestamp": 1700000000000, "lastSeenTimestamp": now}}, nil
	case "listContacts":
		return s.contacts, nil
	case "listGroups":
		return s.groups, nil
	case "getUserStatus":
		out := []any{}
		for _, number := range p.Recipient {
			st := map[string]any{"recipient": number, "number": number, "uuid": nil, "isRegistered": false}
			if c := s.findContact(number); c != nil {
				st["uuid"], st["isRegistered"] = c.UUID, true
			}
			out = append(out, st)
		}
		return out, nil
	case "getAttachment":
		if p.ID == "" || strings.HasPrefix(p.ID, "missing") {
			return nil, userError("Could not find attachment with ID: " + p.ID)
		}
		return map[string]any{"data": fakePNG(p.ID)}, nil
	case "getAvatar":
		c := s.findContact(p.Profile)
		if c == nil || c.Profile == nil || !c.Profile.HasAvatar {
			return nil, userError("Could not find avatar")
		}
		return map[string]any{"data": fakePNG(c.UUID)}, nil
	case "block", "unblock":
		return nil, s.setBlocked(p, method == "block")
	case "updateGroup":
		return s.updateGroup(p, success(now))
	case "quitGroup":
		g := s.findGroup(first(p.GroupID))
		if g == nil {
			return nil, userError("Failed to send to group: Group not found")
		}
		g.IsMember = false
		return success(now), nil
	}
	return nil, fmt.Errorf("Method not implemented: %s", method)
}

func first(l stringList) string {
	if len(l) == 0 {
		return ""
	}
	return l[0]
}

func (s *fakeServer) findContact(id string) *fakeContact {
	for _, c := range s.contacts {
		if id != "" && (c.Number == id || c.UUID == id) {
			return c
		}
	}
	return nil
}

func (s *fakeServer) findGroup(id string) *fakeGroup {
	for _, g := range s.groups {
		if g.ID == id {
			return g
		}
	}
	return nil
}

// checkAddress rejects calls without a recipient and calls to a group
// we are not in.
func (s *fakeServer) checkAddress(p rpcParams) error {
	if !p.NoteToSelf && len(p.Recipient) == 0 && len(p.GroupID) == 0 {
		return userError("No recipients given")
	}
	for _, id := range p.GroupID {
		if g := s.findGroup(id); g == nil {
			return userError("Group not found: " + id)
		} else if !g.IsMember {
			return userError("User is not a group member: " + id)
		}
	}
	return nil
}

func (s *fakeServer) send(p rpcParams, now int64, success func(int64) map[string]any) (any, error) {
	if p.Timestamp != nil && *p.Timestamp <= 0 {
		return nil, userError("Timestamp must be positive")
	}
	if p.Timestamp != nil && *p.Timestamp >= now {
		return nil, userError("Timestamp must be in the past")
	}
	if p.Timestamp != nil && p.EditTimestamp != nil {
		return nil, userError("--timestamp cannot be combined with --edit-timestamp")
	}
	if p.QuoteTimestamp != nil && p.QuoteAuthor == "" {
		return nil, userError("Quote author parameter is missing")
	}
	if p.Message == "" && len(p.Attachments) == 0 {
		return nil, userError("Sending empty message is not allowed, either a message, attachment or sticker must be given.")
	}
	for i, a := range p.Attachments {
		mediaType, name, data, err := parseDataURI(a)
		if err != nil {
			return nil, userError(fmt.Sprintf("Failed to send message: inline attachment %d: %v (AttachmentInvalidException)", i+1, err))
		}
		log.Printf("attachment: name=%q type=%s size=%d", name, mediaType, len(data))
	}
	if p.Timestamp != nil {
		return success(*p.Timestamp), nil
	}
	return success(now), nil
}

// The same expressions as signal-cli's DataURI class, so that a name
// that breaks there breaks here too.
var (
	dataURIRe   = regexp.MustCompile(`(?i)^data:(.+?/.+?)?(;.+?=.+?)?(;base64)?,(.+)$`)
	parameterRe = regexp.MustCompile(`(?i)^;(.+)=(.+)`)
)

func parseDataURI(uri string) (mediaType, name string, data []byte, err error) {
	m := dataURIRe.FindStringSubmatch(uri)
	if m == nil {
		return "", "", nil, fmt.Errorf("The given string is not a valid data URI.")
	}
	if pm := parameterRe.FindStringSubmatch(m[2]); pm != nil {
		value, err := url.QueryUnescape(pm[2])
		if err != nil {
			return "", "", nil, err
		}
		if pm[1] == "filename" {
			name = value
		}
	}
	if m[3] != "" {
		data, err = base64.StdEncoding.DecodeString(m[4])
	} else {
		var text string
		text, err = url.QueryUnescape(m[4])
		data = []byte(text)
	}
	return m[1], name, data, err
}

func (s *fakeServer) setBlocked(p rpcParams, blocked bool) error {
	for _, id := range p.Recipient {
		c := s.findContact(id)
		if c == nil {
			return userError("The user " + id + " is not registered.")
		}
		c.IsBlocked = blocked
	}
	for _, id := range p.GroupID {
		g := s.findGroup(id)
		if g == nil {
			return userError("Group not found: " + id)
		}
		g.IsBlocked = blocked
	}
	return nil
}

func (s *fakeServer) updateGroup(p rpcParams, result map[string]any) (any, error) {
	g := s.findGroup(first(p.GroupID))
	if len(p.GroupID) > 0 && g == nil {
		return nil, userError("Group not found: " + first(p.GroupID))
	}
	var added []fakeMember
	for _, id := range p.Member {
		c := s.findContact(id)
		if c == nil {
			return nil, userError("The user " + id + " is not registered.")
		}
		added = append(added, fakeMember{Number: c.Number, UUID: c.UUID})
	}
	if g == nil {
		id := base64.StdEncoding.EncodeToString([]byte(fmt.Sprintf("fake/group+%021d", time.Now().UnixNano())))
		g = &fakeGroup{ID: id, IsMember: true, Members: []fakeMember{{Number: s.account, UUID: ownUUID, IsAdmin: true}}}
		s.groups = append(s.groups, g)
		result["groupId"] = id // only when creating, as signal-cli does
	}
	if p.Name != "" {
		g.Name = p.Name
	}
	g.Members = append(g.Members, added...)
	return result, nil
}

// fakePNG draws a small picture whose colours depend on seed.
func fakePNG(seed string) string {
	h := fnv.New32a()
	h.Write([]byte(seed))
	n := h.Sum32()
	img := image.NewRGBA(image.Rect(0, 0, 96, 96))
	for y := 0; y < 96; y++ {
		for x := 0; x < 96; x++ {
			c := color.RGBA{uint8(n), uint8(n >> 8), uint8(n >> 16), 255}
			if (x/24+y/24)%2 == 0 {
				c = color.RGBA{c.B/2 + 100, c.R/2 + 100, c.G/2 + 100, 255}
			}
			img.Set(x, y, c)
		}
	}
	var buf bytes.Buffer
	_ = png.Encode(&buf, img)
	return base64.StdEncoding.EncodeToString(buf.Bytes())
}

func main() {
	addr := flag.String("addr", "127.0.0.1:7590", "bind address (loopback only)")
	account := flag.String("account", "+12025550101", "fake own account for /inject wrapping")
	flag.Parse()
	host, _, err := net.SplitHostPort(*addr)
	if ip := net.ParseIP(host); err != nil || (host != "localhost" && (ip == nil || !ip.IsLoopback())) {
		log.Fatalf("fake daemon: %q must be a loopback address", *addr)
	}
	srv := &http.Server{Addr: *addr, Handler: newFakeServer(*account).Handler()}
	log.Printf("fake signal-cli daemon listening on http://%s", *addr)
	if err := srv.ListenAndServe(); err != nil {
		log.Fatalf("fake daemon: %v", err)
	}
}
