package web

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/AbuDhabi/signal-local-web/internal/config"
	"github.com/AbuDhabi/signal-local-web/internal/signal"
	"github.com/AbuDhabi/signal-local-web/internal/store"
)

type fakeClient struct {
	sent []signal.Message
}

func (f *fakeClient) Available() bool { return true }
func (f *fakeClient) Send(_ context.Context, recipient, text string) error {
	f.sent = append(f.sent, signal.Message{Recipient: recipient, Text: text})
	return nil
}
func (f *fakeClient) Register(_ context.Context, _ string) error         { return nil }
func (f *fakeClient) Verify(_ context.Context, _ string) error           { return nil }
func (f *fakeClient) Devices(_ context.Context) ([]signal.Device, error) { return nil, nil }
func (f *fakeClient) SubscribeEvents(ctx context.Context, _ func(signal.Message)) error {
	<-ctx.Done()
	return ctx.Err()
}
func (f *fakeClient) DaemonState() (string, string)       { return "up", "" }
func (f *fakeClient) StartDaemon(_ context.Context) error { return nil }
func (f *fakeClient) StopDaemon()                         {}
func (f *fakeClient) StartLink(_ string) (string, string, error) {
	return "sgnl://linkdevice?uuid=test", `<svg xmlns="http://www.w3.org/2000/svg" viewBox="0 0 10 10"></svg>`, nil
}
func (f *fakeClient) LinkStatus() signal.LinkStatus {
	return signal.LinkStatus{State: "linked", URI: "sgnl://linkdevice?uuid=test", Account: "+12025550101"}
}

func setup(t *testing.T) http.Handler {
	t.Helper()
	cfg := &config.Config{Addr: "127.0.0.1:8080", CLICommand: []string{"flatpak", "run", "org.asamk.SignalCli", "signal-cli"}, Account: "+12025550101", RPCAddr: "127.0.0.1:7584"}
	st, err := store.New("")
	if err != nil {
		t.Fatal(err)
	}
	return New(cfg, &fakeClient{}, st).Handler()
}

func TestHealthAndSend(t *testing.T) {
	h := setup(t)
	rec := httptest.NewRecorder()
	req := httptest.NewRequest(http.MethodGet, "/api/health", nil)
	req.RemoteAddr = "127.0.0.1:1234"
	req.Host = "127.0.0.1:8080"
	h.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("health: %d", rec.Code)
	}

	rec = httptest.NewRecorder()
	req = httptest.NewRequest(http.MethodPost, "/api/send", strings.NewReader(`{"recipient":"+12025550102","text":"hi"}`))
	req.RemoteAddr = "127.0.0.1:1234"
	req.Host = "127.0.0.1:8080"
	h.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("send: %d %s", rec.Code, rec.Body.String())
	}

	rec = httptest.NewRecorder()
	req = httptest.NewRequest(http.MethodGet, "/api/messages?recipient=%2B12025550102", nil)
	req.RemoteAddr = "127.0.0.1:1234"
	req.Host = "127.0.0.1:8080"
	h.ServeHTTP(rec, req)
	var msgs []signal.Message
	if err := json.NewDecoder(rec.Body).Decode(&msgs); err != nil {
		t.Fatalf("decode messages: %v", err)
	}
	if len(msgs) != 1 || msgs[0].Text != "hi" {
		t.Fatalf("expected sent message recorded, got %+v", msgs)
	}
}

func TestLinkEndpoints(t *testing.T) {
	h := setup(t)
	rec := httptest.NewRecorder()
	req := httptest.NewRequest(http.MethodPost, "/api/link", strings.NewReader(`{"name":"web"}`))
	req.RemoteAddr = "127.0.0.1:1234"
	req.Host = "127.0.0.1:8080"
	h.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), "sgnl://linkdevice") {
		t.Fatalf("link: %d %s", rec.Code, rec.Body.String())
	}

	rec = httptest.NewRecorder()
	req = httptest.NewRequest(http.MethodGet, "/api/link/status", nil)
	req.RemoteAddr = "127.0.0.1:1234"
	req.Host = "127.0.0.1:8080"
	h.ServeHTTP(rec, req)
	var st struct {
		State   string `json:"state"`
		Account string `json:"account"`
	}
	if err := json.NewDecoder(rec.Body).Decode(&st); err != nil || st.State != "linked" || st.Account != "+12025550101" {
		t.Fatalf("link status: %d %v", rec.Code, st)
	}
}

func TestRejectsNonLoopback(t *testing.T) {
	h := setup(t)
	rec := httptest.NewRecorder()
	req := httptest.NewRequest(http.MethodGet, "/api/health", nil)
	req.RemoteAddr = "192.168.1.10:1234"
	h.ServeHTTP(rec, req)
	if rec.Code != http.StatusForbidden {
		t.Fatalf("expected 403 for non-loopback, got %d", rec.Code)
	}
}
