package store

import (
	"encoding/json"
	"testing"

	"github.com/AbuDhabi/signal-local-web/internal/signal"
)

const (
	ownUUID   = "11111111-1111-1111-1111-111111111111"
	aliceUUID = "22222222-2222-2222-2222-222222222222"
	bobUUID   = "33333333-3333-3333-3333-333333333333"
)

// applied is an ApplyResult in the form most tests look at.
type applied struct {
	ApplyResult
	Changed bool
	ChatID  string
}

// apply applies an envelope "now", without an event id.
func apply(s *Store, env signal.Envelope, own string) (applied, error) {
	res, err := s.ApplyEvent("", env, own, 1700000000000)
	a := applied{ApplyResult: res, Changed: len(res.Chats) > 0}
	if a.Changed {
		a.ChatID = res.Chats[0]
	}
	return a, err
}

func incomingDM(author string, ts int64, text string) signal.Envelope {
	return signal.Envelope{SourceUUID: author, Timestamp: ts, DataMessage: &signal.DataMessage{Timestamp: ts, Message: text}}
}

func TestApplyDirectAndReplay(t *testing.T) {
	s, err := New("")
	if err != nil {
		t.Fatal(err)
	}
	env := incomingDM(aliceUUID, 100, "hello")
	res, err := apply(s, env, ownUUID)
	if err != nil || !res.Changed {
		t.Fatalf("first apply: %+v %v", res, err)
	}
	res, err = apply(s, env, ownUUID)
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
	res, err := apply(s, env, ownUUID)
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
	res, _ := apply(s, env, ownUUID)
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
	res, _ = apply(s, env2, ownUUID)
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
	res, _ = apply(s, env3, ownUUID)
	if !res.Changed || res.ChatID != "group:g1" {
		t.Fatalf("group sync sent: %+v", res)
	}
}

func TestApplyEdits(t *testing.T) {
	s, _ := New("")
	apply(s, incomingDM(aliceUUID, 100, "hi"), ownUUID)
	edit := signal.Envelope{SourceUUID: aliceUUID, Timestamp: 200, EditMessage: &signal.EditMessage{
		TargetSentTimestamp: 100, DataMessage: &signal.DataMessage{Timestamp: 200, Message: "edited"},
	}}
	res, _ := apply(s, edit, ownUUID)
	if !res.Changed {
		t.Fatal("incoming edit should change the message")
	}
	msgs := s.MessagesFor(aliceUUID)
	if len(msgs) != 1 || msgs[0].Text != "edited" || len(msgs[0].EditTimestamps) != 1 || msgs[0].EditTimestamps[0] != 200 {
		t.Fatalf("edit not applied: %+v", msgs)
	}
	// Unknown target: ignored.
	res, _ = apply(s, signal.Envelope{SourceUUID: aliceUUID, Timestamp: 300, EditMessage: &signal.EditMessage{
		TargetSentTimestamp: 999, DataMessage: &signal.DataMessage{Timestamp: 300, Message: "nope"},
	}}, ownUUID)
	if res.Changed {
		t.Fatal("edit for unknown target must be ignored")
	}
	// Sync sent edit (own message).
	apply(s, signal.Envelope{SourceUUID: ownUUID, Timestamp: 400, SyncMessage: &signal.SyncMessage{
		SentMessage: &signal.SentMessage{DestinationUUID: aliceUUID, DataMessage: signal.DataMessage{Timestamp: 400, Message: "mine"}},
	}}, ownUUID)
	res, _ = apply(s, signal.Envelope{SourceUUID: ownUUID, Timestamp: 500, SyncMessage: &signal.SyncMessage{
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
	apply(s, incomingDM(aliceUUID, 100, "hi"), ownUUID)
	apply(s, incomingDM(bobUUID, 101, "bob"), ownUUID)
	react := func(emoji string, remove bool) signal.Envelope {
		return signal.Envelope{SourceUUID: bobUUID, Timestamp: 200, DataMessage: &signal.DataMessage{
			Timestamp: 200, Reaction: &signal.Reaction{Emoji: emoji, TargetAuthorUUID: aliceUUID, TargetSentTimestamp: 100, IsRemove: remove},
		}}
	}
	res, _ := apply(s, react("👍", false), ownUUID)
	if !res.Changed {
		t.Fatal("reaction should change the target")
	}
	res, _ = apply(s, react("❤️", false), ownUUID)
	if !res.Changed {
		t.Fatal("new reaction replaces the old one")
	}
	msgs := s.MessagesFor(aliceUUID)
	if len(msgs) != 1 || len(msgs[0].Reactions) != 1 || msgs[0].Reactions[0].Emoji != "❤️" {
		t.Fatalf("reaction replacement failed: %+v", msgs[0].Reactions)
	}
	res, _ = apply(s, react("", true), ownUUID)
	if !res.Changed || len(s.MessagesFor(aliceUUID)[0].Reactions) != 0 {
		t.Fatalf("reaction removal failed: %+v", res)
	}
	// Delete by the author works; delete by someone else is ignored.
	del := func(author string) signal.Envelope {
		return signal.Envelope{SourceUUID: author, Timestamp: 300, DataMessage: &signal.DataMessage{
			Timestamp: 300, RemoteDelete: &signal.RemoteDelete{TargetTimestamp: 100},
		}}
	}
	res, _ = apply(s, del(bobUUID), ownUUID)
	if res.Changed {
		t.Fatal("delete by non-author must be ignored")
	}
	res, _ = apply(s, del(aliceUUID), ownUUID)
	if !res.Changed || !s.MessagesFor(aliceUUID)[0].Deleted {
		t.Fatalf("author delete should mark deleted: %+v", res)
	}
}

func TestApplyPlaceholders(t *testing.T) {
	s, _ := New("")
	// Sticker: stored as a placeholder, not dropped.
	res, _ := apply(s, signal.Envelope{SourceUUID: aliceUUID, Timestamp: 100, DataMessage: &signal.DataMessage{
		Timestamp: 100, Sticker: &signal.Sticker{PackID: "p1", StickerID: 1},
	}}, ownUUID)
	if !res.Changed || s.MessagesFor(aliceUUID)[0].Text != "Sticker" {
		t.Fatalf("sticker placeholder: %+v", res)
	}
	// Shared contact: placeholder.
	res, _ = apply(s, signal.Envelope{SourceUUID: aliceUUID, Timestamp: 101, DataMessage: &signal.DataMessage{
		Timestamp: 101, Contacts: []signal.SharedContact{{}},
	}}, ownUUID)
	if !res.Changed || s.MessagesFor(aliceUUID)[1].Text != "Shared contact" {
		t.Fatalf("shared contact placeholder: %+v", res)
	}
}

func TestApplyPollPaymentAdminDelete(t *testing.T) {
	s, _ := New("")
	// Poll creation: placeholder with the question, never dropped.
	res, _ := apply(s, signal.Envelope{SourceUUID: aliceUUID, Timestamp: 100, DataMessage: &signal.DataMessage{
		Timestamp: 100, PollCreate: &signal.PollCreate{Question: "Lunch?", Options: []string{"pizza", "salad"}},
	}}, ownUUID)
	if !res.Changed || s.MessagesFor(aliceUUID)[0].Text != "Poll: Lunch?" {
		t.Fatalf("poll placeholder: %+v", res)
	}
	// Payment: placeholder.
	res, _ = apply(s, signal.Envelope{SourceUUID: aliceUUID, Timestamp: 101, DataMessage: &signal.DataMessage{
		Timestamp: 101, Payment: &signal.Payment{Note: "dinner"},
	}}, ownUUID)
	if !res.Changed || s.MessagesFor(aliceUUID)[1].Text != "Payment" {
		t.Fatalf("payment placeholder: %+v", res)
	}
	// A vote on the poll is an action, not a new bubble.
	res, _ = apply(s, signal.Envelope{SourceUUID: bobUUID, Timestamp: 102, DataMessage: &signal.DataMessage{
		Timestamp: 102, PollVote: &signal.PollVote{AuthorUUID: aliceUUID, TargetSentTimestamp: 100},
	}}, ownUUID)
	if res.Changed || len(s.MessagesFor(bobUUID)) != 0 {
		t.Fatalf("poll vote must not create a bubble: %+v", res)
	}
	// Admin delete removes someone else's message.
	apply(s, incomingDM(aliceUUID, 200, "to delete"), ownUUID)
	res, _ = apply(s, signal.Envelope{SourceUUID: bobUUID, Timestamp: 300, DataMessage: &signal.DataMessage{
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
	res, _ := apply(s, env, ownUUID)
	if !res.Changed {
		t.Fatal("formatted message should be stored")
	}
	msgs := s.MessagesFor(aliceUUID)
	if len(msgs) != 1 || len(msgs[0].TextStyles) != 1 || len(msgs[0].Mentions) != 1 {
		t.Fatalf("ranges not stored: %+v", msgs)
	}
}

func TestCallIsOneMessage(t *testing.T) {
	s, _ := New("")
	// Parsed from JSON, as the steps of one call arrive.
	for _, data := range []string{
		`{"envelope":{"sourceUuid":"bob","timestamp":1,"callMessage":{"offerMessage":{"id":7,"type":"VIDEO_CALL","opaque":"x"}}}}`,
		`{"envelope":{"sourceUuid":"bob","timestamp":2,"callMessage":{"iceUpdateMessages":[{"id":7,"opaque":"x"}]}}}`,
		`{"envelope":{"sourceUuid":"bob","timestamp":3,"callMessage":{"hangupMessage":{"id":7,"type":"NORMAL","deviceId":1}}}}`,
		`{"envelope":{"sourceUuid":"bob","timestamp":4,"callMessage":{"offerMessage":{"id":8,"type":"AUDIO_CALL","opaque":"x"}}}}`,
	} {
		var payload struct{ Envelope signal.Envelope }
		if err := json.Unmarshal([]byte(data), &payload); err != nil {
			t.Fatal(err)
		}
		apply(s, payload.Envelope, ownUUID)
	}
	msgs := s.MessagesFor("bob")
	if len(msgs) != 2 || msgs[0].Text != "Video call" || msgs[1].Text != "Voice call" || msgs[0].Kind != signal.KindCall {
		t.Fatalf("one line per call: %+v", msgs)
	}
	// A group call announces itself several times with the same era.
	for ts := int64(10); ts < 13; ts++ {
		apply(s, signal.Envelope{SourceUUID: bobUUID, Timestamp: ts, DataMessage: &signal.DataMessage{
			Timestamp: ts, GroupInfo: &signal.GroupInfo{GroupID: "g"}, GroupCallUpdate: &signal.GroupCallUpdate{EraID: "era"},
		}}, ownUUID)
	}
	if msgs := s.MessagesFor("group:g"); len(msgs) != 1 || msgs[0].Text != "Group call" {
		t.Fatalf("one line per group call: %+v", msgs)
	}
	// A call is unread, but gets no read receipt.
	if unread, _ := s.ReadChat("bob", 100); len(unread) != 0 || s.GetChatState("bob").LastRead != 4 {
		t.Fatalf("call must be marked read without a receipt: %v", unread)
	}
}

func TestDisappearingMessages(t *testing.T) {
	s, _ := New("")
	timed := func(author string, ts int64) signal.Envelope {
		env := incomingDM(author, ts, "timed")
		env.DataMessage.ExpiresInSeconds = 10
		return env
	}
	// Sent at 1000 and 2000, read much later and at different times.
	apply(s, timed(aliceUUID, 1000), ownUUID)
	if unread, _ := s.ReadChat(aliceUUID, 500000); len(unread[aliceUUID]) != 1 {
		t.Fatalf("unread: %v", unread)
	}
	apply(s, timed(aliceUUID, 2000), ownUUID)
	s.ReadChat(aliceUUID, 505000)
	apply(s, timed(aliceUUID, 3000), ownUUID) // stays unread
	s.Add([]signal.Message{{ChatID: bobUUID, Author: ownUUID, Text: "own", Timestamp: 400000, ExpireStart: 400000, Direction: "outgoing", Status: "sent", ExpiresInSeconds: 10}})
	for _, step := range []struct {
		now         int64
		alice, bob  int
		description string
	}{
		{409999, 3, 1, "nothing is due"},
		{410000, 3, 0, "our own message counts from sending"},
		{509999, 3, 0, "the first one counts from reading"},
		{510000, 2, 0, "the first one is due, the second was read later"},
		{515000, 1, 0, "the second one is due"},
		{9999999, 1, 0, "an unread message stays"},
	} {
		if _, err := s.PurgeExpired(step.now); err != nil {
			t.Fatal(err)
		}
		if a, b := len(s.MessagesFor(aliceUUID)), len(s.MessagesFor(bobUUID)); a != step.alice || b != step.bob {
			t.Fatalf("at %d (%s): %d and %d messages", step.now, step.description, a, b)
		}
	}
}

func TestTimerChangeLine(t *testing.T) {
	s, _ := New("")
	change := func(ts int64, seconds int) applied {
		res, _ := apply(s, signal.Envelope{SourceUUID: aliceUUID, Timestamp: ts, DataMessage: &signal.DataMessage{
			Timestamp: ts, ExpiresInSeconds: seconds, IsExpirationUpdate: true,
		}}, ownUUID)
		return res
	}
	if res := change(1, 3600); !res.Reload || res.New != nil || s.GetChatState(aliceUUID).ExpiresInSeconds != 3600 {
		t.Fatalf("timer change: %+v", res)
	}
	change(2, 0)
	msgs := s.MessagesFor(aliceUUID)
	if len(msgs) != 2 || msgs[0].Text != "Disappearing messages set to 1 hour" || msgs[1].Text != "Disappearing messages turned off" {
		t.Fatalf("timer lines: %+v", msgs)
	}
	if c := s.Conversations()[0]; c.Unread != 0 {
		t.Fatalf("a timer line must not count as unread: %+v", c)
	}
	for seconds, want := range map[int]string{30: "30 seconds", 300: "5 minutes", 86400: "1 day", 4 * 604800: "4 weeks", 5400: "90 minutes"} {
		if got := durationText(seconds); got != want {
			t.Errorf("%d seconds: %q, want %q", seconds, got, want)
		}
	}
}

func TestReadOnPhoneMarksTheRightChat(t *testing.T) {
	s, _ := New("")
	inGroup := incomingDM(aliceUUID, 100, "in the group")
	inGroup.DataMessage.GroupInfo = &signal.GroupInfo{GroupID: "g"}
	apply(s, inGroup, ownUUID)
	apply(s, incomingDM(aliceUUID, 90, "private"), ownUUID)
	read := func(ts int64) applied {
		res, _ := apply(s, signal.Envelope{SourceUUID: ownUUID, Timestamp: 200, SyncMessage: &signal.SyncMessage{
			ReadMessages: []signal.SyncRead{{SenderUUID: aliceUUID, Timestamp: ts}},
		}}, ownUUID)
		return res
	}
	if res := read(100); res.ChatID != "group:g" {
		t.Fatalf("the group must be marked read: %+v", res)
	}
	if s.GetChatState("group:g").LastRead != 100 || s.GetChatState(aliceUUID).LastRead != 0 {
		t.Fatal("reading a group must leave the private chat unread")
	}
	if res := read(12345); res.Changed {
		t.Fatalf("an unknown message must be ignored: %+v", res)
	}
}

func TestEditReplacesFormattingAndIgnoresOlder(t *testing.T) {
	s, _ := New("")
	env := incomingDM(aliceUUID, 100, "bold text")
	env.DataMessage.TextStyles = []signal.TextStyle{{Style: "BOLD", Start: 0, Length: 4}}
	env.DataMessage.Mentions = []signal.Mention{{UUID: bobUUID, Start: 5, Length: 1}}
	apply(s, env, ownUUID)
	edit := func(ts int64, text string) {
		apply(s, signal.Envelope{SourceUUID: aliceUUID, Timestamp: ts, EditMessage: &signal.EditMessage{
			TargetSentTimestamp: 100, DataMessage: &signal.DataMessage{Timestamp: ts, Message: text},
		}}, ownUUID)
	}
	edit(300, "newest")
	edit(200, "late")
	m := s.MessagesFor(aliceUUID)[0]
	if m.Text != "newest" || m.TextStyles != nil || m.Mentions != nil || len(m.EditTimestamps) != 1 {
		t.Fatalf("edit: %+v", m)
	}
}

func TestApplyReceiptAndSyncRead(t *testing.T) {
	s, _ := New("")
	apply(s, signal.Envelope{SourceUUID: ownUUID, Timestamp: 400, SyncMessage: &signal.SyncMessage{
		SentMessage: &signal.SentMessage{DestinationUUID: aliceUUID, DataMessage: signal.DataMessage{Timestamp: 400, Message: "mine"}},
	}}, ownUUID)
	receipt := func(isDelivery, isRead bool) signal.Envelope {
		return signal.Envelope{SourceUUID: aliceUUID, Timestamp: 500, Receipt: &signal.Receipt{
			IsDelivery: isDelivery, IsRead: isRead, Timestamps: []int64{400},
		}}
	}
	res, _ := apply(s, receipt(true, false), ownUUID)
	if !res.Changed || s.MessagesFor(aliceUUID)[0].Status != "delivered" {
		t.Fatalf("delivery receipt: %+v", res)
	}
	res, _ = apply(s, receipt(false, true), ownUUID)
	if !res.Changed || s.MessagesFor(aliceUUID)[0].Status != "read" {
		t.Fatalf("read receipt: %+v", res)
	}
	res, _ = apply(s, receipt(true, false), ownUUID)
	if res.Changed || s.MessagesFor(aliceUUID)[0].Status != "read" {
		t.Fatal("status must never go backwards")
	}
	// Sync read clears unread for the sender's chat.
	apply(s, incomingDM(aliceUUID, 600, "incoming"), ownUUID)
	if convs := s.Conversations(); len(convs) != 1 || convs[0].Unread != 1 {
		t.Fatalf("expected 1 unread: %+v", convs)
	}
	res, _ = apply(s, signal.Envelope{SourceUUID: ownUUID, Timestamp: 700, SyncMessage: &signal.SyncMessage{
		ReadMessages: []signal.SyncRead{{SenderUUID: aliceUUID, Timestamp: 600}},
	}}, ownUUID)
	if !res.Changed || s.Conversations()[0].Unread != 0 {
		t.Fatalf("sync read should clear unread: %+v", res)
	}
}
