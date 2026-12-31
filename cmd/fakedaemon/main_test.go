package main

import (
	"bufio"
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
)

func testServer(t *testing.T) *httptest.Server {
	t.Helper()
	srv := httptest.NewServer(newFakeServer("+12025550101").Handler())
	t.Cleanup(srv.Close)
	return srv
}

func rpcCall(t *testing.T, srv *httptest.Server, method string, params string) map[string]json.RawMessage {
	t.Helper()
	body := `{"jsonrpc":"2.0","method":"` + method + `","id":"test"`
	if params != "" {
		body += `,"params":` + params
	}
	body += `}`
	resp, err := http.Post(srv.URL+"/api/v1/rpc", "application/json", strings.NewReader(body))
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	var out map[string]json.RawMessage
	if err := json.NewDecoder(resp.Body).Decode(&out); err != nil {
		t.Fatal(err)
	}
	return out
}

func TestCheckAndRPC(t *testing.T) {
	srv := testServer(t)
	resp, err := http.Get(srv.URL + "/api/v1/check")
	if err != nil || resp.StatusCode != http.StatusOK {
		t.Fatalf("check: %v %d", err, resp.StatusCode)
	}
	resp.Body.Close()

	if out := rpcCall(t, srv, "send", `{"recipient":["+12025550102"],"message":"hi"}`); string(out["result"]) == "" || string(out["result"]) == "{}" {
		t.Fatalf("send should return a timestamp result, got %v", out)
	}
	if out := rpcCall(t, srv, "listContacts", `{"allRecipients":true}`); !strings.Contains(string(out["result"]), "Alice Fake") {
		t.Fatalf("listContacts should include canned contacts, got %v", out)
	}
	if out := rpcCall(t, srv, "listGroups", ``); !strings.Contains(string(out["result"]), "Fake Group") {
		t.Fatalf("listGroups should include canned group, got %v", out)
	}
	if out := rpcCall(t, srv, "getUserStatus", `{"recipient":["+12025550102"]}`); !strings.Contains(string(out["result"]), `"isRegistered":true`) {
		t.Fatalf("known number should be registered, got %v", out)
	}
	if out := rpcCall(t, srv, "getUserStatus", `{"recipient":["+12025550199"]}`); !strings.Contains(string(out["result"]), `"isRegistered":false`) {
		t.Fatalf("unknown number should be unregistered, got %v", out)
	}
	if out := rpcCall(t, srv, "bogusMethod", ``); len(out["error"]) == 0 {
		t.Fatalf("unknown method should error, got %v", out)
	}
}

func inject(t *testing.T, srv *httptest.Server, body string) {
	t.Helper()
	resp, err := http.Post(srv.URL+"/inject", "application/json", strings.NewReader(body))
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		data, _ := io.ReadAll(resp.Body)
		t.Fatalf("inject: %d %s", resp.StatusCode, data)
	}
}

// readDataLines starts an /events request and returns a channel of
// "data:" payloads, until ctx ends.
func readDataLines(ctx context.Context, srv *httptest.Server, lastEventID string) <-chan string {
	req, _ := http.NewRequestWithContext(ctx, http.MethodGet, srv.URL+"/api/v1/events", nil)
	if lastEventID != "" {
		req.Header.Set("Last-Event-ID", lastEventID)
	}
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		panic(err)
	}
	ch := make(chan string, 16)
	go func() {
		defer resp.Body.Close()
		sc := bufio.NewScanner(resp.Body)
		for sc.Scan() {
			if line := sc.Text(); strings.HasPrefix(line, "data:") {
				ch <- strings.TrimSpace(line[5:])
			}
		}
	}()
	return ch
}

func TestInjectReplayAndLive(t *testing.T) {
	srv := testServer(t)
	// Inject before connecting: an unknown Last-Event-ID replays all kept events.
	inject(t, srv, `{"sourceNumber":"+12025550102","timestamp":1700000000000,"dataMessage":{"timestamp":1700000000000,"message":"first"}}`)
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	data := readDataLines(ctx, srv, "999")
	select {
	case got := <-data:
		if !strings.Contains(got, `"message":"first"`) {
			t.Fatalf("replay should deliver first message, got %s", got)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("replay did not arrive")
	}
	// A live injection reaches the connected client.
	inject(t, srv, `{"account":"+12025550101","envelope":{"sourceNumber":"+12025550102","timestamp":1700000000001,"dataMessage":{"timestamp":1700000000001,"message":"second"}}}`)
	select {
	case got := <-data:
		if !strings.Contains(got, `"message":"second"`) {
			t.Fatalf("live inject should deliver second message, got %s", got)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("live inject did not arrive")
	}
}
