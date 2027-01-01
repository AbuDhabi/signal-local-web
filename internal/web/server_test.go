package web

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"mime/multipart"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/AbuDhabi/signal-local-web/internal/config"
	"github.com/AbuDhabi/signal-local-web/internal/signal"
	"github.com/AbuDhabi/signal-local-web/internal/store"
)

const (
	own   = "11111111-1111-1111-1111-111111111111"
	alice = "22222222-2222-2222-2222-222222222222"
	bob   = "33333333-3333-3333-3333-333333333333"
)

// fakeClient records calls. The on... functions replace the answer.
type fakeClient struct {
	mu         sync.Mutex
	calls      []string
	sent       []signal.SendRequest
	ownUUID    string
	account    string
	registered string
	link       signal.LinkStatus
	down       bool
	contacts   []signal.Contact
	groups     []signal.Group
	listError  error
	onSend     func(ctx context.Context, chatID string, req signal.SendRequest) (int64, error)
	onAvatar   func(chatID string) ([]byte, error)
}

func (f *fakeClient) record(format string, args ...any) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.calls = append(f.calls, fmt.Sprintf(format, args...))
}

// count returns how many recorded calls start with prefix.
func (f *fakeClient) count(prefix string) int {
	f.mu.Lock()
	defer f.mu.Unlock()
	n := 0
	for _, c := range f.calls {
		if strings.HasPrefix(c, prefix) {
			n++
		}
	}
	return n
}

// set changes the fake's answers while the server is running.
func (f *fakeClient) set(change func()) {
	f.mu.Lock()
	defer f.mu.Unlock()
	change()
}

func (f *fakeClient) Available() bool {
	f.mu.Lock()
	defer f.mu.Unlock()
	return !f.down
}
func (f *fakeClient) SetAccount(account string) { f.set(func() { f.account = account }) }
func (f *fakeClient) SetOwnUUID(uuid string)    { f.set(func() { f.ownUUID = uuid }) }
func (f *fakeClient) OwnUUID() string {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.ownUUID
}
func (f *fakeClient) SendMessage(ctx context.Context, chatID string, req signal.SendRequest) (int64, error) {
	f.record("send %s %s", chatID, req.Text)
	f.mu.Lock()
	f.sent = append(f.sent, req)
	onSend := f.onSend
	f.mu.Unlock()
	if onSend != nil {
		return onSend(ctx, chatID, req)
	}
	if req.EditTimestamp != 0 {
		return time.Now().UnixMilli(), nil
	}
	return req.Timestamp, nil
}
func (f *fakeClient) GetUserStatus(_ context.Context, number string) (signal.UserStatus, error) {
	f.record("status %s", number)
	if number == "+12025550102" {
		return signal.UserStatus{UUID: alice, IsRegistered: true}, nil
	}
	return signal.UserStatus{}, nil
}
func (f *fakeClient) Contacts(_ context.Context, _ bool) ([]signal.Contact, error) {
	f.record("contacts")
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.contacts, f.listError
}
func (f *fakeClient) Groups(_ context.Context) ([]signal.Group, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.groups, f.listError
}
func (f *fakeClient) SendSyncRequest(_ context.Context) error { return nil }
func (f *fakeClient) UpdateGroup(_ context.Context, groupID, name string, members []string) (string, error) {
	f.record("group %q %q %v", groupID, name, members)
	if groupID == "" {
		f.set(func() {
			f.groups = append(append([]signal.Group(nil), f.groups...), signal.Group{ID: "new", Name: name, IsMember: true})
		})
		return "new", nil
	}
	return groupID, nil
}
func (f *fakeClient) QuitGroup(_ context.Context, groupID string) error {
	f.record("quit %s", groupID)
	return nil
}
func (f *fakeClient) Block(_ context.Context, chatID string, blocked bool) error {
	f.record("block %s %v", chatID, blocked)
	f.set(func() {
		f.contacts = append([]signal.Contact(nil), f.contacts...)
		for i := range f.contacts {
			if f.contacts[i].UUID == chatID {
				f.contacts[i].IsBlocked = blocked
			}
		}
	})
	return nil
}
func (f *fakeClient) GetAvatar(_ context.Context, chatID string) ([]byte, error) {
	f.record("avatar %s", chatID)
	return f.onAvatar(chatID)
}
func (f *fakeClient) RemoteDelete(_ context.Context, chatID string, ts int64) error {
	f.record("delete %s %d", chatID, ts)
	return nil
}
func (f *fakeClient) SendReaction(_ context.Context, chatID, emoji, author string, ts int64, remove bool) error {
	f.record("react %s %s %s:%d %v", chatID, emoji, author, ts, remove)
	return nil
}
func (f *fakeClient) GetAttachment(_ context.Context, id, _ string) ([]byte, error) {
	if id == "" {
		return nil, errors.New("missing id")
	}
	return []byte("fake-attachment-bytes"), nil
}
func (f *fakeClient) SendTyping(_ context.Context, chatID string, stop bool) error { return nil }
func (f *fakeClient) SendReceipt(_ context.Context, recipient string, timestamps []int64, typ string) error {
	f.record("receipt %s %v %s", recipient, timestamps, typ)
	return nil
}
func (f *fakeClient) Register(_ context.Context, number, _ string) error {
	f.set(func() { f.registered = number })
	return nil
}
func (f *fakeClient) Verify(_ context.Context, _ string) error { return nil }
func (f *fakeClient) RegisteredNumber() string {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.registered
}
func (f *fakeClient) Devices(_ context.Context) ([]signal.Device, error) { return nil, nil }
func (f *fakeClient) SubscribeEvents(ctx context.Context, _ string, _ func(string, signal.Envelope)) error {
	<-ctx.Done()
	return ctx.Err()
}
func (f *fakeClient) DaemonState() (string, string)       { return "up", "" }
func (f *fakeClient) StartDaemon(_ context.Context) error { return nil }
func (f *fakeClient) StopDaemon()                         {}
func (f *fakeClient) CancelLink()                         { f.record("cancel link") }
func (f *fakeClient) StartLink(_ string) (string, string, error) {
	f.set(func() { f.link = signal.LinkStatus{State: "linking"} })
	return "sgnl://linkdevice?uuid=test", `<svg xmlns="http://www.w3.org/2000/svg" viewBox="0 0 10 10"></svg>`, nil
}
func (f *fakeClient) LinkStatus() signal.LinkStatus {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.link
}

// testServer is a server with a fake client, contacts loaded.
type testServer struct {
	*Server
	t      *testing.T
	client *fakeClient
	h      http.Handler
}

func newTestServer(t *testing.T) *testServer {
	t.Helper()
	dir := t.TempDir()
	cfg := &config.Config{
		Addr: "127.0.0.1:8080", CLICommand: []string{"signal-cli"}, Account: "+12025550101", RPCAddr: "127.0.0.1:7584",
		DataDir: dir, SettingsPath: filepath.Join(dir, ".signal", "settings.json"),
	}
	st, err := store.New(filepath.Join(dir, "messages.json"))
	if err != nil {
		t.Fatal(err)
	}
	fc := &fakeClient{
		contacts: []signal.Contact{
			{Number: "+12025550101", UUID: own},
			{Number: "+12025550102", UUID: alice, Name: "Alice Fake", NickName: "Alice"},
			{Number: "+12025550103", UUID: bob, Name: "Bob", ExpirationTime: 3600},
		},
		groups: []signal.Group{{ID: "g1", Name: "Fake Group", IsMember: true, Members: []signal.GroupMember{{UUID: alice}, {UUID: own, IsAdmin: true}}}},
	}
	s := New(cfg, fc, st)
	s.reloadDirectory()
	return &testServer{Server: s, t: t, client: fc, h: s.Handler()}
}

func (ts *testServer) do(ctx context.Context, method, path, contentType string, body []byte) *httptest.ResponseRecorder {
	rec := httptest.NewRecorder()
	req := httptest.NewRequest(method, path, bytes.NewReader(body)).WithContext(ctx)
	req.RemoteAddr = "127.0.0.1:1234"
	req.Host = "127.0.0.1:8080"
	if contentType != "" {
		req.Header.Set("Content-Type", contentType)
	}
	ts.h.ServeHTTP(rec, req)
	return rec
}

// get fetches path, which must work, into dst.
func (ts *testServer) get(path string, dst any) {
	ts.t.Helper()
	rec := ts.do(context.Background(), http.MethodGet, path, "", nil)
	if rec.Code != http.StatusOK {
		ts.t.Fatalf("GET %s: %d %s", path, rec.Code, rec.Body)
	}
	if err := json.Unmarshal(rec.Body.Bytes(), dst); err != nil {
		ts.t.Fatalf("GET %s: %v", path, err)
	}
}

// post sends JSON and checks the status.
func (ts *testServer) post(path string, body map[string]any, want int) map[string]any {
	ts.t.Helper()
	data, _ := json.Marshal(body)
	rec := ts.do(context.Background(), http.MethodPost, path, "application/json", data)
	if rec.Code != want {
		ts.t.Fatalf("POST %s %s: %d, want %d: %s", path, data, rec.Code, want, rec.Body)
	}
	var out map[string]any
	_ = json.Unmarshal(rec.Body.Bytes(), &out)
	return out
}

func (ts *testServer) upload(name, content string) string {
	ts.t.Helper()
	var buf bytes.Buffer
	mw := multipart.NewWriter(&buf)
	fw, err := mw.CreateFormFile("file", name)
	if err != nil {
		ts.t.Fatal(err)
	}
	fmt.Fprint(fw, content)
	mw.Close()
	rec := ts.do(context.Background(), http.MethodPost, "/api/upload", mw.FormDataContentType(), buf.Bytes())
	var up struct{ Filename string }
	if err := json.Unmarshal(rec.Body.Bytes(), &up); err != nil || rec.Code != http.StatusOK {
		ts.t.Fatalf("upload: %d %s", rec.Code, rec.Body)
	}
	return up.Filename
}

// only returns the single message of a chat.
func (ts *testServer) only(chatID string) signal.Message {
	ts.t.Helper()
	msgs := ts.store.MessagesFor(chatID)
	if len(msgs) != 1 {
		ts.t.Fatalf("expected one message, got %+v", msgs)
	}
	return msgs[0]
}

func incoming(chatID, author string, ts int64, text string) signal.Message {
	return signal.Message{ChatID: chatID, Author: author, Text: text, Timestamp: ts, Direction: "incoming", Status: "received"}
}

// waitFor fails the test when a condition does not come true.
func waitFor(t *testing.T, what string, ok func() bool) {
	t.Helper()
	for deadline := time.Now().Add(5 * time.Second); !ok(); time.Sleep(5 * time.Millisecond) {
		if time.Now().After(deadline) {
			t.Fatalf("timed out waiting: %s", what)
		}
	}
}

// --- sending ---

func TestSend(t *testing.T) {
	ts := newTestServer(t)
	ts.client.onSend = func(_ context.Context, _ string, req signal.SendRequest) (int64, error) {
		if m := ts.only(alice); m.Status != "sending" || m.Timestamp != req.Timestamp {
			t.Errorf("must be stored as sending first: %+v", m)
		}
		return req.Timestamp, nil
	}
	ts.post("/api/send", map[string]any{"chat_id": alice, "text": "hi"}, http.StatusOK)
	if m := ts.only(alice); m.Text != "hi" || m.Status != "sent" || m.Author != own || m.ExpireStart != 0 {
		t.Fatalf("sent message: %+v", m)
	}
	// Bob's chat has a timer, which signal-cli applies by itself.
	ts.client.onSend = nil
	ts.post("/api/send", map[string]any{"chat_id": bob, "text": "hi"}, http.StatusOK)
	if m := ts.only(bob); m.ExpiresInSeconds != 3600 || m.ExpireStart != m.Timestamp {
		t.Fatalf("our own message must expire too: %+v", m)
	}
}

func TestSendSurvivesClosingTheTab(t *testing.T) {
	ts := newTestServer(t)
	request, closeTab := context.WithCancel(context.Background())
	ts.client.onSend = func(ctx context.Context, _ string, req signal.SendRequest) (int64, error) {
		closeTab()
		time.Sleep(20 * time.Millisecond)
		return req.Timestamp, ctx.Err()
	}
	ts.do(request, http.MethodPost, "/api/send", "application/json", []byte(`{"chat_id":"`+alice+`","text":"hi"}`))
	if m := ts.only(alice); m.Status != "sent" {
		t.Fatalf("closing the tab must not fail the send: %+v", m)
	}
}

func TestReceiptDuringSend(t *testing.T) {
	ts := newTestServer(t)
	ts.client.onSend = func(_ context.Context, _ string, req signal.SendRequest) (int64, error) {
		ts.handleEnvelope("1", signal.Envelope{SourceUUID: alice, Receipt: &signal.Receipt{IsDelivery: true, Timestamps: []int64{req.Timestamp}}})
		return req.Timestamp, nil
	}
	ts.post("/api/send", map[string]any{"chat_id": alice, "text": "hi"}, http.StatusOK)
	if m := ts.only(alice); m.Status != "delivered" {
		t.Fatalf("the receipt was lost: %+v", m)
	}
}

func TestRetrySendsEverythingAgain(t *testing.T) {
	ts := newTestServer(t)
	ts.store.Add([]signal.Message{incoming(alice, alice, 5, "question")})
	file := ts.upload("Invoice, May; final.pdf", "content")
	ts.client.onSend = func(context.Context, string, signal.SendRequest) (int64, error) { return 0, errors.New("no network") }
	answer := ts.post("/api/send", map[string]any{"chat_id": alice, "text": "answer", "attachments": []string{file}, "quote_id": alice + ":5"}, http.StatusBadGateway)
	if answer["stored"] != true || answer["error"] != "no network" {
		t.Fatalf("failure: %v", answer)
	}
	failed := ts.store.MessagesFor(alice)[1]
	if failed.Status != "failed" {
		t.Fatalf("failed message must be kept: %+v", failed)
	}
	// A second retry while one is running is refused.
	ts.client.set(func() {
		ts.client.onSend = func(_ context.Context, _ string, req signal.SendRequest) (int64, error) {
			ts.post("/api/retry", map[string]any{"message_id": failed.ID}, http.StatusConflict)
			return req.Timestamp, nil
		}
	})
	ts.post("/api/retry", map[string]any{"message_id": failed.ID}, http.StatusOK)
	first, second := ts.client.sent[0], ts.client.sent[1]
	a, _ := json.Marshal(first)
	b, _ := json.Marshal(second)
	if len(ts.client.sent) != 2 || !bytes.Equal(a, b) {
		t.Fatalf("the retry must be identical:\n%s\n%s", a, b)
	}
	if second.Quote == nil || second.Quote.ID != 5 || second.Quote.AuthorUUID != alice || second.Quote.Text != "question" {
		t.Fatalf("quote: %+v", second.Quote)
	}
	if want := "data:application/pdf;filename=Invoice%2C+May%3B+final.pdf;base64,Y29udGVudA=="; second.Attachments[0] != want {
		t.Fatalf("attachment: %s", second.Attachments[0])
	}
	if msgs := ts.store.MessagesFor(alice); len(msgs) != 2 || msgs[1].Status != "sent" || msgs[1].ID != failed.ID {
		t.Fatalf("after the retry: %+v", msgs)
	}
	ts.post("/api/retry", map[string]any{"message_id": failed.ID}, http.StatusConflict)
}

func TestNextSendTimestamp(t *testing.T) {
	ts := newTestServer(t)
	last := int64(0)
	for i := 0; i < 1000; i++ {
		got := ts.nextSendTimestamp()
		if got <= last || got >= time.Now().UnixMilli() {
			t.Fatalf("timestamp %d after %d at %d", got, last, time.Now().UnixMilli())
		}
		last = got
	}
}

func TestEditDeleteReact(t *testing.T) {
	ts := newTestServer(t)
	file := ts.upload("pic.png", "png")
	ts.post("/api/send", map[string]any{"chat_id": alice, "text": "hi", "attachments": []string{file}}, http.StatusOK)
	id := ts.only(alice).ID
	for i, text := range []string{"one", "two"} {
		before := store.LatestVersion(ts.only(alice))
		time.Sleep(2 * time.Millisecond)
		ts.post("/api/edit", map[string]any{"message_id": id, "text": text}, http.StatusOK)
		req := ts.client.sent[i+1]
		if m := ts.only(alice); m.Text != text || len(m.EditTimestamps) != i+1 || req.EditTimestamp != before || req.Timestamp != 0 || len(req.Attachments) != 1 {
			t.Fatalf("edit %d: %+v, sent %+v", i, m, req.EditTimestamp)
		}
	}
	ts.post("/api/react", map[string]any{"message_id": id, "emoji": "👍"}, http.StatusOK)
	ts.post("/api/react", map[string]any{"message_id": id, "emoji": "❤️"}, http.StatusOK)
	if m := ts.only(alice); len(m.Reactions) != 1 || m.Reactions[0].Emoji != "❤️" || m.Reactions[0].Author != own {
		t.Fatalf("one reaction per person: %+v", m.Reactions)
	}
	ts.post("/api/react", map[string]any{"message_id": id, "emoji": ""}, http.StatusOK)
	if m := ts.only(alice); len(m.Reactions) != 0 || ts.client.count("react "+alice+" ❤️ "+id+" true") != 1 {
		t.Fatalf("removing must name the emoji: %+v %v", m.Reactions, ts.client.calls)
	}

	ts.post("/api/delete", map[string]any{"message_id": id, "scope": "everyone"}, http.StatusOK)
	if m := ts.only(alice); !m.Deleted || m.Text != "" || len(m.Attachments) != 0 {
		t.Fatalf("deleted for everyone: %+v", m)
	}
	if _, err := os.Stat(filepath.Join(ts.attachmentsDir(), file)); !os.IsNotExist(err) {
		t.Fatal("the file must be gone")
	}
	// Someone else's message can only be deleted here.
	ts.store.Add([]signal.Message{incoming(bob, bob, 7, "theirs")})
	ts.post("/api/delete", map[string]any{"message_id": bob + ":7", "scope": "everyone"}, http.StatusNotFound)
	ts.post("/api/delete", map[string]any{"message_id": bob + ":7", "scope": "me"}, http.StatusOK)
	if len(ts.store.MessagesFor(bob)) != 0 || ts.client.count("delete") != 1 {
		t.Fatalf("delete for me: %v", ts.client.calls)
	}
	// Too old, or never sent.
	ts.store.Add([]signal.Message{
		{ChatID: bob, Author: own, Text: "old", Timestamp: 8, Direction: "outgoing", Status: "sent"},
		{ChatID: bob, Author: own, Text: "failed", Timestamp: time.Now().UnixMilli(), Direction: "outgoing", Status: "failed"},
	})
	for _, m := range ts.store.MessagesFor(bob) {
		ts.post("/api/edit", map[string]any{"message_id": m.ID, "text": "x"}, http.StatusBadRequest)
		ts.post("/api/delete", map[string]any{"message_id": m.ID, "scope": "everyone"}, http.StatusBadRequest)
	}
}

// --- reading ---

func TestReadSendsReceiptPerAuthor(t *testing.T) {
	ts := newTestServer(t)
	ts.store.Add([]signal.Message{incoming("group:g1", alice, 10, "a"), incoming("group:g1", bob, 20, "b"), incoming("group:g1", alice, 30, "c")})
	for i := 0; i < 2; i++ { // the second time there is nothing to do
		ts.post("/api/read", map[string]any{"chat_id": "group:g1"}, http.StatusOK)
		waitFor(t, "the receipts", func() bool { return ts.client.count("receipt") >= 2 })
		if ts.client.count("receipt "+alice+" [10 30] read") != 1 || ts.client.count("receipt "+bob+" [20] read") != 1 || ts.client.count("receipt") != 2 {
			t.Fatalf("one receipt per author expected: %v", ts.client.calls)
		}
	}
	var convs []signal.Conversation
	if ts.get("/api/conversations", &convs); convs[0].Unread != 0 {
		t.Fatalf("unread should be cleared: %+v", convs)
	}
}

func TestMessagesWindow(t *testing.T) {
	ts := newTestServer(t)
	for i := int64(1); i <= 150; i++ {
		ts.store.Add([]signal.Message{incoming(alice, alice, i, "m")})
	}
	for query, want := range map[string][2]int64{
		"": {51, 150}, "&limit=10": {141, 150}, "&before=51&limit=20": {31, 50}, "&from=20": {20, 150},
	} {
		var msgs []signal.Message
		ts.get("/api/messages?chat_id="+alice+query, &msgs)
		if msgs[0].Timestamp != want[0] || msgs[len(msgs)-1].Timestamp != want[1] {
			t.Errorf("%q: got %d to %d, want %v", query, msgs[0].Timestamp, msgs[len(msgs)-1].Timestamp, want)
		}
	}
}

func TestConversationsAndPreviews(t *testing.T) {
	ts := newTestServer(t)
	hidden := incoming("group:g1", alice, 2, "hé \uFFFC the killer is \U0001F600Bob!")
	hidden.Mentions = []signal.Mention{{UUID: bob, Start: 3, Length: 1}}
	hidden.TextStyles = []signal.TextStyle{{Style: "SPOILER", Start: 19, Length: 5}}
	photo := incoming(bob, bob, 4, "")
	photo.Attachments = []signal.Attachment{{ContentType: "image/png"}}
	ts.store.Add([]signal.Message{
		incoming(alice, alice, 1, "hi"), hidden,
		{ChatID: own, Author: own, Text: "note", Timestamp: 3, Direction: "outgoing", Status: "sent"},
		photo, incoming("stranger", "stranger", 5, "who"),
	})
	var convs []signal.Conversation
	ts.get("/api/conversations", &convs)
	got := ""
	for _, c := range convs {
		got += fmt.Sprintf("%s|%s|%s\n", c.Type, c.Name, c.LastText)
	}
	if want := "direct|Unknown|who\ndirect|Bob|Photo\nself|Note to Self|note\ngroup|Fake Group|Alice: hé @Bob the killer is ▒▒▒!\ndirect|Alice|hi\n"; got != want {
		t.Fatalf("got\n%swant\n%s", got, want)
	}
	var found []struct {
		ChatName string `json:"chat_name"`
		Text     string
	}
	if ts.get("/api/search?q=KILLER", &found); len(found) != 1 || found[0].ChatName != "Fake Group" || strings.Contains(found[0].Text, "is \U0001F600") {
		t.Fatalf("search: %+v", found)
	}
	// The chat list cuts long texts; a search result must still have the match.
	ts.store.Add([]signal.Message{incoming(alice, alice, 9, strings.Repeat("é", 300)+" needle")})
	ts.get("/api/conversations", &convs)
	if n := len([]rune(convs[0].LastText)); convs[0].ChatID != alice || n != 200 {
		t.Fatalf("long preview: %s, %d characters", convs[0].ChatID, n)
	}
	if ts.get("/api/search?q=needle", &found); len(found) != 1 || !strings.HasSuffix(found[0].Text, "needle") {
		t.Fatalf("search in a long text: %+v", found)
	}
}

// Looking up a number makes signal-cli know that person, so a chat with
// them has a name at once.
func TestUserStatusLearnsNewPeople(t *testing.T) {
	ts := newTestServer(t)
	all := ts.client.contacts
	ts.client.set(func() { ts.client.contacts = all[:1] })
	ts.reloadDirectory()
	ts.client.set(func() { ts.client.contacts = all })
	var st signal.UserStatus
	ts.get("/api/user-status?number=%2B12025550102", &st)
	var details chatDetails
	if ts.get("/api/chat-details?chat_id="+alice, &details); st.UUID != alice || details.Name != "Alice" {
		t.Fatalf("%+v %+v", st, details)
	}
}

func TestStaticFiles(t *testing.T) {
	ts := newTestServer(t)
	for path, want := range map[string]string{"/": "text/html", "/static/icon.svg": "image/svg+xml", "/static/styles.css": "text/css", "/static/js/app.js": "javascript"} {
		rec := ts.do(context.Background(), http.MethodGet, path, "", nil)
		if got := rec.Header().Get("Content-Type"); rec.Code != http.StatusOK || !strings.Contains(got, want) {
			t.Errorf("%s: %d %s", path, rec.Code, got)
		}
	}
}

func TestContactsDetailsAndFlags(t *testing.T) {
	ts := newTestServer(t)
	var people []person
	if ts.get("/api/contacts", &people); len(people) != 3 || people[0].Name != "+12025550101" && !people[0].Self {
		t.Fatalf("contacts: %+v", people)
	}
	if ts.get("/api/groups", &people); len(people) != 1 || people[0].ID != "group:g1" {
		t.Fatalf("groups: %+v", people)
	}
	var st signal.UserStatus
	if ts.get("/api/user-status?number=%2B12025550102", &st); !st.IsRegistered || st.UUID != alice {
		t.Fatalf("user status: %+v", st)
	}
	var d chatDetails
	ts.get("/api/chat-details?chat_id=group:g1", &d)
	if d.Type != "group" || d.Name != "Fake Group" || !d.IsMember || len(d.Members) != 2 || d.Members[0].Name != "Alice" || !d.Members[1].Admin {
		t.Fatalf("group: %+v", d)
	}
	ts.post("/api/chat-state?chat_id="+alice, map[string]any{"draft": "unsent"}, http.StatusOK)
	ts.post("/api/chat-state?chat_id="+alice, map[string]any{"muted": true}, http.StatusOK)
	if out := ts.post("/api/block", map[string]any{"chat_id": alice, "blocked": true}, http.StatusOK); out["blocked"] != true {
		t.Fatalf("block: %v", out)
	}
	ts.get("/api/chat-details?chat_id="+alice, &d)
	if d.Name != "Alice" || d.Number != "+12025550102" || d.Draft != "unsent" || !d.Muted || !d.Blocked || d.Pinned {
		t.Fatalf("details: %+v", d)
	}
}

func TestGroupActions(t *testing.T) {
	ts := newTestServer(t)
	out := ts.post("/api/group", map[string]any{"action": "create", "name": "New", "members": []string{alice}}, http.StatusOK)
	if out["chat_id"] != "group:new" || out["name"] != "New" {
		t.Fatalf("create: %v", out)
	}
	ts.post("/api/group", map[string]any{"action": "add", "chat_id": "group:g1", "members": []string{bob}}, http.StatusOK)
	ts.post("/api/group", map[string]any{"action": "rename", "chat_id": "group:g1", "name": " Other "}, http.StatusOK)
	ts.post("/api/group", map[string]any{"action": "leave", "chat_id": "group:g1"}, http.StatusOK)
	for _, want := range []string{`group "g1" "" [` + bob + `]`, `group "g1" "Other" []`, "quit g1"} {
		if ts.client.count(want) != 1 {
			t.Errorf("missing call %s in %v", want, ts.client.calls)
		}
	}
	ts.post("/api/group", map[string]any{"action": "create", "name": " ", "members": []string{alice}}, http.StatusBadRequest)
	ts.post("/api/group", map[string]any{"action": "leave", "chat_id": alice}, http.StatusBadRequest)
}

// --- directory ---

func TestDirectoryKeepsNamesWhenLoadingFails(t *testing.T) {
	ts := newTestServer(t)
	ts.client.set(func() { ts.client.listError = errors.New("down") })
	ts.reloadDirectory()
	if _, name := ts.chatName("group:g1"); name != "Fake Group" || ts.personName(alice) != "Alice" {
		t.Fatal("names must survive a failed load")
	}
}

func TestDirectoryAnnouncesOnlyChanges(t *testing.T) {
	ts := newTestServer(t)
	events := ts.subscribe()
	ts.reloadDirectory()
	if len(events) != 0 {
		t.Fatalf("nothing changed: %+v", <-events)
	}
	ts.client.set(func() {
		ts.client.groups = []signal.Group{{ID: "g1", Name: "Renamed", IsMember: true, ExpirationTime: 60}}
	})
	ts.reloadDirectory()
	if first, second := <-events, <-events; first.Kind != "chat" || second.Kind != "names" {
		t.Fatalf("events: %+v %+v", first, second)
	}
	if m := ts.only("group:g1"); m.Kind != signal.KindInfo || m.Text != "Disappearing messages set to 1 minute" {
		t.Fatalf("timer line: %+v", m)
	}
}

func TestUnknownSenderDoesNotReloadEveryTime(t *testing.T) {
	ts := newTestServer(t)
	loads := ts.client.count("contacts")
	for i := int64(1); i <= 20; i++ {
		ts.handleEnvelope("", signal.Envelope{SourceUUID: "stranger", Timestamp: i, DataMessage: &signal.DataMessage{Timestamp: i, Message: "x"}})
	}
	waitFor(t, "one reload", func() bool { return ts.client.count("contacts") == loads+1 })
	time.Sleep(20 * time.Millisecond)
	if n := ts.client.count("contacts"); n != loads+1 {
		t.Fatalf("%d reloads", n-loads)
	}
}

func TestReloadsAreMerged(t *testing.T) {
	ts := newTestServer(t)
	loads := ts.client.count("contacts")
	ts.directory.loading.Lock() // as if a load were running
	var wg sync.WaitGroup
	for i := 0; i < 20; i++ {
		wg.Add(1)
		go func() { defer wg.Done(); ts.reloadDirectory() }()
	}
	time.Sleep(20 * time.Millisecond)
	ts.directory.loading.Unlock()
	wg.Wait()
	if n := ts.client.count("contacts") - loads; n != 1 {
		t.Fatalf("20 calls should share one load, got %d", n)
	}
}

func TestWatcherLoadsWhenTheDaemonComesUp(t *testing.T) {
	ts := newTestServer(t)
	ts.client.set(func() { ts.client.down = true })
	check := ts.daemonWatcher()
	check()
	loads := ts.client.count("contacts")
	events := ts.subscribe()
	ts.client.set(func() { ts.client.down = false })
	check()
	check()
	if n := ts.client.count("contacts") - loads; n != 1 || len(events) != 1 || (<-events).Kind != "status" {
		t.Fatalf("%d loads, %d more events", n, len(events))
	}
}

// --- events ---

func (ts *testServer) subscribe() chan broadcastEvent {
	ch := make(chan broadcastEvent, 64)
	ts.subsMu.Lock()
	ts.subs[ch] = struct{}{}
	ts.subsMu.Unlock()
	return ch
}

func TestNotifyOnlyForNewMessagesFromOthers(t *testing.T) {
	ts := newTestServer(t)
	events := ts.subscribe()
	now := time.Now().UnixMilli()
	dm := func(at int64) *signal.DataMessage { return &signal.DataMessage{Timestamp: at, Message: "x"} }
	apply := func(env signal.Envelope) bool {
		ts.handleEnvelope("", env)
		notify := false
		for len(events) > 0 {
			e := <-events
			notify = notify || e.New
		}
		return notify
	}
	if !apply(signal.Envelope{SourceUUID: alice, Timestamp: now, DataMessage: dm(now)}) {
		t.Error("a new message must notify")
	}
	sync := func(sm signal.SyncMessage) signal.Envelope {
		return signal.Envelope{SourceUUID: own, Timestamp: now + 1, SyncMessage: &sm}
	}
	for what, env := range map[string]signal.Envelope{
		"a replayed message":   {SourceUUID: alice, Timestamp: now - 180000, DataMessage: dm(now - 180000)},
		"sending on the phone": sync(signal.SyncMessage{SentMessage: &signal.SentMessage{DestinationUUID: alice, DataMessage: *dm(now + 1)}}),
		"reading on the phone": sync(signal.SyncMessage{ReadMessages: []signal.SyncRead{{SenderUUID: alice, Timestamp: now}}}),
		"a reaction": {SourceUUID: alice, Timestamp: now, DataMessage: &signal.DataMessage{Timestamp: now,
			Reaction: &signal.Reaction{Emoji: "x", TargetAuthorUUID: alice, TargetSentTimestamp: now}}},
	} {
		if apply(env) {
			t.Errorf("%s must not notify", what)
		}
	}
	ts.store.ModifyChat(alice, func(c *store.ChatState) { c.Muted = true })
	if apply(signal.Envelope{SourceUUID: alice, Timestamp: now + 2, DataMessage: dm(now + 2)}) {
		t.Error("a muted chat must not notify")
	}
}

func TestTypingEvents(t *testing.T) {
	ts := newTestServer(t)
	events := ts.subscribe()
	now := time.Now().UnixMilli()
	ts.handleEnvelope("", signal.Envelope{SourceUUID: alice, Typing: &signal.Typing{Action: "STARTED", Timestamp: now - 60000}})
	ts.handleEnvelope("", signal.Envelope{SourceUUID: alice, Typing: &signal.Typing{Action: "STARTED", Timestamp: now, GroupID: "g1"}})
	if len(events) != 1 {
		t.Fatalf("old typing events must be ignored: %d events", len(events))
	}
	if e := <-events; e.ChatID != "group:g1" || e.Author != alice || !e.Typing {
		t.Fatalf("typing: %+v", e)
	}
}

func TestEventStreamDropsSlowPages(t *testing.T) {
	ts := newTestServer(t)
	srv := httptest.NewServer(ts.h)
	defer srv.Close()
	resp, err := http.Get(srv.URL + "/api/events")
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	lines := bufio.NewScanner(resp.Body)
	waitFor(t, "the page to subscribe", func() bool {
		ts.subsMu.Lock()
		defer ts.subsMu.Unlock()
		return len(ts.subs) == 1
	})
	ts.broadcast(broadcastEvent{Kind: "chat", ChatID: "c"})
	for lines.Scan() && !strings.HasPrefix(lines.Text(), "data:") {
	}
	if lines.Text() != `data: {"kind":"chat","chat_id":"c"}` {
		t.Fatalf("event: %q", lines.Text())
	}
	slow := make(chan broadcastEvent)
	ts.subsMu.Lock()
	ts.subs[slow] = struct{}{}
	ts.subsMu.Unlock()
	ts.broadcast(broadcastEvent{Kind: "names"})
	if _, open := <-slow; open {
		t.Fatal("a page that does not keep up must be disconnected")
	}
}

// --- own account ---

func TestOwnUUIDLearnedLate(t *testing.T) {
	ts := newTestServer(t)
	ts.client.SetOwnUUID("")
	ts.store, _ = store.New("") // one that has not seen the UUID either
	ts.post("/api/send", map[string]any{"chat_id": alice, "text": "early"}, http.StatusOK)
	if m := ts.only(alice); m.Author != "+12025550101" {
		t.Fatalf("author before: %+v", m)
	}
	ts.handleEnvelope("", signal.Envelope{SourceUUID: own, Timestamp: 1, SyncMessage: &signal.SyncMessage{}})
	if m := ts.only(alice); m.Author != own || ts.client.OwnUUID() != own {
		t.Fatalf("author after: %+v", m)
	}
}

func TestLinkActivatesAccount(t *testing.T) {
	ts := newTestServer(t)
	link := func(st signal.LinkStatus) signal.LinkStatus {
		if out := ts.post("/api/link", map[string]any{"name": "web"}, http.StatusOK); !strings.HasPrefix(fmt.Sprint(out["uri"]), "sgnl://linkdevice") || out["qr"] == "" {
			t.Fatalf("link: %v", out)
		}
		ts.client.set(func() { ts.client.link = st })
		var got signal.LinkStatus
		waitFor(t, "the link to finish", func() bool {
			ts.get("/api/link/status", &got)
			return got.State != "linking"
		})
		return got
	}
	// Nobody asks for the status in the meantime: it must work anyway.
	if st := link(signal.LinkStatus{State: "linked", Account: "+12025550109"}); st.State != "linked" || ts.account() != "+12025550109" || ts.client.account != "+12025550109" {
		t.Fatalf("linked: %+v, account %s", st, ts.account())
	}
	if data, err := os.ReadFile(ts.cfg.SettingsPath); err != nil || !strings.Contains(string(data), `"+12025550109"`) {
		t.Fatalf("the account should be saved: %v %s", err, data)
	}
	if st := link(signal.LinkStatus{State: "linked", Account: "no-number"}); st.State != "failed" || !strings.Contains(st.Detail, "could not save") {
		t.Fatalf("an account that cannot be saved must be reported: %+v", st)
	}
	// Closing the page's link screen ends the attempt, or the daemon stays paused.
	if ts.post("/api/link/cancel", map[string]any{}, http.StatusOK); ts.client.count("cancel link") != 1 {
		t.Fatal("cancelling should reach signal-cli")
	}
}

// --- files ---

func TestAttachments(t *testing.T) {
	ts := newTestServer(t)
	m := incoming(alice, alice, 1, "")
	m.Attachments = []signal.Attachment{
		{ID: "a", ContentType: "image/png", Filename: "pic.png"},
		{ID: "b", ContentType: "text/html", Filename: "böse.html"},
		{ID: "c", ContentType: "audio/ogg; codecs=opus"},
		{ContentType: "text/plain", LocalPath: "../messages.json"},
	}
	ts.store.Add([]signal.Message{m})
	get := func(id string, index int, header ...string) *httptest.ResponseRecorder {
		req := httptest.NewRequest(http.MethodGet, fmt.Sprintf("/api/attachment?message_id=%s&index=%d", id, index), nil)
		req.RemoteAddr, req.Host = "127.0.0.1:1", "localhost"
		if len(header) == 2 {
			req.Header.Set(header[0], header[1])
		}
		rec := httptest.NewRecorder()
		ts.h.ServeHTTP(rec, req)
		return rec
	}
	id := alice + ":1"
	for index, want := range []string{"image/png|inline; filename=pic.png", "application/octet-stream|attachment; filename*=utf-8''b%C3%B6se.html", "audio/ogg|inline; filename=attachment"} {
		rec := get(id, index)
		if got := rec.Header().Get("Content-Type") + "|" + rec.Header().Get("Content-Disposition"); rec.Code != http.StatusOK || got != want {
			t.Errorf("attachment %d: %d %s, want %s", index, rec.Code, got, want)
		}
	}
	if rec := get(id, 0, "Range", "bytes=5-14"); rec.Code != http.StatusPartialContent || rec.Body.String() != "attachment" {
		t.Errorf("seeking: %d %q", rec.Code, rec.Body)
	}
	if rec := get(id, 3); rec.Code == http.StatusOK {
		t.Errorf("only files in our attachments directory may be served: %s", rec.Body)
	}
	if rec := get(id, 4); rec.Code != http.StatusNotFound {
		t.Errorf("no such attachment: %d", rec.Code)
	}
	// What we sent is served from our copy.
	file := ts.upload("photo.png", "my photo")
	ts.post("/api/send", map[string]any{"chat_id": bob, "attachments": []string{file}}, http.StatusOK)
	if rec := get(ts.only(bob).ID, 0); rec.Body.String() != "my photo" || rec.Header().Get("Content-Type") != "image/png" {
		t.Errorf("own photo: %d %v %q", rec.Code, rec.Header(), rec.Body)
	}
}

func TestUploads(t *testing.T) {
	ts := newTestServer(t)
	a, b := ts.upload("same.txt", "one"), ts.upload("same.txt", "two")
	if a == b {
		t.Fatal("uploads must not overwrite each other")
	}
	for name, want := range map[string]string{
		"../../etc/passwd":                "passwd",
		"":                                "file",
		"..":                              "file",
		"a\x00b\n.txt":                    "ab.txt",
		strings.Repeat("ü", 200) + ".png": strings.Repeat("ü", 73) + ".png",
		"x." + strings.Repeat("e", 300):   "x." + strings.Repeat("e", 148),
	} {
		if got := cleanFilename(name); got != want {
			t.Errorf("%q: got %q, want %q", name, got, want)
		}
	}
	for _, name := range []string{"", "../messages.json", "..", ".", "missing"} {
		ts.post("/api/send", map[string]any{"chat_id": alice, "attachments": []string{name}}, http.StatusBadRequest)
	}
	// One byte too many leaves nothing behind.
	if _, size, err := ts.saveUpload("big", &zeros{maxUpload + 1}); err != nil || size <= maxUpload {
		t.Fatalf("big upload: %d %v", size, err)
	}
	if entries, _ := os.ReadDir(ts.attachmentsDir()); len(entries) != 2 {
		t.Fatalf("files left: %v", entries)
	}
}

// zeros is a reader of n zero bytes.
type zeros struct{ n int }

func (z *zeros) Read(p []byte) (int, error) {
	if z.n < len(p) {
		p = p[:z.n]
	}
	for i := range p {
		p[i] = 0
	}
	if z.n -= len(p); len(p) == 0 {
		return 0, fmt.Errorf("read past the end")
	}
	return len(p), nil
}

func TestAvatars(t *testing.T) {
	ts := newTestServer(t)
	png := []byte("\x89PNG\x0D\x0A\x1A\x0A one")
	broken, slow := true, make(chan struct{})
	ts.client.onAvatar = func(chatID string) ([]byte, error) {
		<-slow
		ts.client.mu.Lock()
		defer ts.client.mu.Unlock()
		switch {
		case chatID == alice && broken:
			return nil, errors.New("daemon down")
		case chatID == alice:
			return png, nil
		case chatID == bob:
			return []byte("<svg onload=alert(1)>"), nil
		}
		return nil, signal.ErrNoAvatar
	}
	get := func(chatID string) *httptest.ResponseRecorder {
		return ts.do(context.Background(), http.MethodGet, "/api/avatar?chat_id="+chatID, "", nil)
	}
	events := ts.subscribe()
	// Nobody waits for signal-cli, and it is asked once per chat.
	for i := 0; i < 2; i++ {
		for _, chatID := range []string{alice, bob, "group:g1"} {
			if rec := get(chatID); rec.Code != http.StatusNoContent {
				t.Fatalf("not loaded yet: %d", rec.Code)
			}
		}
	}
	close(slow)
	idle := func() bool { return ts.client.count("avatar") >= 3 && len(ts.avatarSlots) == 0 }
	waitFor(t, "the pictures", idle)
	if n := ts.client.count("avatar"); n != 3 || len(events) != 0 {
		t.Fatalf("%d calls, %d events", n, len(events))
	}
	// A failure is asked about again after a while; what is known is not.
	ts.client.set(func() { broken = false })
	ts.avatarMu.Lock()
	wait := time.Until(ts.avatars[alice].askAt)
	ts.avatars[alice] = picture{}
	ts.avatarMu.Unlock()
	if wait > time.Minute {
		t.Fatalf("a failure is not \"no picture\": next try in %s", wait)
	}
	get(alice)
	get(bob)
	waitFor(t, "the picture", func() bool { return len(events) == 1 })
	if e := <-events; e.Kind != "picture" || e.ChatID != alice {
		t.Fatalf("event: %+v", e)
	}
	if rec := get(alice); rec.Code != http.StatusOK || !bytes.Equal(rec.Body.Bytes(), png) || rec.Header().Get("Content-Type") != "image/png" {
		t.Fatalf("picture: %d %v", rec.Code, rec.Header())
	}
	if a, b := get(bob).Code, ts.client.count("avatar"); a != http.StatusNoContent || b != 4 {
		t.Fatalf("a picture must not be a document: %d, %d calls", a, b)
	}
	// After a change of names the old picture stays until the new one is there.
	ts.client.set(func() { ts.client.contacts = ts.client.contacts[:2]; png = append([]byte{}, append(png, '2')...) })
	ts.reloadDirectory()
	if e := <-events; e.Kind != "names" {
		t.Fatalf("event: %+v", e)
	}
	if rec := get(alice); rec.Code != http.StatusOK {
		t.Fatalf("the old picture should still be served: %d", rec.Code)
	}
	waitFor(t, "the new picture", func() bool { return len(events) == 1 })
	if rec := get(alice); !bytes.HasSuffix(rec.Body.Bytes(), []byte("2")) {
		t.Fatalf("new picture: %q", rec.Body)
	}
}

// --- access ---

func TestRejectsCrossSiteAPI(t *testing.T) {
	h := newTestServer(t).h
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
	if code := post(valid, `{"chat_id":"`+strings.Repeat("x", 130<<10)+`"}`); code != http.StatusRequestEntityTooLarge {
		t.Fatalf("oversized body: expected 413, got %d", code)
	}
}

func TestRejectsNonLoopback(t *testing.T) {
	h := newTestServer(t).h
	rec := httptest.NewRecorder()
	req := httptest.NewRequest(http.MethodGet, "/api/health", nil)
	req.RemoteAddr = "192.168.1.10:1234"
	h.ServeHTTP(rec, req)
	if rec.Code != http.StatusForbidden {
		t.Fatalf("expected 403 for non-loopback, got %d", rec.Code)
	}
}

// TestPageText runs the checks of the page's text and time functions.
func TestPageText(t *testing.T) {
	node, err := exec.LookPath("node")
	if err != nil {
		t.Skip("node is not installed")
	}
	if out, err := exec.Command(node, "testdata/text_test.mjs").CombinedOutput(); err != nil {
		t.Fatalf("%v\n%s", err, out)
	}
}
