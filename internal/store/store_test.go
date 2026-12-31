package store

import (
	"os"
	"testing"

	"github.com/AbuDhabi/signal-local-web/internal/signal"
)

func writeOldStore(path string) error {
	return os.WriteFile(path, []byte(`[{"id":"x:1","sender":"+12025550101","text":"old"}]`), 0o600)
}

func TestAddDedupAndConversations(t *testing.T) {
	s, err := New("")
	if err != nil {
		t.Fatal(err)
	}
	msgs := []signal.Message{
		{ID: "22222222-2222-2222-2222-222222222222:1", ChatID: "22222222-2222-2222-2222-222222222222", Author: "22222222-2222-2222-2222-222222222222", Text: "hi", Timestamp: 1, Direction: "incoming", Status: "received"},
		{ID: "22222222-2222-2222-2222-222222222222:1", ChatID: "22222222-2222-2222-2222-222222222222", Author: "22222222-2222-2222-2222-222222222222", Text: "hi", Timestamp: 1, Direction: "incoming", Status: "received"},
		{ChatID: "22222222-2222-2222-2222-222222222222", Author: "11111111-1111-1111-1111-111111111111", Text: "yo", Timestamp: 2, Direction: "outgoing", Status: "sent"},
	}
	if n, err := s.Add(msgs); err != nil || n != 2 {
		t.Fatalf("expected 2 added, got %d (%v)", n, err)
	}
	chat := "22222222-2222-2222-2222-222222222222"
	got := s.MessagesFor(chat)
	if len(got) != 2 {
		t.Fatalf("expected 2 messages, got %d", len(got))
	}
	// The outgoing message gets its id derived as author:timestamp.
	if got[1].ID != "11111111-1111-1111-1111-111111111111:2" {
		t.Fatalf("expected derived id, got %q", got[1].ID)
	}
	convs := s.Conversations()
	if len(convs) != 1 || convs[0].ChatID != chat || convs[0].Count != 2 {
		t.Fatalf("expected 1 conversation for %s with count 2, got %+v", chat, convs)
	}
}

func TestUpdateAndLookup(t *testing.T) {
	s, err := New("")
	if err != nil {
		t.Fatal(err)
	}
	chat := "22222222-2222-2222-2222-222222222222"
	author := "22222222-2222-2222-2222-222222222222"
	if _, err := s.Add([]signal.Message{{ChatID: chat, Author: author, Text: "hi", Timestamp: 1, Direction: "incoming", Status: "received"}}); err != nil {
		t.Fatal(err)
	}
	// Update: edit text and record the edit timestamp.
	m, ok := s.GetByID(signal.MessageID(author, 1))
	if !ok {
		t.Fatal("message should exist by id")
	}
	m.Text = "edited"
	m.EditTimestamps = []int64{2}
	if err := s.Update(m); err != nil {
		t.Fatal(err)
	}
	if got, ok := s.Lookup(author, 1); !ok || got.Text != "edited" {
		t.Fatalf("lookup by original timestamp failed: %+v %v", got, ok)
	}
	if got, ok := s.Lookup(author, 2); !ok || got.Text != "edited" {
		t.Fatalf("lookup by edit timestamp failed: %+v %v", got, ok)
	}
	if _, ok := s.Lookup(author, 99); ok {
		t.Fatal("unknown timestamp must not be found")
	}
}

func TestReloadFromDiskAndChatState(t *testing.T) {
	path := t.TempDir() + "/messages.json"
	s, err := New(path)
	if err != nil {
		t.Fatal(err)
	}
	chat := "22222222-2222-2222-2222-222222222222"
	if _, err := s.Add([]signal.Message{{ChatID: chat, Author: chat, Text: "hi", Timestamp: 1, Direction: "incoming", Status: "received"}}); err != nil {
		t.Fatal(err)
	}
	if err := s.SetChatState(chat, ChatState{ChatID: chat, LastRead: 1, Pinned: true, Draft: "draft"}); err != nil {
		t.Fatal(err)
	}
	s2, err := New(path)
	if err != nil {
		t.Fatal(err)
	}
	if len(s2.MessagesFor(chat)) != 1 {
		t.Fatalf("reload lost messages: %+v", s2.MessagesFor(chat))
	}
	st := s2.GetChatState(chat)
	if !st.Pinned || st.LastRead != 1 || st.Draft != "draft" {
		t.Fatalf("reload lost chat state: %+v", st)
	}
	if convs := s2.Conversations(); len(convs) != 1 || convs[0].Unread != 0 {
		t.Fatalf("read message must not count as unread: %+v", convs)
	}
}

func TestOldFormatRenamedToBak(t *testing.T) {
	path := t.TempDir() + "/messages.json"
	if err := writeOldStore(path); err != nil {
		t.Fatal(err)
	}
	s, err := New(path)
	if err != nil {
		t.Fatal(err)
	}
	if len(s.MessagesFor("22222222-2222-2222-2222-222222222222")) != 0 {
		t.Fatal("old format must not be migrated")
	}
	if _, err := os.Stat(path + ".bak"); err != nil {
		t.Fatalf("old store should be renamed to .bak: %v", err)
	}
}

func TestPersistErrorReported(t *testing.T) {
	// A directory as the store path: writes fail, Add must report it.
	s, err := New(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	if _, err := s.Add([]signal.Message{{ChatID: "c", Author: "a", Text: "hi", Timestamp: 1}}); err == nil {
		t.Fatal("expected persistence error")
	}
}

func TestMessagesWindow(t *testing.T) {
	s, err := New("")
	if err != nil {
		t.Fatal(err)
	}
	chat := "22222222-2222-2222-2222-222222222222"
	for i := 1; i <= 5; i++ {
		s.Add([]signal.Message{{ChatID: chat, Author: chat, Text: "m", Timestamp: int64(i)}})
	}
	if got := s.MessagesWindow(chat, 2, 0); len(got) != 2 || got[0].Timestamp != 4 || got[1].Timestamp != 5 {
		t.Fatalf("last 2 window: %+v", got)
	}
	if got := s.MessagesWindow(chat, 2, 4); len(got) != 2 || got[0].Timestamp != 2 || got[1].Timestamp != 3 {
		t.Fatalf("before window: %+v", got)
	}
}

func TestChatIDHelpers(t *testing.T) {
	if signal.GroupChatID("a/b+c") != "group:a/b+c" || !signal.IsGroupChat("group:a/b+c") {
		t.Fatal("group chat id helpers broken")
	}
	if signal.IsGroupChat("22222222-2222-2222-2222-222222222222") {
		t.Fatal("UUID chat must not be a group")
	}
	if signal.MessageID("22222222-2222-2222-2222-222222222222", 42) != "22222222-2222-2222-2222-222222222222:42" {
		t.Fatal("message id must be author:timestamp")
	}
	env := signal.Envelope{SourceUUID: "22222222-2222-2222-2222-222222222222", DataMessage: &signal.DataMessage{GroupInfo: &signal.GroupInfo{GroupID: "g1"}}}
	if signal.ChatIDForEnvelope(env) != "group:g1" {
		t.Fatalf("group envelope should use group chat id, got %q", signal.ChatIDForEnvelope(env))
	}
	env2 := signal.Envelope{SourceNumber: "+12025550102"}
	if signal.ChatIDForEnvelope(env2) != "+12025550102" {
		t.Fatalf("number fallback expected, got %q", signal.ChatIDForEnvelope(env2))
	}
}
