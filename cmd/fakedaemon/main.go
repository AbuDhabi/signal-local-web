package main

import (
	"encoding/json"
	"flag"
	"fmt"
	"io"
	"log"
	"net"
	"net/http"
	"strconv"
	"strings"
	"sync"
	"time"
)

// Fake daemon for development: mimics the signal-cli HTTP daemon
// (GET /api/v1/check, POST /api/v1/rpc, GET /api/v1/events SSE) with
// canned contacts/groups and a POST /inject endpoint that pushes any
// envelope to connected event clients. No real account is involved.
// RPC calls are logged to stderr. See README "Fake daemon" section.
type fakeServer struct {
	account string // own account, used when /inject receives a bare envelope

	mu      sync.Mutex
	clients map[chan string]struct{}
	events  []storedEvent
	nextID  int
}

type storedEvent struct {
	id      string
	payload string // JSON event: {"account":..., "envelope":{...}}
}

func newFakeServer(account string) *fakeServer {
	return &fakeServer{
		account: account,
		clients: map[chan string]struct{}{},
		nextID:  1,
	}
}

func (s *fakeServer) Handler() http.Handler {
	mux := http.NewServeMux()
	mux.HandleFunc("/api/v1/check", s.handleCheck)
	mux.HandleFunc("/api/v1/rpc", s.handleRPC)
	mux.HandleFunc("/api/v1/events", s.handleEvents)
	mux.HandleFunc("/inject", s.handleInject)
	return mux
}

func (s *fakeServer) handleCheck(w http.ResponseWriter, _ *http.Request) {
	w.WriteHeader(http.StatusOK)
}

// publish stores an event (keeping the last 1000, as signal-cli does)
// and forwards it to all connected event clients.
func (s *fakeServer) publish(payload string) string {
	s.mu.Lock()
	id := strconv.Itoa(s.nextID)
	s.nextID++
	s.events = append(s.events, storedEvent{id: id, payload: payload})
	if len(s.events) > 1000 {
		s.events = s.events[len(s.events)-1000:]
	}
	for ch := range s.clients {
		select {
		case ch <- id + "\n" + payload:
		default: // drop if client is slow
		}
	}
	s.mu.Unlock()
	return id
}

func (s *fakeServer) handleEvents(w http.ResponseWriter, r *http.Request) {
	flusher, ok := w.(http.Flusher)
	if !ok {
		http.Error(w, "SSE unsupported", http.StatusInternalServerError)
		return
	}
	ch := make(chan string, 16)
	s.mu.Lock()
	s.clients[ch] = struct{}{}
	var replay []storedEvent
	if lastID := r.Header.Get("Last-Event-ID"); lastID != "" {
		// Unknown id: replay everything kept (as signal-cli does).
		// Known id: replay only what came after it.
		replay = append(replay, s.events...)
		for i, ev := range s.events {
			if ev.id == lastID {
				replay = s.events[i+1:]
				break
			}
		}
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
	for _, ev := range replay {
		fmt.Fprintf(w, "id: %s\nevent:receive\ndata: %s\n\n", ev.id, ev.payload)
	}
	flusher.Flush()
	keepAlive := time.NewTicker(15 * time.Second)
	defer keepAlive.Stop()
	for {
		select {
		case <-r.Context().Done():
			return
		case <-keepAlive.C:
			fmt.Fprintf(w, ":\n\n")
			flusher.Flush()
		case msg := <-ch:
			// msg is "<id>\n<payload>"
			id, payload, _ := strings.Cut(msg, "\n")
			fmt.Fprintf(w, "id: %s\nevent:receive\ndata: %s\n\n", id, payload)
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
	if err != nil || len(body) == 0 || !json.Valid(body) {
		http.Error(w, "invalid JSON body", http.StatusBadRequest)
		return
	}
	var top map[string]json.RawMessage
	if err := json.Unmarshal(body, &top); err != nil {
		http.Error(w, "invalid JSON body", http.StatusBadRequest)
		return
	}
	payload := string(body)
	if _, ok := top["envelope"]; !ok {
		// Bare envelope: wrap it with the fake account.
		raw, err := json.Marshal(map[string]json.RawMessage{
			"account":  json.RawMessage(strconv.Quote(s.account)),
			"envelope": body,
		})
		if err != nil {
			http.Error(w, "wrap failed", http.StatusInternalServerError)
			return
		}
		payload = string(raw)
	}
	id := s.publish(payload)
	w.Header().Set("Content-Type", "application/json")
	fmt.Fprintf(w, `{"status":"injected","id":%q}`, id)
}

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
	log.Printf("rpc: method=%s params=%s", req.Method, string(req.Params))
	switch req.Method {
	case "send":
		writeRPCResult(w, req.ID, fmt.Sprintf(`{"timestamp":%d}`, time.Now().UnixMilli()))
	case "listDevices":
		writeRPCResult(w, req.ID, `[{"id":1,"name":"fake","createdTimestamp":1700000000000,"lastSeenTimestamp":1700000000000}]`)
	case "listContacts":
		writeRPCResult(w, req.ID, cannedContacts)
	case "listGroups":
		writeRPCResult(w, req.ID, cannedGroups)
	case "getUserStatus":
		writeRPCResult(w, req.ID, userStatusFor(req.Params))
	case "getAttachment", "getAvatar":
		writeRPCResult(w, req.ID, `{"data":"ZmFrZS1ieXRlcw=="}`)
	case "sendSyncRequest", "sendReaction", "remoteDelete", "sendReceipt", "sendTyping":
		writeRPCResult(w, req.ID, `{}`)
	case "subscribeReceive":
		writeRPCResult(w, req.ID, `0`)
	default:
		writeRPCError(w, req.ID, -32600, "unknown method")
	}
}

func writeRPCResult(w http.ResponseWriter, id json.RawMessage, result string) {
	w.Header().Set("Content-Type", "application/json")
	fmt.Fprintf(w, `{"jsonrpc":"2.0","result":%s,"id":%s}`, result, string(id))
}

func writeRPCError(w http.ResponseWriter, id json.RawMessage, code int, message string) {
	w.Header().Set("Content-Type", "application/json")
	fmt.Fprintf(w, `{"jsonrpc":"2.0","error":{"code":%d,"message":%q},"id":%s}`, code, message, string(id))
}

func userStatusFor(params json.RawMessage) string {
	var p struct {
		Recipient []string `json:"recipient"`
	}
	if err := json.Unmarshal(params, &p); err == nil && len(p.Recipient) > 0 {
		if uuid, ok := knownUUIDs[p.Recipient[0]]; ok {
			return fmt.Sprintf(`{"uuid":%q,"isRegistered":true}`, uuid)
		}
		return `{"uuid":"","isRegistered":false}`
	}
	var single struct {
		Recipient string `json:"recipient"`
	}
	if err := json.Unmarshal(params, &single); err == nil && single.Recipient != "" {
		if uuid, ok := knownUUIDs[single.Recipient]; ok {
			return fmt.Sprintf(`{"uuid":%q,"isRegistered":true}`, uuid)
		}
		return `{"uuid":"","isRegistered":false}`
	}
	return `{"uuid":"","isRegistered":false}`
}

var knownUUIDs = map[string]string{
	"+12025550101": "11111111-1111-1111-1111-111111111111", // own (fake)
	"+12025550102": "22222222-2222-2222-2222-222222222222", // Alice
	"+12025550103": "33333333-3333-3333-3333-333333333333", // Bob
}

const cannedContacts = `[{"number":"+12025550102","uuid":"22222222-2222-2222-2222-222222222222","name":"Alice Fake","nickName":"Alice","profile":{"givenName":"Alice","familyName":"Fake","about":"Fake contact"}},{"number":"+12025550103","uuid":"33333333-3333-3333-3333-333333333333","name":"Bob Fake","nickName":"Bob","profile":{"givenName":"Bob","familyName":"Fake","about":"Fake contact"}}]`

const cannedGroups = `[{"id":"Pmpi+EfPWmsxiomLe9Nx2XF9HOE483p6iKiFj65iMwI=","name":"Fake Group","description":"Fake group","isMember":true,"isBlocked":false,"members":[{"number":"+12025550101","uuid":"11111111-1111-1111-1111-111111111111","isAdmin":true},{"number":"+12025550102","uuid":"22222222-2222-2222-2222-222222222222","isAdmin":false}],"pendingMembers":[],"requestingMembers":[],"admins":[{"number":"+12025550101","uuid":"11111111-1111-1111-1111-111111111111"}]}]`

func main() {
	addr := flag.String("addr", "127.0.0.1:7590", "bind address (loopback only)")
	account := flag.String("account", "+12025550101", "fake own account for /inject wrapping")
	flag.Parse()
	host, _, err := net.SplitHostPort(*addr)
	if err != nil || (host != "localhost" && (func() net.IP { return net.ParseIP(host) }() == nil || !net.ParseIP(host).IsLoopback())) {
		log.Fatalf("fake daemon: %q must be a loopback address", *addr)
	}
	srv := &http.Server{Addr: *addr, Handler: newFakeServer(*account).Handler()}
	log.Printf("fake signal-cli daemon listening on http://%s", *addr)
	if err := srv.ListenAndServe(); err != nil {
		log.Fatalf("fake daemon: %v", err)
	}
}
