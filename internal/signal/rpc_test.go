package signal

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"
)

// mockDaemon mimics signal-cli's HTTP daemon: /api/v1/check,
// /api/v1/rpc (send/listDevices) and /api/v1/events (SSE).
func mockDaemon(t *testing.T) *httptest.Server {
	t.Helper()
	mux := http.NewServeMux()
	mux.HandleFunc("/api/v1/check", func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusOK)
	})
	mux.HandleFunc("/api/v1/rpc", func(w http.ResponseWriter, r *http.Request) {
		var req struct {
			Method string `json:"method"`
		}
		if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
			w.WriteHeader(http.StatusBadRequest)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		switch req.Method {
		case "send":
			_, _ = w.Write([]byte(`{"jsonrpc":"2.0","result":{"timestamp":1700000000000,"results":[{"type":"SUCCESS"}]},"id":"signal-local-web"}`))
		case "listDevices":
			_, _ = w.Write([]byte(`{"jsonrpc":"2.0","result":[{"id":1,"name":"cli","createdTimestamp":1700000000000,"lastSeenTimestamp":1700000000000}],"id":"signal-local-web"}`))
		case "listContacts":
			_, _ = w.Write([]byte(`{"jsonrpc":"2.0","result":[{"number":"+12025550102","uuid":"22222222-2222-2222-2222-222222222222","nickName":"Alice","name":"Alice Fake","profile":{"givenName":"Alice","familyName":"Fake"}}],"id":"signal-local-web"}`))
		case "listGroups":
			_, _ = w.Write([]byte(`{"jsonrpc":"2.0","result":[{"id":"g1","name":"Fake Group","description":"Fake","isMember":true,"members":[{"number":"+12025550102","uuid":"22222222-2222-2222-2222-222222222222","isAdmin":false}]}],"id":"signal-local-web"}`))
		case "getUserStatus":
			_, _ = w.Write([]byte(`{"jsonrpc":"2.0","result":[{"recipient":"+12025550199","number":"+12025550199","uuid":null,"isRegistered":false},{"recipient":"+12025550101","number":"+12025550101","uuid":"11111111-1111-1111-1111-111111111111","isRegistered":true}],"id":"signal-local-web"}`))
		default:
			_, _ = w.Write([]byte(`{"jsonrpc":"2.0","error":{"code":-32600,"message":"unknown method"},"id":"signal-local-web"}`))
		}
	})
	mux.HandleFunc("/api/v1/events", func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "text/event-stream")
		_, _ = w.Write([]byte("id:1-1\nevent:receive\ndata:{\"account\":\"+12025550101\",\"envelope\":{\"sourceNumber\":\"+12025550102\",\"timestamp\":1700000000000,\"dataMessage\":{\"timestamp\":1700000000000,\"message\":\"hello\"}}}\n\n"))
		_, _ = w.Write([]byte(":\n"))
	})
	return httptest.NewServer(mux)
}

func TestDaemonSendAndDevices(t *testing.T) {
	srv := mockDaemon(t)
	defer srv.Close()
	d := NewDaemonClient(strings.TrimPrefix(srv.URL, "http://"), 5*time.Second)
	if !d.Available() {
		t.Fatal("daemon should answer /api/v1/check")
	}
	if ts, err := d.SendMessage(context.Background(), "22222222-2222-2222-2222-222222222222", "", SendRequest{Text: "hi"}); err != nil || ts != 1700000000000 {
		t.Fatalf("SendMessage must return the timestamp: %d %v", ts, err)
	}
	devs, err := d.Devices(context.Background())
	if err != nil {
		t.Fatalf("Devices: %v", err)
	}
	if len(devs) != 1 || devs[0].ID != 1 || devs[0].Name != "cli" {
		t.Fatalf("unexpected devices: %+v", devs)
	}
}

// TestSendMessageAddressing checks the RPC params for each chat kind:
// recipient (UUID/number), groupId, noteToSelf, plus the chosen
// timestamp when given.
func TestSendMessageAddressing(t *testing.T) {
	var lastParams string
	mux := http.NewServeMux()
	mux.HandleFunc("/api/v1/rpc", func(w http.ResponseWriter, r *http.Request) {
		var req struct {
			Params json.RawMessage `json:"params"`
		}
		if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
			w.WriteHeader(http.StatusBadRequest)
			return
		}
		lastParams = string(req.Params)
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"jsonrpc":"2.0","result":{},"id":"signal-local-web"}`))
	})
	srv := httptest.NewServer(mux)
	defer srv.Close()
	d := NewDaemonClient(strings.TrimPrefix(srv.URL, "http://"), 5*time.Second)
	own := "11111111-1111-1111-1111-111111111111"
	for _, tc := range []struct {
		chat, want string
	}{
		{"22222222-2222-2222-2222-222222222222", `"recipient":["22222222-2222-2222-2222-222222222222"]`},
		{"group:a/b+c", `"groupId":"a/b+c"`},
		{own, `"noteToSelf":true`},
	} {
		if _, err := d.SendMessage(context.Background(), tc.chat, own, SendRequest{Text: "hi", Timestamp: 123}); err != nil {
			t.Fatalf("SendMessage %s: %v", tc.chat, err)
		}
		if !strings.Contains(lastParams, tc.want) || !strings.Contains(lastParams, `"timestamp":123`) {
			t.Fatalf("chat %s: params %s missing %s / timestamp", tc.chat, lastParams, tc.want)
		}
	}
}

// rpcServer answers every call through answer, which gets the method
// and parameters and returns the "result" or "error" member.
func rpcServer(t *testing.T, answer func(method string, params map[string]any) string) *DaemonClient {
	t.Helper()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var req struct {
			Method string         `json:"method"`
			Params map[string]any `json:"params"`
		}
		_ = json.NewDecoder(r.Body).Decode(&req)
		_, _ = w.Write([]byte(`{"jsonrpc":"2.0","id":"x",` + answer(req.Method, req.Params) + `}`))
	}))
	t.Cleanup(srv.Close)
	return NewDaemonClient(strings.TrimPrefix(srv.URL, "http://"), 5*time.Second)
}

func TestEditSendsNoTimestamp(t *testing.T) {
	d := rpcServer(t, func(_ string, params map[string]any) string {
		if _, both := params["timestamp"]; both || params["editTimestamp"] == nil {
			t.Errorf("an edit must send editTimestamp only: %v", params)
		}
		return `"result":{"timestamp":222,"results":[]}`
	})
	ts, err := d.SendMessage(context.Background(), "alice", "", SendRequest{Text: "new", Timestamp: 1, EditTimestamp: 111})
	if err != nil || ts != 222 {
		t.Fatalf("edit must return the new version's timestamp: %d %v", ts, err)
	}
}

func TestGetAvatarFallsBackToProfile(t *testing.T) {
	noAvatar := `"error":{"code":-1,"message":"Could not find avatar"}`
	d := rpcServer(t, func(_ string, params map[string]any) string {
		if params["profile"] == "alice" {
			return `"result":{"data":"aGk="}`
		}
		if params["contact"] == "broken" {
			return `"error":{"code":-32603,"message":"An error occurred reading avatar"}`
		}
		return noAvatar
	})
	if data, err := d.GetAvatar(context.Background(), "alice"); err != nil || string(data) != "hi" {
		t.Fatalf("profile picture: %q %v", data, err)
	}
	if _, err := d.GetAvatar(context.Background(), "bob"); err != ErrNoAvatar {
		t.Fatalf("no picture must be ErrNoAvatar, got %v", err)
	}
	if _, err := d.GetAvatar(context.Background(), "broken"); err == nil || err == ErrNoAvatar {
		t.Fatalf("another failure must not look like \"no picture\", got %v", err)
	}
}

func TestDaemonContactsGroupsAndUserStatus(t *testing.T) {
	srv := mockDaemon(t)
	defer srv.Close()
	d := NewDaemonClient(strings.TrimPrefix(srv.URL, "http://"), 5*time.Second)
	contacts, err := d.ListContacts(context.Background(), true)
	if err != nil || len(contacts) != 1 || contacts[0].UUID != "22222222-2222-2222-2222-222222222222" || DisplayName(contacts[0]) != "Alice" {
		t.Fatalf("ListContacts: %+v %v", contacts, err)
	}
	groups, err := d.ListGroups(context.Background())
	if err != nil || len(groups) != 1 || groups[0].ID != "g1" || groups[0].Name != "Fake Group" || len(groups[0].Members) != 1 {
		t.Fatalf("ListGroups: %+v %v", groups, err)
	}
	if st, err := d.GetUserStatus(context.Background(), "+12025550199"); err != nil || st.UUID != "" || st.IsRegistered {
		t.Fatalf("number not on Signal: %+v %v", st, err)
	}
	st, err := d.GetUserStatus(context.Background(), "+12025550101")
	if err != nil || st.UUID != "11111111-1111-1111-1111-111111111111" || !st.IsRegistered {
		t.Fatalf("GetUserStatus: %+v %v", st, err)
	}
}

// TestSubscribeEventsSendsLastEventIDZero checks that the first
// events connection sends Last-Event-ID "0" (so the daemon replays
// kept events) and that a delivered message reaches the handler.
func TestSubscribeEventsSendsLastEventIDZero(t *testing.T) {
	var firstLastEventID string
	var mu sync.Mutex
	mux := http.NewServeMux()
	mux.HandleFunc("/api/v1/events", func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		if firstLastEventID == "" {
			firstLastEventID = r.Header.Get("Last-Event-ID")
		}
		mu.Unlock()
		w.Header().Set("Content-Type", "text/event-stream")
		_, _ = w.Write([]byte("id:1-1\nevent:receive\ndata:{\"account\":\"+12025550101\",\"envelope\":{\"sourceNumber\":\"+12025550102\",\"timestamp\":1700000000000,\"dataMessage\":{\"timestamp\":1700000000000,\"message\":\"hello\"}}}\n\n"))
	})
	srv := httptest.NewServer(mux)
	defer srv.Close()
	d := NewDaemonClient(strings.TrimPrefix(srv.URL, "http://"), 5*time.Second)
	got := make(chan Envelope, 10)
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan error, 1)
	go func() { done <- d.SubscribeEvents(ctx, "", func(_ string, env Envelope) { got <- env }) }()
	select {
	case env := <-got:
		if env.DataMessage == nil || env.DataMessage.Message != "hello" || env.SourceNumber != "+12025550102" {
			t.Fatalf("unexpected envelope: %+v", env)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("no message delivered")
	}
	cancel()
	select {
	case err := <-done:
		if err == nil {
			t.Fatal("expected ctx error on cancel")
		}
	case <-time.After(5 * time.Second):
		t.Fatal("SubscribeEvents did not stop after cancel")
	}
	mu.Lock()
	defer mu.Unlock()
	if firstLastEventID != "0" {
		t.Fatalf("first Last-Event-ID should be %q, got %q", "0", firstLastEventID)
	}
}

// An event that was cut off halfway must be asked for again, and the
// next connection continues after the last one that was handled.
func TestEventCutOffIsNotSkipped(t *testing.T) {
	event := func(id, text string) string {
		return "id:" + id + "\nevent:receive\ndata:{\"envelope\":{\"timestamp\":1,\"dataMessage\":{\"message\":\"" + text + "\"}}}\n"
	}
	asked := make(chan string, 10)
	n := 0
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		asked <- r.Header.Get("Last-Event-ID")
		if n++; n == 1 {
			_, _ = w.Write([]byte(event("7-1", "one") + "\n" + event("7-2", "two"))) // no blank line: incomplete
		} else {
			_, _ = w.Write([]byte(event("7-2", "two") + "\n"))
		}
	}))
	defer srv.Close()
	d := NewDaemonClient(strings.TrimPrefix(srv.URL, "http://"), 5*time.Second)
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	got := make(chan string, 10)
	go d.SubscribeEvents(ctx, "7-0", func(id string, env Envelope) { got <- id + " " + env.DataMessage.Message })
	for _, want := range []string{"7-1 one", "7-2 two"} {
		select {
		case g := <-got:
			if g != want {
				t.Fatalf("got %q, want %q", g, want)
			}
		case <-time.After(5 * time.Second):
			t.Fatalf("%q did not arrive", want)
		}
	}
	if a, b := <-asked, <-asked; a != "7-0" || b != "7-1" {
		t.Fatalf("Last-Event-ID: %q then %q", a, b)
	}
}

func TestSendReceiptParams(t *testing.T) {
	var lastParams string
	mux := http.NewServeMux()
	mux.HandleFunc("/api/v1/rpc", func(w http.ResponseWriter, r *http.Request) {
		var req struct {
			Method string          `json:"method"`
			Params json.RawMessage `json:"params"`
		}
		if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
			w.WriteHeader(http.StatusBadRequest)
			return
		}
		lastParams = string(req.Params)
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"jsonrpc":"2.0","result":{},"id":"signal-local-web"}`))
	})
	srv := httptest.NewServer(mux)
	defer srv.Close()
	d := NewDaemonClient(strings.TrimPrefix(srv.URL, "http://"), 5*time.Second)
	if err := d.SendReceipt(context.Background(), "22222222-2222-2222-2222-222222222222", []int64{10, 30}, "read"); err != nil {
		t.Fatalf("SendReceipt: %v", err)
	}
	if !strings.Contains(lastParams, `"recipient":"22222222-2222-2222-2222-222222222222"`) ||
		!strings.Contains(lastParams, `"targetTimestamp":[10,30]`) || !strings.Contains(lastParams, `"type":"read"`) {
		t.Fatalf("receipt params wrong: %s", lastParams)
	}
}

func TestParseSSEData(t *testing.T) {
	env, ok := parseEnvelope([]string{`{"envelope":{"sourceNumber":"+12025550102","timestamp":42,"dataMessage":{"timestamp":42,"message":"hello"}}}`})
	if !ok || env.SourceNumber != "+12025550102" || env.DataMessage == nil || env.DataMessage.Message != "hello" || env.Timestamp != 42 {
		t.Fatalf("unexpected: %+v ok=%v", env, ok)
	}
	if _, ok := parseEnvelope([]string{`{"envelope":{"sourceNumber":"+12025550102","syncMessage":{}}}`}); !ok {
		t.Fatal("sync envelopes must parse (they are handled later)")
	}
}
