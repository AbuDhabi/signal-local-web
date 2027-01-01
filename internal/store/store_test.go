package store

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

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
	if _, changed, err := s.Modify(signal.MessageID(author, 1), func(m *signal.Message) bool {
		SetText(m, "edited", 2)
		return true
	}); err != nil || !changed {
		t.Fatalf("modify: %v %v", changed, err)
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
	if _, err := s.ModifyChat(chat, func(c *ChatState) { c.LastRead, c.Pinned, c.Draft = 1, true, "draft" }); err != nil {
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
	path := filepath.Join(t.TempDir(), "messages.json")
	s, err := New(path)
	if err != nil {
		t.Fatal(err)
	}
	// A directory in the way of the temporary file: writes fail.
	if err := os.Mkdir(path+".tmp", 0o700); err != nil {
		t.Fatal(err)
	}
	if _, err := s.Add([]signal.Message{{ChatID: "c", Author: "a", Text: "hi", Timestamp: 1}}); err == nil {
		t.Fatal("expected persistence error")
	}
}

func TestUnreadableFileIsAnError(t *testing.T) {
	dir := t.TempDir()
	if _, err := New(dir); err == nil { // a directory cannot be read as a file
		t.Fatal("an unreadable history must stop the program")
	}
	path := filepath.Join(dir, "messages.json")
	if err := os.WriteFile(path, []byte(`{"messages":[{"id"`), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := New(path); err == nil {
		t.Fatal("a damaged history must stop the program")
	}
	if data, _ := os.ReadFile(path); string(data) != `{"messages":[{"id"` {
		t.Fatalf("the file must be left alone: %q", data)
	}
	if err := os.WriteFile(path, nil, 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := New(path); err != nil {
		t.Fatalf("an empty file is fine: %v", err)
	}
}

func TestMessagesRange(t *testing.T) {
	s, err := New("")
	if err != nil {
		t.Fatal(err)
	}
	for i, ts := range []int64{1, 2, 3, 3, 4, 5} {
		s.Add([]signal.Message{{ID: fmt.Sprint(i), ChatID: "c", Timestamp: ts}})
	}
	for _, tc := range []struct {
		r    Range
		want string
	}{
		{Range{}, "012345"},
		{Range{Limit: 2}, "45"},
		{Range{Limit: 3}, "2345"}, // both with timestamp 3
		{Range{Limit: 1, Before: 3}, "1"},
		{Range{From: 3}, "2345"},
	} {
		got := ""
		for _, m := range s.Messages("c", tc.r) {
			got += m.ID
		}
		if got != tc.want {
			t.Errorf("%+v: got %s, want %s", tc.r, got, tc.want)
		}
	}
}

func TestStatusRules(t *testing.T) {
	for _, tc := range [][3]string{
		{"sending", "sent", "sent"}, {"sending", "failed", "failed"}, {"sending", "delivered", "delivered"},
		{"delivered", "sent", "delivered"}, {"delivered", "failed", "delivered"}, {"sent", "failed", "sent"},
		{"read", "delivered", "read"}, {"failed", "sent", "failed"}, {"failed", "delivered", "delivered"},
		{"failed", "sending", "sending"}, {"sent", "sending", "sent"},
	} {
		if got := nextStatus(tc[0], tc[1]); got != tc[2] {
			t.Errorf("%s then %s: got %s, want %s", tc[0], tc[1], got, tc[2])
		}
	}
}

func TestSortPinnedAndArchived(t *testing.T) {
	s, _ := New("")
	for i, chat := range []string{"old", "new", "pinned", "archived"} {
		s.Add([]signal.Message{{ChatID: chat, Author: "a", Text: "x", Timestamp: int64(i + 1)}})
	}
	s.Add([]signal.Message{{ChatID: "archived", Author: "a", Text: "x", Timestamp: 99}})
	s.ModifyChat("pinned", func(c *ChatState) { c.Pinned = true })
	s.ModifyChat("archived", func(c *ChatState) { c.Archived = true })
	s.ModifyChat("new", func(c *ChatState) { c.Muted = true })
	var got []string
	for _, c := range s.Conversations() {
		got = append(got, c.ChatID)
	}
	if strings.Join(got, " ") != "pinned new old archived" {
		t.Fatalf("order: %v", got)
	}
}

// Files of deleted and expired messages must go too, but only our own
// copies and only when nothing else uses them.
func TestFilesAreRemovedWithMessages(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "messages.json")
	s, err := New(path)
	if err != nil {
		t.Fatal(err)
	}
	att := filepath.Join(dir, "attachments")
	if err := os.Mkdir(att, 0o700); err != nil {
		t.Fatal(err)
	}
	exists := func(name string) bool {
		_, err := os.Stat(filepath.Join(dir, name))
		return err == nil
	}
	for _, name := range []string{"attachments/a", "attachments/b", "attachments/shared", "attachments/c", "attachments/unused", "outside"} {
		if err := os.WriteFile(filepath.Join(dir, name), []byte("x"), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	message := func(ts int64, files ...string) signal.Message {
		m := signal.Message{ChatID: "c", Author: "me", Text: "secret", Timestamp: ts, Direction: "outgoing", Status: "sent"}
		for _, f := range files {
			m.Attachments = append(m.Attachments, signal.Attachment{LocalPath: f})
		}
		return m
	}
	expiring := message(3, "c")
	expiring.ExpiresInSeconds, expiring.ExpireStart = 1, 3
	s.Add([]signal.Message{message(1, "a", "shared", "../outside"), message(2, filepath.Join(att, "b"), "shared"), expiring})

	if _, changed, err := s.Modify("me:1", Scrub); !changed || err != nil {
		t.Fatalf("scrub: %v %v", changed, err)
	}
	if exists("attachments/a") || !exists("attachments/shared") || !exists("outside") {
		t.Fatal("deleting for everyone must remove only our unused copies")
	}
	if data, _ := os.ReadFile(path); strings.Count(string(data), "secret") != 2 {
		t.Fatalf("the text must be gone from the file: %s", data)
	}
	s.Remove("me:2")
	if exists("attachments/b") || exists("attachments/shared") {
		t.Fatal("deleting for me must remove the files")
	}
	if _, err := s.PurgeExpired(5000); err != nil || exists("attachments/c") {
		t.Fatalf("expiry must remove the files: %v", err)
	}
	s.RemoveUnusedFiles(time.Hour)
	if !exists("attachments/unused") {
		t.Fatal("a fresh upload must stay")
	}
	s.RemoveUnusedFiles(0)
	if exists("attachments/unused") {
		t.Fatal("an old unused upload must go")
	}
}

func TestReloadRepairsAndKeepsEventID(t *testing.T) {
	path := filepath.Join(t.TempDir(), "messages.json")
	s, err := New(path)
	if err != nil {
		t.Fatal(err)
	}
	s.Add([]signal.Message{{ChatID: "c", Author: "me", Text: "x", Timestamp: 1, Direction: "outgoing", Status: "sending"}})
	env := signal.Envelope{SourceUUID: "c", Timestamp: 2, DataMessage: &signal.DataMessage{Timestamp: 2, Message: "hi"}}
	if _, err := s.ApplyEvent("7-3", env, "me", 2); err != nil {
		t.Fatal(err)
	}
	s, err = New(path)
	if err != nil {
		t.Fatal(err)
	}
	if s.LastEventID() != "7-3" {
		t.Fatalf("event id: %q", s.LastEventID())
	}
	if m, _ := s.GetByID("me:1"); m.Status != "failed" {
		t.Fatalf("a cut off send must be failed after a restart: %+v", m)
	}
}

func TestSetOwnUUIDMovesMessages(t *testing.T) {
	s, _ := New("")
	s.Add([]signal.Message{
		{ChatID: "+1", Author: "+1", Text: "note", Timestamp: 1, Direction: "outgoing", Status: "sent"},
		{ChatID: "alice", Author: "+1", Text: "hi", Timestamp: 2, Direction: "outgoing", Status: "sent"},
		{ChatID: "alice", Author: "alice", Text: "yo", Timestamp: 3, Direction: "incoming", Reactions: []signal.ReactionEntry{{Author: "+1", Emoji: "x"}}},
	})
	if moved, err := s.SetOwnUUID("+1", "me"); !moved || err != nil {
		t.Fatalf("move: %v %v", moved, err)
	}
	if len(s.MessagesFor("me")) != 1 || len(s.MessagesFor("+1")) != 0 || s.OwnUUID("+1") != "me" {
		t.Fatal("Note to Self must move to the UUID chat")
	}
	if m, ok := s.GetByID("+1:2"); !ok || m.ID != "me:2" || m.Author != "me" {
		t.Fatalf("the old id must still work: %+v %v", m, ok)
	}
	if m, _ := s.GetByID("alice:3"); m.Reactions[0].Author != "me" {
		t.Fatalf("our reaction must move: %+v", m.Reactions)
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
