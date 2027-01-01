package store

import (
	"testing"

	"github.com/AbuDhabi/signal-local-web/internal/signal"
)

const (
	ownUUID   = "11111111-1111-1111-1111-111111111111"
	aliceUUID = "22222222-2222-2222-2222-222222222222"
	bobUUID   = "33333333-3333-3333-3333-333333333333"
)

func incomingDM(author string, ts int64, text string) signal.Envelope {
	return signal.Envelope{SourceUUID: author, Timestamp: ts, DataMessage: &signal.DataMessage{Timestamp: ts, Message: text}}
}

func TestApplyDirectAndReplay(t *testing.T) {
	s, err := New("")
	if err != nil {
		t.Fatal(err)
	}
	env := incomingDM(aliceUUID, 100, "hello")
	res, err := s.ApplyEnvelope(env, ownUUID)
	if err != nil || !res.Changed {
		t.Fatalf("first apply: %+v %v", res, err)
	}
	res, err = s.ApplyEnvelope(env, ownUUID)
	if err != nil || res.Changed {
		t.Fatalf("replay must be harmless: %+v %v", res, err)
	}
	msgs := s.MessagesFor(aliceUUID)
	if len(msgs) != 1 || msgs[0].Author != aliceUUID || msgs[0].Status != "received" || msgs[0].ID != signal.MessageID(aliceUUID, 100) {
		t.Fatalf("direct message wrong: %+v", msgs)
	}
}

func TestApplyGroupMessage(t *testing.T) {
	s, _ := New("")
	env := signal.Envelope{SourceUUID: aliceUUID, Timestamp: 200, DataMessage: &signal.DataMessage{
		Timestamp: 200, Message: "group hi",
		GroupInfo: &signal.GroupInfo{GroupID: "g1", Type: "DELIVER"},
	}}
	res, err := s.ApplyEnvelope(env, ownUUID)
	if err != nil || !res.Changed || res.ChatID != "group:g1" {
		t.Fatalf("group apply: %+v %v", res, err)
	}
	if len(s.MessagesFor("group:g1")) != 1 || len(s.MessagesFor(aliceUUID)) != 0 {
		t.Fatalf("group message must land in the group, not the sender's chat")
	}
}

func TestApplySyncSent(t *testing.T) {
	s, _ := New("")
	// Sent from the phone to Alice.
	env := signal.Envelope{SourceUUID: ownUUID, Timestamp: 300, SyncMessage: &signal.SyncMessage{
		SentMessage: &signal.SentMessage{
			DestinationUUID: aliceUUID,
			DataMessage:     signal.DataMessage{Timestamp: 300, Message: "from phone"},
		},
	}}
	res, _ := s.ApplyEnvelope(env, ownUUID)
	if !res.Changed || res.ChatID != aliceUUID {
		t.Fatalf("sync sent: %+v", res)
	}
	msgs := s.MessagesFor(aliceUUID)
	if len(msgs) != 1 || msgs[0].Direction != "outgoing" || msgs[0].Author != ownUUID || msgs[0].Status != "sent" {
		t.Fatalf("sync sent must be outgoing by own UUID: %+v", msgs)
	}
	// Note to Self: destination is own UUID.
	env2 := signal.Envelope{SourceUUID: ownUUID, Timestamp: 301, SyncMessage: &signal.SyncMessage{
		SentMessage: &signal.SentMessage{
			DestinationUUID: ownUUID,
			DataMessage:     signal.DataMessage{Timestamp: 301, Message: "note"},
		},
	}}
	res, _ = s.ApplyEnvelope(env2, ownUUID)
	if !res.Changed || res.ChatID != ownUUID {
		t.Fatalf("note to self sync: %+v", res)
	}
	// Sync sent into a group.
	env3 := signal.Envelope{SourceUUID: ownUUID, Timestamp: 302, SyncMessage: &signal.SyncMessage{
		SentMessage: &signal.SentMessage{
			DestinationUUID: aliceUUID,
			DataMessage: signal.DataMessage{
				Timestamp: 302, Message: "group from phone",
				GroupInfo: &signal.GroupInfo{GroupID: "g1", Type: "DELIVER"},
			},
		},
	}}
	res, _ = s.ApplyEnvelope(env3, ownUUID)
	if !res.Changed || res.ChatID != "group:g1" {
		t.Fatalf("group sync sent: %+v", res)
	}
}

func TestApplyEdits(t *testing.T) {
	s, _ := New("")
	s.ApplyEnvelope(incomingDM(aliceUUID, 100, "hi"), ownUUID)
	edit := signal.Envelope{SourceUUID: aliceUUID, Timestamp: 200, EditMessage: &signal.EditMessage{
		TargetSentTimestamp: 100, DataMessage: &signal.DataMessage{Timestamp: 200, Message: "edited"},
	}}
	res, _ := s.ApplyEnvelope(edit, ownUUID)
	if !res.Changed {
		t.Fatal("incoming edit should change the message")
	}
	msgs := s.MessagesFor(aliceUUID)
	if len(msgs) != 1 || msgs[0].Text != "edited" || len(msgs[0].EditTimestamps) != 1 || msgs[0].EditTimestamps[0] != 200 {
		t.Fatalf("edit not applied: %+v", msgs)
	}
	// Unknown target: ignored.
	res, _ = s.ApplyEnvelope(signal.Envelope{SourceUUID: aliceUUID, Timestamp: 300, EditMessage: &signal.EditMessage{
		TargetSentTimestamp: 999, DataMessage: &signal.DataMessage{Timestamp: 300, Message: "nope"},
	}}, ownUUID)
	if res.Changed {
		t.Fatal("edit for unknown target must be ignored")
	}
	// Sync sent edit (own message).
	s.ApplyEnvelope(signal.Envelope{SourceUUID: ownUUID, Timestamp: 400, SyncMessage: &signal.SyncMessage{
		SentMessage: &signal.SentMessage{DestinationUUID: aliceUUID, DataMessage: signal.DataMessage{Timestamp: 400, Message: "mine"}},
	}}, ownUUID)
	res, _ = s.ApplyEnvelope(signal.Envelope{SourceUUID: ownUUID, Timestamp: 500, SyncMessage: &signal.SyncMessage{
		SentMessage: &signal.SentMessage{
			DestinationUUID: aliceUUID,
			EditMessage:     &signal.EditMessage{TargetSentTimestamp: 400, DataMessage: &signal.DataMessage{Timestamp: 500, Message: "mine edited"}},
		},
	}}, ownUUID)
	if !res.Changed {
		t.Fatal("sync sent edit should change the message")
	}
	if msgs := s.MessagesFor(aliceUUID); len(msgs) != 2 || msgs[1].Text != "mine edited" {
		t.Fatalf("sync edit not applied: %+v", msgs)
	}
}

func TestApplyReactionAndDelete(t *testing.T) {
	s, _ := New("")
	s.ApplyEnvelope(incomingDM(aliceUUID, 100, "hi"), ownUUID)
	s.ApplyEnvelope(incomingDM(bobUUID, 101, "bob"), ownUUID)
	react := func(emoji string, remove bool) signal.Envelope {
		return signal.Envelope{SourceUUID: bobUUID, Timestamp: 200, DataMessage: &signal.DataMessage{
			Timestamp: 200, Reaction: &signal.Reaction{Emoji: emoji, TargetAuthorUUID: aliceUUID, TargetSentTimestamp: 100, IsRemove: remove},
		}}
	}
	res, _ := s.ApplyEnvelope(react("👍", false), ownUUID)
	if !res.Changed {
		t.Fatal("reaction should change the target")
	}
	res, _ = s.ApplyEnvelope(react("❤️", false), ownUUID)
	if !res.Changed {
		t.Fatal("new reaction replaces the old one")
	}
	msgs := s.MessagesFor(aliceUUID)
	if len(msgs) != 1 || len(msgs[0].Reactions) != 1 || msgs[0].Reactions[0].Emoji != "❤️" {
		t.Fatalf("reaction replacement failed: %+v", msgs[0].Reactions)
	}
	res, _ = s.ApplyEnvelope(react("", true), ownUUID)
	if !res.Changed || len(s.MessagesFor(aliceUUID)[0].Reactions) != 0 {
		t.Fatalf("reaction removal failed: %+v", res)
	}
	// Delete by the author works; delete by someone else is ignored.
	del := func(author string) signal.Envelope {
		return signal.Envelope{SourceUUID: author, Timestamp: 300, DataMessage: &signal.DataMessage{
			Timestamp: 300, RemoteDelete: &signal.RemoteDelete{TargetTimestamp: 100},
		}}
	}
	res, _ = s.ApplyEnvelope(del(bobUUID), ownUUID)
	if res.Changed {
		t.Fatal("delete by non-author must be ignored")
	}
	res, _ = s.ApplyEnvelope(del(aliceUUID), ownUUID)
	if !res.Changed || !s.MessagesFor(aliceUUID)[0].Deleted {
		t.Fatalf("author delete should mark deleted: %+v", res)
	}
}

func TestApplyPlaceholders(t *testing.T) {
	s, _ := New("")
	// Sticker: stored as a placeholder, not dropped.
	res, _ := s.ApplyEnvelope(signal.Envelope{SourceUUID: aliceUUID, Timestamp: 100, DataMessage: &signal.DataMessage{
		Timestamp: 100, Sticker: &signal.Sticker{PackID: "p1", StickerID: 1},
	}}, ownUUID)
	if !res.Changed || s.MessagesFor(aliceUUID)[0].Text != "Sticker" {
		t.Fatalf("sticker placeholder: %+v", res)
	}
	// Shared contact: placeholder.
	res, _ = s.ApplyEnvelope(signal.Envelope{SourceUUID: aliceUUID, Timestamp: 101, DataMessage: &signal.DataMessage{
		Timestamp: 101, Contacts: []signal.SharedContact{{}},
	}}, ownUUID)
	if !res.Changed || s.MessagesFor(aliceUUID)[1].Text != "Shared contact" {
		t.Fatalf("shared contact placeholder: %+v", res)
	}
	// Call envelope: placeholder, never dropped.
	res, _ = s.ApplyEnvelope(signal.Envelope{SourceUUID: bobUUID, Timestamp: 102, CallMessage: []byte(`{}`)}, ownUUID)
	if !res.Changed || s.MessagesFor(bobUUID)[0].Text != "Call" {
		t.Fatalf("call placeholder: %+v", res)
	}
}

func TestApplyPollPaymentAdminDelete(t *testing.T) {
	s, _ := New("")
	// Poll creation: placeholder with the question, never dropped.
	res, _ := s.ApplyEnvelope(signal.Envelope{SourceUUID: aliceUUID, Timestamp: 100, DataMessage: &signal.DataMessage{
		Timestamp: 100, PollCreate: &signal.PollCreate{Question: "Lunch?", Options: []string{"pizza", "salad"}},
	}}, ownUUID)
	if !res.Changed || s.MessagesFor(aliceUUID)[0].Text != "Poll: Lunch?" {
		t.Fatalf("poll placeholder: %+v", res)
	}
	// Payment: placeholder.
	res, _ = s.ApplyEnvelope(signal.Envelope{SourceUUID: aliceUUID, Timestamp: 101, DataMessage: &signal.DataMessage{
		Timestamp: 101, Payment: &signal.Payment{Note: "dinner"},
	}}, ownUUID)
	if !res.Changed || s.MessagesFor(aliceUUID)[1].Text != "Payment" {
		t.Fatalf("payment placeholder: %+v", res)
	}
	// A vote on the poll is an action, not a new bubble.
	res, _ = s.ApplyEnvelope(signal.Envelope{SourceUUID: bobUUID, Timestamp: 102, DataMessage: &signal.DataMessage{
		Timestamp: 102, PollVote: &signal.PollVote{AuthorUUID: aliceUUID, TargetSentTimestamp: 100},
	}}, ownUUID)
	if res.Changed || len(s.MessagesFor(bobUUID)) != 0 {
		t.Fatalf("poll vote must not create a bubble: %+v", res)
	}
	// Admin delete removes someone else's message.
	s.ApplyEnvelope(incomingDM(aliceUUID, 200, "to delete"), ownUUID)
	res, _ = s.ApplyEnvelope(signal.Envelope{SourceUUID: bobUUID, Timestamp: 300, DataMessage: &signal.DataMessage{
		Timestamp: 300, AdminDelete: &signal.AdminDelete{TargetAuthorUUID: aliceUUID, TargetTimestamp: 200},
	}}, ownUUID)
	if !res.Changed || !s.MessagesFor(aliceUUID)[2].Deleted {
		t.Fatalf("admin delete should mark deleted: %+v", res)
	}
}

func TestApplyFormattingRanges(t *testing.T) {
	s, _ := New("")
	env := signal.Envelope{SourceUUID: aliceUUID, Timestamp: 100, DataMessage: &signal.DataMessage{
		Timestamp: 100, Message: "hello @bob world",
		TextStyles: []signal.TextStyle{{Style: "bold", Start: 0, Length: 5}},
		Mentions:   []signal.Mention{{UUID: bobUUID, Start: 6, Length: 4}},
	}}
	res, _ := s.ApplyEnvelope(env, ownUUID)
	if !res.Changed {
		t.Fatal("formatted message should be stored")
	}
	msgs := s.MessagesFor(aliceUUID)
	if len(msgs) != 1 || len(msgs[0].TextStyles) != 1 || len(msgs[0].Mentions) != 1 {
		t.Fatalf("ranges not stored: %+v", msgs)
	}
}

func TestPurgeExpired(t *testing.T) {
	s, _ := New("")
	s.Add([]signal.Message{
		{ChatID: aliceUUID, Author: ownUUID, Text: "own", Timestamp: 1000, Direction: "outgoing", Status: "sent", ExpiresInSeconds: 10},
		{ChatID: aliceUUID, Author: aliceUUID, Text: "read", Timestamp: 1000, Direction: "incoming", Status: "received", ExpiresInSeconds: 10},
		{ChatID: aliceUUID, Author: aliceUUID, Text: "unread", Timestamp: 2000, Direction: "incoming", Status: "received", ExpiresInSeconds: 10},
		{ChatID: aliceUUID, Author: aliceUUID, Text: "forever", Timestamp: 3000, Direction: "incoming", Status: "received"},
	})
	s.MarkRead(aliceUUID, 1000) // "read" read at 1000; "unread" (2000) not read
	if n := s.PurgeExpired(11000); n != 2 {
		t.Fatalf("expected 2 expired, got %d", n)
	}
	msgs := s.MessagesFor(aliceUUID)
	if len(msgs) != 2 || msgs[0].Text != "unread" || msgs[1].Text != "forever" {
		t.Fatalf("wrong survivors: %+v", msgs)
	}
	// Expiration-update records the chat setting.
	res, _ := s.ApplyEnvelope(signal.Envelope{SourceUUID: aliceUUID, Timestamp: 12000, DataMessage: &signal.DataMessage{
		Timestamp: 12000, ExpiresInSeconds: 60, IsExpirationUpdate: true,
	}}, ownUUID)
	if !res.Changed || s.GetChatState(aliceUUID).ExpiresInSeconds != 60 {
		t.Fatalf("expiration update not recorded: %+v", res)
	}
}

func TestApplyReceiptAndSyncRead(t *testing.T) {
	s, _ := New("")
	s.ApplyEnvelope(signal.Envelope{SourceUUID: ownUUID, Timestamp: 400, SyncMessage: &signal.SyncMessage{
		SentMessage: &signal.SentMessage{DestinationUUID: aliceUUID, DataMessage: signal.DataMessage{Timestamp: 400, Message: "mine"}},
	}}, ownUUID)
	receipt := func(isDelivery, isRead bool) signal.Envelope {
		return signal.Envelope{SourceUUID: aliceUUID, Timestamp: 500, Receipt: &signal.Receipt{
			IsDelivery: isDelivery, IsRead: isRead, Timestamps: []int64{400},
		}}
	}
	res, _ := s.ApplyEnvelope(receipt(true, false), ownUUID)
	if !res.Changed || s.MessagesFor(aliceUUID)[0].Status != "delivered" {
		t.Fatalf("delivery receipt: %+v", res)
	}
	res, _ = s.ApplyEnvelope(receipt(false, true), ownUUID)
	if !res.Changed || s.MessagesFor(aliceUUID)[0].Status != "read" {
		t.Fatalf("read receipt: %+v", res)
	}
	res, _ = s.ApplyEnvelope(receipt(true, false), ownUUID)
	if res.Changed || s.MessagesFor(aliceUUID)[0].Status != "read" {
		t.Fatal("status must never go backwards")
	}
	// Sync read clears unread for the sender's chat.
	s.ApplyEnvelope(incomingDM(aliceUUID, 600, "incoming"), ownUUID)
	if convs := s.Conversations(); len(convs) != 1 || convs[0].Unread != 1 {
		t.Fatalf("expected 1 unread: %+v", convs)
	}
	res, _ = s.ApplyEnvelope(signal.Envelope{SourceUUID: ownUUID, Timestamp: 700, SyncMessage: &signal.SyncMessage{
		ReadMessages: []signal.SyncRead{{SenderUUID: aliceUUID, Timestamp: 600}},
	}}, ownUUID)
	if !res.Changed || s.Conversations()[0].Unread != 0 {
		t.Fatalf("sync read should clear unread: %+v", res)
	}
}
