package store

import (
	"testing"

	"github.com/AbuDhabi/signal-local-web/internal/signal"
)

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
	if n := s.Add(msgs); n != 2 {
		t.Fatalf("expected 2 added, got %d", n)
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
