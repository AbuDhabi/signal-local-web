package web

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"mime/multipart"
	"time"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/AbuDhabi/signal-local-web/internal/config"
	"github.com/AbuDhabi/signal-local-web/internal/signal"
	"github.com/AbuDhabi/signal-local-web/internal/store"
)

type fakeClient struct {
	sent       []signal.Message
	registered string
	failSend   bool
	receipts   []fakeReceipt
}

type fakeReceipt struct {
	Recipient string
	Timestamps []int64
	Type      string
}

func (f *fakeClient) Available() bool { return true }
func (f *fakeClient) SendMessage(_ context.Context, chatID string, req signal.SendRequest) error {
	if f.failSend {
		return fmt.Errorf("daemon unreachable")
	}
	f.sent = append(f.sent, signal.Message{ChatID: chatID, Text: req.Text})
	return nil
}
func (f *fakeClient) OwnUUID(_ context.Context) (string, error) {
	return "11111111-1111-1111-1111-111111111111", nil
}
func (f *fakeClient) GetUserStatus(_ context.Context, number string) (signal.UserStatus, error) {
	if number == "+12025550102" {
		return signal.UserStatus{UUID: "22222222-2222-2222-2222-222222222222", IsRegistered: true}, nil
	}
	return signal.UserStatus{IsRegistered: false}, nil
}
func (f *fakeClient) Contacts(_ context.Context, _ bool) ([]signal.Contact, error) {
	return []signal.Contact{
		{Number: "+12025550102", UUID: "22222222-2222-2222-2222-222222222222", Name: "Alice Fake", NickName: "Alice"},
		{Number: "+12025550103", UUID: "33333333-3333-3333-3333-333333333333", Name: "Bob Fake", NickName: "Bob"},
	}, nil
}
func (f *fakeClient) Groups(_ context.Context) ([]signal.Group, error) {
	return []signal.Group{{ID: "g1", Name: "Fake Group"}}, nil
}
func (f *fakeClient) SendSyncRequest(_ context.Context) error { return nil }
func (f *fakeClient) UpdateGroup(_ context.Context, groupID, name string, members []string) (string, error) {
	if groupID == "" {
		return "newgroup", nil
	}
	return groupID, nil
}
func (f *fakeClient) QuitGroup(_ context.Context, groupID string) error {
	f.sent = append(f.sent, signal.Message{ChatID: groupID, Text: "quit"})
	return nil
}
func (f *fakeClient) Block(_ context.Context, chatID string, blocked bool) error {
	f.sent = append(f.sent, signal.Message{ChatID: chatID, Text: "block:" + fmt.Sprint(blocked)})
	return nil
}
func (f *fakeClient) GetAvatar(_ context.Context, chatID string) ([]byte, error) {
	if chatID == "22222222-2222-2222-2222-222222222222" {
		return []byte{0x89, 'P', 'N', 'G', 0, 0, 0, 0}, nil
	}
	return nil, fmt.Errorf("no avatar")
}
func (f *fakeClient) RemoteDelete(_ context.Context, chatID string, targetTimestamp int64) error {
	f.sent = append(f.sent, signal.Message{ChatID: chatID, Text: "delete:" + fmt.Sprint(targetTimestamp)})
	return nil
}
func (f *fakeClient) SendReaction(_ context.Context, chatID, emoji, targetAuthor string, targetTimestamp int64, remove bool) error {
	f.sent = append(f.sent, signal.Message{ChatID: chatID, Text: "reaction:" + emoji + ":" + fmt.Sprint(remove)})
	return nil
}
func (f *fakeClient) GetAttachment(_ context.Context, id, _ string) ([]byte, error) {
	if id == "" {
		return nil, fmt.Errorf("missing id")
	}
	return []byte("fake-attachment-bytes"), nil
}
func (f *fakeClient) SendTyping(_ context.Context, chatID string, stop bool) error {
	f.sent = append(f.sent, signal.Message{ChatID: chatID, Text: "typing:" + fmt.Sprint(stop)})
	return nil
}
func (f *fakeClient) SendReceipt(_ context.Context, recipient string, timestamps []int64, typ string) error {
	f.receipts = append(f.receipts, fakeReceipt{Recipient: recipient, Timestamps: timestamps, Type: typ})
	return nil
}
func (f *fakeClient) Register(_ context.Context, number, _ string) error {
	f.registered = number
	return nil
}
func (f *fakeClient) Verify(_ context.Context, _ string) error           { return nil }
func (f *fakeClient) RegisteredNumber() string                           { return f.registered }
func (f *fakeClient) Devices(_ context.Context) ([]signal.Device, error) { return nil, nil }
func (f *fakeClient) SubscribeEvents(ctx context.Context, _ func(signal.Envelope)) error {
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
	req = httptest.NewRequest(http.MethodPost, "/api/send", strings.NewReader(`{"chat_id":"22222222-2222-2222-2222-222222222222","text":"hi"}`))
	req.RemoteAddr = "127.0.0.1:1234"
	req.Host = "127.0.0.1:8080"
	req.Header.Set("Content-Type", "application/json")
	h.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("send: %d %s", rec.Code, rec.Body.String())
	}

	rec = httptest.NewRecorder()
	req = httptest.NewRequest(http.MethodGet, "/api/messages?chat_id=22222222-2222-2222-2222-222222222222", nil)
	req.RemoteAddr = "127.0.0.1:1234"
	req.Host = "127.0.0.1:8080"
	h.ServeHTTP(rec, req)
	var msgs []signal.Message
	if err := json.NewDecoder(rec.Body).Decode(&msgs); err != nil {
		t.Fatalf("decode messages: %v", err)
	}
	if len(msgs) != 1 || msgs[0].Text != "hi" || msgs[0].ChatID != "22222222-2222-2222-2222-222222222222" {
		t.Fatalf("expected sent message recorded, got %+v", msgs)
	}
}

func TestConversationsEnriched(t *testing.T) {
	cfg := &config.Config{Addr: "127.0.0.1:8080", CLICommand: []string{"flatpak", "run", "org.asamk.SignalCli"}, Account: "+12025550101", RPCAddr: "127.0.0.1:7584"}
	st, err := store.New("")
	if err != nil {
		t.Fatal(err)
	}
	st.Add([]signal.Message{
		{ChatID: "22222222-2222-2222-2222-222222222222", Author: "22222222-2222-2222-2222-222222222222", Text: "hi", Timestamp: 1, Direction: "incoming", Status: "received"},
		{ChatID: "group:g1", Author: "22222222-2222-2222-2222-222222222222", Text: "group", Timestamp: 2, Direction: "incoming", Status: "received"},
		{ChatID: "11111111-1111-1111-1111-111111111111", Author: "11111111-1111-1111-1111-111111111111", Text: "note", Timestamp: 3, Direction: "outgoing", Status: "sent"},
	})
	h := New(cfg, &fakeClient{}, st).Handler()
	rec := httptest.NewRecorder()
	req := httptest.NewRequest(http.MethodGet, "/api/conversations", nil)
	req.RemoteAddr = "127.0.0.1:1234"
	req.Host = "127.0.0.1:8080"
	h.ServeHTTP(rec, req)
	var convs []signal.Conversation
	if err := json.NewDecoder(rec.Body).Decode(&convs); err != nil {
		t.Fatalf("decode: %v", err)
	}
	byID := map[string]signal.Conversation{}
	for _, c := range convs {
		byID[c.ChatID] = c
	}
	if byID["22222222-2222-2222-2222-222222222222"].Name != "Alice" || byID["22222222-2222-2222-2222-222222222222"].Type != "direct" {
		t.Fatalf("direct chat not enriched: %+v", byID)
	}
	if byID["group:g1"].Name != "Fake Group" || byID["group:g1"].Type != "group" {
		t.Fatalf("group chat not enriched: %+v", byID)
	}
	if byID["11111111-1111-1111-1111-111111111111"].Name != "Note to Self" || byID["11111111-1111-1111-1111-111111111111"].Type != "self" {
		t.Fatalf("own chat must be Note to Self: %+v", byID)
	}
}

func TestSendFailureKeepsFailedMessage(t *testing.T) {
	cfg := &config.Config{Addr: "127.0.0.1:8080", CLICommand: []string{"flatpak", "run", "org.asamk.SignalCli"}, Account: "+12025550101", RPCAddr: "127.0.0.1:7584"}
	st, err := store.New("")
	if err != nil {
		t.Fatal(err)
	}
	h := New(cfg, &fakeClient{failSend: true}, st).Handler()
	rec := httptest.NewRecorder()
	req := httptest.NewRequest(http.MethodPost, "/api/send", strings.NewReader(`{"chat_id":"22222222-2222-2222-2222-222222222222","text":"hi"}`))
	req.RemoteAddr = "127.0.0.1:1234"
	req.Host = "127.0.0.1:8080"
	req.Header.Set("Content-Type", "application/json")
	h.ServeHTTP(rec, req)
	if rec.Code != http.StatusBadGateway {
		t.Fatalf("expected 502, got %d", rec.Code)
	}
	msgs := st.MessagesFor("22222222-2222-2222-2222-222222222222")
	if len(msgs) != 1 || msgs[0].Status != "failed" {
		t.Fatalf("failed send must be kept: %+v", msgs)
	}
}

func TestNextSendTimestampUniqueAndPast(t *testing.T) {
	cfg := &config.Config{Addr: "127.0.0.1:8080", Account: "+12025550101"}
	st, err := store.New("")
	if err != nil {
		t.Fatal(err)
	}
	s := New(cfg, &fakeClient{}, st)
	seen := map[int64]bool{}
	for i := 0; i < 10; i++ {
		ts := s.nextSendTimestamp()
		if seen[ts] {
			t.Fatalf("timestamp %d reused", ts)
		}
		seen[ts] = true
		if ts >= time.Now().UnixMilli() {
			t.Fatalf("timestamp %d must be strictly in the past", ts)
		}
	}
}

func TestMessagesPaginationAndChatState(t *testing.T) {
	h := setup(t)
	// Seed 3 messages via /api/send is slow; use the store directly
	// through a fresh server is overkill — instead verify limit
	// behaviour on the one sent message from TestHealthAndSend style.
	rec := httptest.NewRecorder()
	req := httptest.NewRequest(http.MethodPost, "/api/send", strings.NewReader(`{"chat_id":"22222222-2222-2222-2222-222222222222","text":"hi"}`))
	req.RemoteAddr = "127.0.0.1:1234"
	req.Host = "127.0.0.1:8080"
	req.Header.Set("Content-Type", "application/json")
	h.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("send: %d %s", rec.Code, rec.Body.String())
	}
	rec = httptest.NewRecorder()
	req = httptest.NewRequest(http.MethodGet, "/api/messages?chat_id=22222222-2222-2222-2222-222222222222&limit=1", nil)
	req.RemoteAddr = "127.0.0.1:1234"
	req.Host = "127.0.0.1:8080"
	h.ServeHTTP(rec, req)
	var msgs []signal.Message
	if err := json.NewDecoder(rec.Body).Decode(&msgs); err != nil || len(msgs) != 1 {
		t.Fatalf("limit=1 should return 1 message: %+v %v", msgs, err)
	}
	// before= the message's timestamp excludes it.
	rec = httptest.NewRecorder()
	req = httptest.NewRequest(http.MethodGet, "/api/messages?chat_id=22222222-2222-2222-2222-222222222222&before=" + strings.TrimSpace(fmt.Sprint(msgs[0].Timestamp)), nil)
	req.RemoteAddr = "127.0.0.1:1234"
	req.Host = "127.0.0.1:8080"
	h.ServeHTTP(rec, req)
	var older []signal.Message
	if err := json.NewDecoder(rec.Body).Decode(&older); err != nil || len(older) != 0 {
		t.Fatalf("before should exclude the newest: %+v %v", older, err)
	}
	// Draft round-trip.
	rec = httptest.NewRecorder()
	req = httptest.NewRequest(http.MethodPost, "/api/chat-state?chat_id=22222222-2222-2222-2222-222222222222", strings.NewReader(`{"draft":"unsent"}`))
	req.RemoteAddr = "127.0.0.1:1234"
	req.Host = "127.0.0.1:8080"
	req.Header.Set("Content-Type", "application/json")
	h.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("chat-state POST: %d %s", rec.Code, rec.Body.String())
	}
	rec = httptest.NewRecorder()
	req = httptest.NewRequest(http.MethodGet, "/api/chat-state?chat_id=22222222-2222-2222-2222-222222222222", nil)
	req.RemoteAddr = "127.0.0.1:1234"
	req.Host = "127.0.0.1:8080"
	h.ServeHTTP(rec, req)
	var state store.ChatState
	if err := json.NewDecoder(rec.Body).Decode(&state); err != nil || state.Draft != "unsent" {
		t.Fatalf("chat-state GET draft: %+v %v", state, err)
	}
}

func TestContactsAndUserStatus(t *testing.T) {
	h := setup(t)
	rec := httptest.NewRecorder()
	req := httptest.NewRequest(http.MethodGet, "/api/contacts", nil)
	req.RemoteAddr = "127.0.0.1:1234"
	req.Host = "127.0.0.1:8080"
	h.ServeHTTP(rec, req)
	var contacts []signal.Contact
	if err := json.NewDecoder(rec.Body).Decode(&contacts); err != nil || len(contacts) == 0 {
		t.Fatalf("contacts: %+v %v", contacts, err)
	}
	rec = httptest.NewRecorder()
	req = httptest.NewRequest(http.MethodGet, "/api/user-status?number=%2B12025550102", nil)
	req.RemoteAddr = "127.0.0.1:1234"
	req.Host = "127.0.0.1:8080"
	h.ServeHTTP(rec, req)
	var st signal.UserStatus
	if err := json.NewDecoder(rec.Body).Decode(&st); err != nil || !st.IsRegistered || st.UUID != "22222222-2222-2222-2222-222222222222" {
		t.Fatalf("user-status registered: %+v %v", st, err)
	}
	rec = httptest.NewRecorder()
	req = httptest.NewRequest(http.MethodGet, "/api/user-status?number=%2B12025550199", nil)
	req.RemoteAddr = "127.0.0.1:1234"
	req.Host = "127.0.0.1:8080"
	h.ServeHTTP(rec, req)
	var st2 signal.UserStatus
	if err := json.NewDecoder(rec.Body).Decode(&st2); err != nil || st2.IsRegistered {
		t.Fatalf("user-status unregistered: %+v %v", st2, err)
	}
}

func TestMarkReadSendsReceiptPerAuthor(t *testing.T) {
	cfg := &config.Config{Addr: "127.0.0.1:8080", CLICommand: []string{"flatpak", "run", "org.asamk.SignalCli"}, Account: "+12025550101", RPCAddr: "127.0.0.1:7584"}
	st, err := store.New("")
	if err != nil {
		t.Fatal(err)
	}
	st.Add([]signal.Message{
		{ChatID: "group:g1", Author: "22222222-2222-2222-2222-222222222222", Text: "a", Timestamp: 10, Direction: "incoming", Status: "received"},
		{ChatID: "group:g1", Author: "33333333-3333-3333-3333-333333333333", Text: "b", Timestamp: 20, Direction: "incoming", Status: "received"},
		{ChatID: "group:g1", Author: "22222222-2222-2222-2222-222222222222", Text: "c", Timestamp: 30, Direction: "incoming", Status: "received"},
	})
	fc := &fakeClient{}
	h := New(cfg, fc, st).Handler()
	rec := httptest.NewRecorder()
	req := httptest.NewRequest(http.MethodPost, "/api/read", strings.NewReader(`{"chat_id":"group:g1"}`))
	req.RemoteAddr = "127.0.0.1:1234"
	req.Host = "127.0.0.1:8080"
	req.Header.Set("Content-Type", "application/json")
	h.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("read: %d %s", rec.Code, rec.Body.String())
	}
	if len(fc.receipts) != 2 {
		t.Fatalf("one receipt per author expected, got %+v", fc.receipts)
	}
	if st.GetChatState("group:g1").LastRead != 30 {
		t.Fatalf("last read should advance to 30, got %d", st.GetChatState("group:g1").LastRead)
	}
	if convs := st.Conversations(); len(convs) != 1 || convs[0].Unread != 0 {
		t.Fatalf("unread should be cleared: %+v", convs)
	}
}

func TestRetryFailedMessage(t *testing.T) {
	cfg := &config.Config{Addr: "127.0.0.1:8080", CLICommand: []string{"flatpak", "run", "org.asamk.SignalCli"}, Account: "+12025550101", RPCAddr: "127.0.0.1:7584"}
	st, err := store.New("")
	if err != nil {
		t.Fatal(err)
	}
	st.Add([]signal.Message{{ChatID: "22222222-2222-2222-2222-222222222222", Author: "11111111-1111-1111-1111-111111111111", Text: "hi", Timestamp: 42, Direction: "outgoing", Status: "failed"}})
	h := New(cfg, &fakeClient{}, st).Handler()
	rec := httptest.NewRecorder()
	req := httptest.NewRequest(http.MethodPost, "/api/retry", strings.NewReader(`{"chat_id":"22222222-2222-2222-2222-222222222222","timestamp":42}`))
	req.RemoteAddr = "127.0.0.1:1234"
	req.Host = "127.0.0.1:8080"
	req.Header.Set("Content-Type", "application/json")
	h.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("retry: %d %s", rec.Code, rec.Body.String())
	}
	msgs := st.MessagesFor("22222222-2222-2222-2222-222222222222")
	if len(msgs) != 1 || msgs[0].Status != "sent" || msgs[0].Text != "hi" || msgs[0].Timestamp == 42 {
		t.Fatalf("retry should replace the failed entry with a sent one: %+v", msgs)
	}
}

func TestAttachmentInlineVsDownload(t *testing.T) {
	cfg := &config.Config{Addr: "127.0.0.1:8080", CLICommand: []string{"flatpak", "run", "org.asamk.SignalCli"}, Account: "+12025550101", RPCAddr: "127.0.0.1:7584"}
	st, err := store.New("")
	if err != nil {
		t.Fatal(err)
	}
	st.Add([]signal.Message{
		{ID: "22222222-2222-2222-2222-222222222222:1", ChatID: "22222222-2222-2222-2222-222222222222", Author: "22222222-2222-2222-2222-222222222222", Timestamp: 1, Direction: "incoming",
			Attachments: []signal.Attachment{
				{ID: "a1", ContentType: "image/png", Filename: "pic.png"},
				{ID: "a2", ContentType: "text/html", Filename: "evil.html"},
			}},
	})
	h := New(cfg, &fakeClient{}, st).Handler()
	get := func(q string) *httptest.ResponseRecorder {
		rec := httptest.NewRecorder()
		req := httptest.NewRequest(http.MethodGet, "/api/attachment?message_id=22222222-2222-2222-2222-222222222222:1&index=" + q, nil)
		req.RemoteAddr = "127.0.0.1:1234"
		req.Host = "127.0.0.1:8080"
		h.ServeHTTP(rec, req)
		return rec
	}
	if rec := get("0"); rec.Code != http.StatusOK || rec.Header().Get("Content-Type") != "image/png" || rec.Header().Get("Content-Disposition") != "" {
		t.Fatalf("image must be inline: %d %v", rec.Code, rec.Header())
	}
	if rec := get("1"); rec.Code != http.StatusOK || !strings.HasPrefix(rec.Header().Get("Content-Disposition"), "attachment") {
		t.Fatalf("HTML must be a download: %d %v", rec.Code, rec.Header())
	}
}

func TestUploadThenSendAttachment(t *testing.T) {
	dir := t.TempDir()
	cfg := &config.Config{Addr: "127.0.0.1:8080", CLICommand: []string{"flatpak", "run", "org.asamk.SignalCli"}, Account: "+12025550101", RPCAddr: "127.0.0.1:7584", DataDir: dir}
	st, err := store.New("")
	if err != nil {
		t.Fatal(err)
	}
	h := New(cfg, &fakeClient{}, st).Handler()
	var buf bytes.Buffer
	mw := multipart.NewWriter(&buf)
	fw, err := mw.CreateFormFile("file", "pic.png")
	if err != nil {
		t.Fatal(err)
	}
	fw.Write([]byte("png-bytes"))
	mw.Close()
	rec := httptest.NewRecorder()
	req := httptest.NewRequest(http.MethodPost, "/api/upload", &buf)
	req.RemoteAddr = "127.0.0.1:1234"
	req.Host = "127.0.0.1:8080"
	req.Header.Set("Content-Type", mw.FormDataContentType())
	h.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("upload: %d %s", rec.Code, rec.Body.String())
	}
	var up struct {
		Filename string `json:"filename"`
	}
	if err := json.NewDecoder(rec.Body).Decode(&up); err != nil || up.Filename == "" {
		t.Fatalf("upload response: %+v %v", up, err)
	}
	rec = httptest.NewRecorder()
	req = httptest.NewRequest(http.MethodPost, "/api/send", strings.NewReader(`{"chat_id":"22222222-2222-2222-2222-222222222222","attachments":["` + up.Filename + `"]}`))
	req.RemoteAddr = "127.0.0.1:1234"
	req.Host = "127.0.0.1:8080"
	req.Header.Set("Content-Type", "application/json")
	h.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("send with attachment: %d %s", rec.Code, rec.Body.String())
	}
	msgs := st.MessagesFor("22222222-2222-2222-2222-222222222222")
	if len(msgs) != 1 || len(msgs[0].Attachments) != 1 || msgs[0].Attachments[0].Filename != "pic.png" {
		t.Fatalf("stored attachment missing: %+v", msgs)
	}
}

func TestEditAndDelete(t *testing.T) {
	cfg := &config.Config{Addr: "127.0.0.1:8080", CLICommand: []string{"flatpak", "run", "org.asamk.SignalCli"}, Account: "+12025550101", RPCAddr: "127.0.0.1:7584"}
	st, err := store.New("")
	if err != nil {
		t.Fatal(err)
	}
	now := time.Now().UnixMilli()
	st.Add([]signal.Message{{ChatID: "22222222-2222-2222-2222-222222222222", Author: "11111111-1111-1111-1111-111111111111", Text: "hi", Timestamp: now, Direction: "outgoing", Status: "sent"}})
	h := New(cfg, &fakeClient{}, st).Handler()
	post := func(path, body string) *httptest.ResponseRecorder {
		rec := httptest.NewRecorder()
		req := httptest.NewRequest(http.MethodPost, path, strings.NewReader(body))
		req.RemoteAddr = "127.0.0.1:1234"
		req.Host = "127.0.0.1:8080"
		req.Header.Set("Content-Type", "application/json")
		h.ServeHTTP(rec, req)
		return rec
	}
	if rec := post("/api/edit", `{"chat_id":"22222222-2222-2222-2222-222222222222","timestamp":` + fmt.Sprint(now) + `,"text":"edited"}`); rec.Code != http.StatusOK {
		t.Fatalf("edit: %d %s", rec.Code, rec.Body.String())
	}
	msgs := st.MessagesFor("22222222-2222-2222-2222-222222222222")
	if len(msgs) != 1 || msgs[0].Text != "edited" || len(msgs[0].EditTimestamps) != 1 {
		t.Fatalf("edit not applied: %+v", msgs)
	}
	if rec := post("/api/delete", `{"chat_id":"22222222-2222-2222-2222-222222222222","timestamp":` + fmt.Sprint(now) + `,"scope":"everyone"}`); rec.Code != http.StatusOK {
		t.Fatalf("delete everyone: %d %s", rec.Code, rec.Body.String())
	}
	if !st.MessagesFor("22222222-2222-2222-2222-222222222222")[0].Deleted {
		t.Fatal("delete for everyone must mark deleted")
	}
	// Delete-for-me removes locally.
	st.Add([]signal.Message{{ChatID: "22222222-2222-2222-2222-222222222222", Author: "11111111-1111-1111-1111-111111111111", Text: "bye", Timestamp: now + 1, Direction: "outgoing", Status: "sent"}})
	if rec := post("/api/delete", `{"chat_id":"22222222-2222-2222-2222-222222222222","timestamp":` + fmt.Sprint(now+1) + `,"scope":"me"}`); rec.Code != http.StatusOK {
		t.Fatalf("delete me: %d %s", rec.Code, rec.Body.String())
	}
	if len(st.MessagesFor("22222222-2222-2222-2222-222222222222")) != 1 {
		t.Fatal("delete for me must remove the message")
	}
}

func TestAvatarCached(t *testing.T) {
	h := setup(t)
	get := func(id string) *httptest.ResponseRecorder {
		rec := httptest.NewRecorder()
		req := httptest.NewRequest(http.MethodGet, "/api/avatar?chat_id=" + id, nil)
		req.RemoteAddr = "127.0.0.1:1234"
		req.Host = "127.0.0.1:8080"
		h.ServeHTTP(rec, req)
		return rec
	}
	rec := get("22222222-2222-2222-2222-222222222222")
	if rec.Code != http.StatusOK || rec.Header().Get("Content-Type") != "image/png" {
		t.Fatalf("avatar: %d %v", rec.Code, rec.Header())
	}
	if rec := get("33333333-3333-3333-3333-333333333333"); rec.Code != http.StatusNotFound {
		t.Fatalf("missing avatar should be 404, got %d", rec.Code)
	}
}

func TestChatDetails(t *testing.T) {
	h := setup(t)
	get := func(id string) map[string]any {
		rec := httptest.NewRecorder()
		req := httptest.NewRequest(http.MethodGet, "/api/chat-details?chat_id=" + id, nil)
		req.RemoteAddr = "127.0.0.1:1234"
		req.Host = "127.0.0.1:8080"
		h.ServeHTTP(rec, req)
		var out map[string]any
		if err := json.NewDecoder(rec.Body).Decode(&out); err != nil {
			t.Fatalf("details decode: %v", err)
		}
		return out
	}
	d := get("22222222-2222-2222-2222-222222222222")
	if d["name"] != "Alice" || d["number"] != "+12025550102" || d["type"] != "direct" {
		t.Fatalf("direct details: %+v", d)
	}
	d = get("group:g1")
	if d["name"] != "Fake Group" || d["type"] != "group" {
		t.Fatalf("group details: %+v", d)
	}
}

func TestLinkEndpoints(t *testing.T) {
	h := setup(t)
	rec := httptest.NewRecorder()
	req := httptest.NewRequest(http.MethodPost, "/api/link", strings.NewReader(`{"name":"web"}`))
	req.RemoteAddr = "127.0.0.1:1234"
	req.Host = "127.0.0.1:8080"
	req.Header.Set("Content-Type", "application/json")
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

func TestLinkStatusActivatesAccount(t *testing.T) {
	settingsPath := filepath.Join(t.TempDir(), ".signal", "settings.json")
	cfg := &config.Config{Addr: "127.0.0.1:8080", CLICommand: []string{"flatpak", "run", "org.asamk.SignalCli"}, Account: "", SettingsPath: settingsPath, RPCAddr: "127.0.0.1:7584"}
	st, err := store.New("")
	if err != nil {
		t.Fatal(err)
	}
	h := New(cfg, &fakeClient{}, st).Handler()
	rec := httptest.NewRecorder()
	req := httptest.NewRequest(http.MethodGet, "/api/link/status", nil)
	req.RemoteAddr = "127.0.0.1:1234"
	req.Host = "127.0.0.1:8080"
	h.ServeHTTP(rec, req)
	if cfg.Account != "+12025550101" {
		t.Fatalf("linked account should be adopted, got %q", cfg.Account)
	}
	data, err := os.ReadFile(settingsPath)
	if err != nil || !strings.Contains(string(data), `"+12025550101"`) {
		t.Fatalf("account should be saved to settings, got %v %s", err, data)
	}
}

func TestRejectsCrossSiteAPI(t *testing.T) {
	h := setup(t)
	post := func(headers map[string]string, body string) int {
		rec := httptest.NewRecorder()
		req := httptest.NewRequest(http.MethodPost, "/api/send", strings.NewReader(body))
		req.RemoteAddr = "127.0.0.1:1234"
		req.Host = "127.0.0.1:8080"
		for k, v := range headers {
			req.Header.Set(k, v)
		}
		h.ServeHTTP(rec, req)
		return rec.Code
	}
	valid := map[string]string{"Content-Type": "application/json"}
	// Foreign Origin must be rejected.
	foreign := map[string]string{"Content-Type": "application/json", "Origin": "https://evil.example"}
	if code := post(foreign, `{"chat_id":"22222222-2222-2222-2222-222222222222","text":"hi"}`); code != http.StatusForbidden {
		t.Fatalf("foreign Origin: expected 403, got %d", code)
	}
	// Cross-site fetch must be rejected.
	cross := map[string]string{"Content-Type": "application/json", "Sec-Fetch-Site": "cross-site"}
	if code := post(cross, `{"chat_id":"22222222-2222-2222-2222-222222222222","text":"hi"}`); code != http.StatusForbidden {
		t.Fatalf("cross-site Sec-Fetch-Site: expected 403, got %d", code)
	}
	// Same-origin / none fetches still work.
	same := map[string]string{"Content-Type": "application/json", "Origin": "http://127.0.0.1:8080", "Sec-Fetch-Site": "same-origin"}
	if code := post(same, `{"chat_id":"22222222-2222-2222-2222-222222222222","text":"hi"}`); code != http.StatusOK {
		t.Fatalf("same-origin: expected 200, got %d", code)
	}
	// JSON POSTs require application/json and a bounded body.
	if code := post(map[string]string{}, `{"chat_id":"22222222-2222-2222-2222-222222222222","text":"hi"}`); code != http.StatusBadRequest {
		t.Fatalf("missing Content-Type: expected 400, got %d", code)
	}
	if code := post(valid, strings.Repeat("x", 130<<10)); code != http.StatusBadRequest {
		t.Fatalf("oversized body: expected 400, got %d", code)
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
