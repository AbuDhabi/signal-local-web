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

	if out := rpcCall(t, srv, "listContacts", `{"allRecipients":true}`); !strings.Contains(string(out["result"]), "Alice Fake") || !strings.Contains(string(out["result"]), `"messageExpirationTime":3600`) {
		t.Fatalf("listContacts should include canned contacts and timers, got %v", out)
	}
	if out := rpcCall(t, srv, "listGroups", ``); !strings.Contains(string(out["result"]), "Fake Group") || !strings.Contains(string(out["result"]), `"messageExpirationTime":0`) {
		t.Fatalf("listGroups should include the canned group and timer, got %v", out)
	}
	for number, want := range map[string]string{
		"+12025550102": `[{"isRegistered":true,"number":"+12025550102","recipient":"+12025550102","uuid":"` + aliceUUID + `"}]`,
		"+12025550199": `[{"isRegistered":false,"number":"+12025550199","recipient":"+12025550199","uuid":null}]`,
	} {
		if out := rpcCall(t, srv, "getUserStatus", `{"recipient":["`+number+`"]}`); string(out["result"]) != want {
			t.Fatalf("getUserStatus %s: got %s, want %s", number, out["result"], want)
		}
	}
	if out := rpcCall(t, srv, "bogusMethod", ``); len(out["error"]) == 0 {
		t.Fatalf("unknown method should error, got %v", out)
	}
}

// wantError checks that a call fails with a message containing want.
func wantError(t *testing.T, srv *httptest.Server, method, params, want string) {
	t.Helper()
	if out := rpcCall(t, srv, method, params); !strings.Contains(string(out["error"]), want) {
		t.Fatalf("%s %s: want error %q, got %s", method, params, want, out)
	}
}

func TestSendLikeSignalCLI(t *testing.T) {
	srv := testServer(t)
	out := rpcCall(t, srv, "send", `{"recipient":["`+aliceUUID+`"],"message":"hi","timestamp":1700000000000}`)
	if string(out["result"]) != `{"results":[{"type":"SUCCESS"}],"timestamp":1700000000000}` {
		t.Fatalf("send must echo the timestamp: %s", out)
	}
	out = rpcCall(t, srv, "send", `{"recipient":["`+aliceUUID+`"],"message":"hi","editTimestamp":1700000000000}`)
	if !strings.Contains(string(out["result"]), `"timestamp":1`) || strings.Contains(string(out["result"]), "1700000000000") {
		t.Fatalf("an edit gets a new timestamp: %s", out)
	}
	wantError(t, srv, "send", `{"recipient":["`+aliceUUID+`"],"message":"hi","timestamp":1,"editTimestamp":2}`, "cannot be combined with --edit-timestamp")
	wantError(t, srv, "send", `{"recipient":["`+aliceUUID+`"],"message":"hi","timestamp":99999999999999}`, "must be in the past")
	wantError(t, srv, "send", `{"message":"hi"}`, "No recipients given")
}

func TestParseDataURI(t *testing.T) {
	mediaType, name, data, err := parseDataURI("data:application/pdf;filename=Invoice%2C+May.pdf;base64,aGVsbG8=")
	if err != nil || mediaType != "application/pdf" || name != "Invoice, May.pdf" || string(data) != "hello" {
		t.Fatalf("escaped name: %q %q %q %v", mediaType, name, data, err)
	}
	// An unescaped comma ends the name and starts the data.
	if _, name, data, _ := parseDataURI("data:application/pdf;filename=Invoice, May.pdf;base64,aGVsbG8="); name == "Invoice, May.pdf" || string(data) == "hello" {
		t.Fatalf("an unescaped comma must corrupt the attachment, as in signal-cli: %q %q", name, data)
	}
}

func TestPictures(t *testing.T) {
	srv := testServer(t)
	wantError(t, srv, "getAvatar", `{"contact":"`+aliceUUID+`"}`, "Could not find avatar")
	wantError(t, srv, "getAvatar", `{"profile":"`+bobUUID+`"}`, "Could not find avatar")
	for method, params := range map[string]string{"getAvatar": `{"profile":"` + aliceUUID + `"}`, "getAttachment": `{"id":"x","recipient":"` + aliceUUID + `"}`} {
		var res struct{ Data []byte }
		if err := json.Unmarshal(rpcCall(t, srv, method, params)["result"], &res); err != nil || http.DetectContentType(res.Data) != "image/png" {
			t.Fatalf("%s must return a PNG: %v %s", method, err, http.DetectContentType(res.Data))
		}
	}
}

func TestBlockAndGroups(t *testing.T) {
	srv := testServer(t)
	rpcCall(t, srv, "block", `{"recipient":["`+aliceUUID+`"]}`)
	if out := rpcCall(t, srv, "listContacts", ``); !strings.Contains(string(out["result"]), `"isBlocked":true`) {
		t.Fatalf("block must show in listContacts: %s", out)
	}
	rpcCall(t, srv, "unblock", `{"recipient":["`+aliceUUID+`"]}`)
	if out := rpcCall(t, srv, "listContacts", ``); strings.Contains(string(out["result"]), `"isBlocked":true`) {
		t.Fatalf("unblock must show in listContacts: %s", out)
	}
	var created struct{ GroupID string }
	json.Unmarshal(rpcCall(t, srv, "updateGroup", `{"name":"New","member":["`+aliceUUID+`"]}`)["result"], &created)
	if created.GroupID == "" {
		t.Fatal("creating a group must return its id")
	}
	rpcCall(t, srv, "send", `{"groupId":"`+created.GroupID+`","message":"hi"}`)
	rpcCall(t, srv, "quitGroup", `{"groupId":"`+created.GroupID+`"}`)
	wantError(t, srv, "send", `{"groupId":"`+created.GroupID+`","message":"hi"}`, "not a group member")
}

func TestFaults(t *testing.T) {
	srv := testServer(t)
	post := func(body string) {
		resp, err := http.Post(srv.URL+"/fault", "application/json", strings.NewReader(body))
		if err != nil || resp.StatusCode != http.StatusOK {
			t.Fatalf("fault: %v %v", err, resp)
		}
		resp.Body.Close()
	}
	post(`{"method":"listDevices","delay":"50ms","error":"boom"}`)
	start := time.Now()
	wantError(t, srv, "listDevices", ``, "boom")
	if time.Since(start) < 50*time.Millisecond {
		t.Fatal("the delay was not applied")
	}
	post(`{}`)
	if out := rpcCall(t, srv, "listDevices", ``); len(out["error"]) != 0 {
		t.Fatalf("clearing must remove the fault: %s", out)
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
	// A known id replays only what came after it, one from an earlier
	// run replays everything.
	fake := newFakeServer("+12025550101")
	id := fake.publish("a")
	fake.publish("b")
	if got := fake.eventsAfter(id); len(got) != 1 || got[0].payload != "b" {
		t.Fatalf("known id: %+v", got)
	}
	if got := fake.eventsAfter("1700000000000-1"); len(got) != 2 {
		t.Fatalf("id of an earlier run: %+v", got)
	}
}
