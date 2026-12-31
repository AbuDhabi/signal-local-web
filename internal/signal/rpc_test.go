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
			_, _ = w.Write([]byte(`{"jsonrpc":"2.0","result":{"timestamp":1700000000000},"id":"signal-local-web"}`))
		case "listDevices":
			_, _ = w.Write([]byte(`{"jsonrpc":"2.0","result":[{"id":1,"name":"cli","createdTimestamp":1700000000000,"lastSeenTimestamp":1700000000000}],"id":"signal-local-web"}`))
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
	if err := d.SendChat(context.Background(), "22222222-2222-2222-2222-222222222222", "", "hi", 0); err != nil {
		t.Fatalf("SendChat: %v", err)
	}
	devs, err := d.Devices(context.Background())
	if err != nil {
		t.Fatalf("Devices: %v", err)
	}
	if len(devs) != 1 || devs[0].ID != 1 || devs[0].Name != "cli" {
		t.Fatalf("unexpected devices: %+v", devs)
	}
}

// TestSendChatAddressing checks the RPC params for each chat kind:
// recipient (UUID/number), groupId, noteToSelf, plus the chosen
// timestamp when given.
func TestSendChatAddressing(t *testing.T) {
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
		if err := d.SendChat(context.Background(), tc.chat, own, "hi", 123); err != nil {
			t.Fatalf("SendChat %s: %v", tc.chat, err)
		}
		if !strings.Contains(lastParams, tc.want) || !strings.Contains(lastParams, `"timestamp":123`) {
			t.Fatalf("chat %s: params %s missing %s / timestamp", tc.chat, lastParams, tc.want)
		}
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
	got := make(chan Envelope, 1)
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan error, 1)
	go func() { done <- d.SubscribeEvents(ctx, func(env Envelope) { got <- env }) }()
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

func TestParseSSEData(t *testing.T) {
	env, ok := parseEnvelope([]string{`{"envelope":{"sourceNumber":"+12025550102","timestamp":42,"dataMessage":{"timestamp":42,"message":"hello"}}}`})
	if !ok || env.SourceNumber != "+12025550102" || env.DataMessage == nil || env.DataMessage.Message != "hello" || env.Timestamp != 42 {
		t.Fatalf("unexpected: %+v ok=%v", env, ok)
	}
	if _, ok := parseEnvelope([]string{`{"envelope":{"sourceNumber":"+12025550102","syncMessage":{}}}`}); !ok {
		t.Fatal("sync envelopes must parse (they are handled later)")
	}
}
