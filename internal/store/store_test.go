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
		{ID: "1", Sender: "+12025550101", Recipient: "+12025550102", Text: "hi", Timestamp: 1, Direction: "incoming"},
		{ID: "1", Sender: "+12025550101", Recipient: "+12025550102", Text: "hi", Timestamp: 1, Direction: "incoming"},
		{ID: "2", Sender: "+12025550102", Recipient: "+12025550101", Text: "yo", Timestamp: 2, Direction: "outgoing"},
	}
	if n := s.Add(msgs); n != 2 {
		t.Fatalf("expected 2 added, got %d", n)
	}
	if got := s.MessagesFor("+12025550101"); len(got) != 2 {
		t.Fatalf("expected 2 messages, got %d", len(got))
	}
	// Both messages involve the same peer (+12025550101): one incoming
	// from them, one outgoing to them, so they form a single conversation.
	convs := s.Conversations()
	if len(convs) != 1 || convs[0].Peer != "+12025550101" || convs[0].Count != 2 {
		t.Fatalf("expected 1 conversation for +12025550101 with count 2, got %+v", convs)
	}
}
