package store

import (
	"fmt"

	"github.com/AbuDhabi/signal-local-web/internal/signal"
)

// ApplyResult reports what applying one envelope did.
type ApplyResult struct {
	Chats []string // the chats that changed
	// New is the message from someone else that was added, if any.
	New *signal.Message
	// Reload means that contacts or groups changed.
	Reload bool
}

func (r *ApplyResult) changed(chatID string) {
	for _, c := range r.Chats {
		if c == chatID {
			return
		}
	}
	r.Chats = append(r.Chats, chatID)
}

// ApplyEvent is the single place that turns an incoming envelope into
// store changes (roadmap 2.4). It is idempotent: replayed envelopes
// (reconnect replays) add nothing twice. Unknown targets (edits,
// reactions, deletes, receipts for messages we do not have) are
// ignored. The event id is saved together with what the event changed;
// now is the current time in milliseconds.
func (s *Store) ApplyEvent(id string, env signal.Envelope, ownUUID string, now int64) (ApplyResult, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	a := applier{Store: s, env: env, now: now}
	author := envelopeAuthor(env)
	switch {
	case env.DataMessage != nil:
		a.dataMessage(env.DataMessage, author, signal.ChatIDForEnvelope(env), "incoming")
	case env.EditMessage != nil:
		a.edit(env.EditMessage, author)
	case env.SyncMessage != nil:
		if ownUUID != "" {
			author = ownUUID
		}
		a.syncMessage(env.SyncMessage, author)
	case env.Receipt != nil:
		a.receipt(env.Receipt)
	case env.CallMessage != nil && env.CallMessage.Offer != nil && author != "":
		// The other steps of the same call (connection updates,
		// hang-up) are not messages of their own.
		text := "Voice call"
		if env.CallMessage.Offer.Type == "VIDEO_CALL" {
			text = "Video call"
		}
		a.add(signal.Message{
			ID: signal.MessageID(author, env.Timestamp), ChatID: author, Author: author, Timestamp: env.Timestamp,
			Text: text, Kind: signal.KindCall, Direction: "incoming", Status: "received",
		})
	}
	// Typing and other kinds are not stored.
	if id != "" {
		s.lastEventID = id
	}
	if len(a.result.Chats) == 0 {
		return a.result, nil // the id goes along with the next change
	}
	err := s.persistLocked()
	s.removeFilesLocked(a.old...)
	return a.result, err
}

// envelopeAuthor is the envelope's source identity: UUID first,
// then number, then legacy source.
func envelopeAuthor(env signal.Envelope) string {
	return firstOf(env.SourceUUID, env.SourceNumber, env.Source)
}

func firstOf(ids ...string) string {
	for _, id := range ids {
		if id != "" {
			return id
		}
	}
	return ""
}

// applier applies one envelope while the store is locked.
type applier struct {
	*Store
	env    signal.Envelope
	now    int64
	result ApplyResult
	old    []signal.Message // previous versions, for removing their files
}

// change runs f on the message of author with that timestamp (of any
// version), if there is one. f returns whether it changed anything.
func (a *applier) change(author string, timestamp int64, f func(m *signal.Message) bool) {
	i, ok := a.lookupLocked(author, timestamp)
	if !ok {
		return
	}
	m := a.messages[i]
	if !f(&m) {
		return
	}
	a.old = append(a.old, a.messages[i])
	a.messages[i] = m
	a.result.changed(m.ChatID)
}

func (a *applier) add(m signal.Message) {
	if !a.addLocked(m) {
		return
	}
	a.result.changed(m.ChatID)
	if m.Direction == "incoming" && m.Kind != signal.KindInfo {
		a.result.New = &m
	}
}

func (a *applier) syncMessage(sm *signal.SyncMessage, author string) {
	if sm.Type == "CONTACTS_SYNC" || sm.Type == "GROUPS_SYNC" || sm.BlockedNumbers != nil || sm.BlockedGroupIDs != nil {
		a.result.Reload = true
	}
	if sent := sm.SentMessage; sent != nil && author != "" {
		if sent.EditMessage != nil {
			a.edit(sent.EditMessage, author)
		} else {
			chatID := firstOf(sent.DestinationUUID, sent.DestinationNumber, sent.Destination)
			if sent.GroupInfo != nil && sent.GroupInfo.GroupID != "" {
				chatID = signal.GroupChatID(sent.GroupInfo.GroupID)
			}
			a.dataMessage(&sent.DataMessage, author, chatID, "outgoing")
		}
	}
	// readMessages names the author of each message, which is not the
	// chat when it was in a group: find the message and use its chat.
	readAt := a.env.Timestamp
	if readAt <= 0 || readAt > a.now {
		readAt = a.now
	}
	for _, read := range sm.ReadMessages {
		i, ok := a.lookupLocked(firstOf(read.SenderUUID, read.SenderNumber, read.Sender), read.Timestamp)
		if !ok {
			continue
		}
		if m := a.messages[i]; a.markReadLocked(m.ChatID, m.Timestamp, readAt) {
			a.result.changed(m.ChatID)
		}
	}
}

// dataMessage stores a data message, or applies its reaction or
// deletion to the target message.
func (a *applier) dataMessage(dm *signal.DataMessage, author, chatID, direction string) {
	if author == "" || chatID == "" {
		return
	}
	groupUpdate := dm.GroupInfo != nil && dm.GroupInfo.Type == "UPDATE"
	if groupUpdate {
		a.result.Reload = true
	}
	switch {
	case dm.Reaction != nil:
		r := dm.Reaction
		emoji := r.Emoji
		if r.IsRemove {
			emoji = ""
		}
		a.change(firstOf(r.TargetAuthorUUID, r.TargetAuthorNumber, r.TargetAuthor), r.TargetSentTimestamp, func(m *signal.Message) bool {
			had := ""
			for _, e := range m.Reactions {
				if e.Author == author {
					had = e.Emoji
				}
			}
			if m.Deleted || had == emoji {
				return false
			}
			m.Reactions = WithReaction(m.Reactions, author, emoji)
			return true
		})
		return
	case dm.AdminDelete != nil:
		// A group admin deletes someone else's message: look up
		// by the target's author, not the envelope's author.
		d := dm.AdminDelete
		ts := d.TargetTimestamp
		if ts == 0 {
			ts = d.TargetSentTimestamp
		}
		a.change(firstOf(d.TargetAuthorUUID, d.TargetAuthorNumber, d.TargetAuthor), ts, Scrub)
		return
	case dm.RemoteDelete != nil:
		// Only the message's author can delete it: looking it up
		// by the envelope's author enforces that.
		a.change(author, dm.RemoteDelete.TargetTimestamp, Scrub)
		return
	case dm.PollVote != nil || dm.PollTerminate != nil || dm.PinMessage != nil || dm.UnpinMessage != nil:
		// Votes, termination, and pins act on an existing
		// message; they are not new bubbles.
		return
	}

	m := signal.Message{
		ID:               signal.MessageID(author, dm.Timestamp),
		ChatID:           chatID,
		Author:           author,
		Text:             dm.Message,
		Sticker:          dm.Sticker,
		Timestamp:        dm.Timestamp,
		Direction:        direction,
		Status:           "received",
		Quote:            dm.Quote,
		Attachments:      dm.Attachments,
		ExpiresInSeconds: dm.ExpiresInSeconds,
		ViewOnce:         dm.ViewOnce,
		Mentions:         dm.Mentions,
		TextStyles:       dm.TextStyles,
	}
	if direction == "outgoing" {
		m.Status = "sent"
	}
	// Placeholders for content we cannot render (roadmap 4.11).
	placeholder := ""
	switch {
	case dm.IsExpirationUpdate:
		a.setTimer(chatID, dm.ExpiresInSeconds)
		a.add(TimerLine(m, dm.ExpiresInSeconds))
		return
	case dm.GroupCallUpdate != nil:
		// One call sends several updates; show it once.
		if dm.GroupCallUpdate.EraID != "" {
			m.ID = "groupcall:" + dm.GroupCallUpdate.EraID
			m.Kind, m.Text, m.ExpiresInSeconds = signal.KindCall, "Group call", 0
			a.add(m)
		}
		return
	case dm.ViewOnce:
		placeholder = "View-once message"
		m.Attachments = nil
	case dm.Sticker != nil:
		placeholder = "Sticker"
	case len(dm.Contacts) > 0:
		placeholder = "Shared contact"
	case dm.PollCreate != nil:
		placeholder = "Poll"
		if dm.PollCreate.Question != "" {
			placeholder = "Poll: " + dm.PollCreate.Question
		}
	case dm.Payment != nil:
		placeholder = "Payment"
	}
	if m.Text == "" {
		m.Text = placeholder
	}
	if m.Text == "" && len(m.Attachments) == 0 && m.Quote == nil {
		return
	}
	// signal-cli takes the timer over from every message; our copy of
	// the contact or group is out of date when it differs.
	a.setTimer(chatID, dm.ExpiresInSeconds)
	if m.ExpiresInSeconds > 0 {
		if direction == "outgoing" {
			m.ExpireStart = m.Timestamp
		} else if m.Timestamp <= a.chats[chatID].LastRead {
			m.ExpireStart = a.now // read already
		}
	}
	a.add(m)
}

// setTimer remembers a chat's disappearing-messages setting and asks
// for a reload of contacts and groups when it changed.
func (a *applier) setTimer(chatID string, seconds int) {
	state := a.chats[chatID]
	if state.ExpiresInSeconds == seconds {
		return
	}
	state.ChatID = chatID
	state.ExpiresInSeconds = seconds
	a.chats[chatID] = state
	a.result.Reload = true
}

// TimerLine turns m into the line that says that the
// disappearing-messages setting was changed.
func TimerLine(m signal.Message, seconds int) signal.Message {
	m.Kind = signal.KindInfo
	m.ExpiresInSeconds = 0
	m.Text = "Disappearing messages turned off"
	if seconds > 0 {
		m.Text = "Disappearing messages set to " + durationText(seconds)
	}
	return m
}

func durationText(seconds int) string {
	for _, unit := range []struct {
		seconds int
		name    string
	}{{7 * 24 * 3600, "week"}, {24 * 3600, "day"}, {3600, "hour"}, {60, "minute"}, {1, "second"}} {
		if n := seconds / unit.seconds; seconds%unit.seconds == 0 {
			if n == 1 {
				return "1 " + unit.name
			}
			return fmt.Sprintf("%d %ss", n, unit.name)
		}
	}
	return ""
}

// edit replaces the target message's content with the edit's and
// records the edit's timestamp. An edit older than the version we have
// is ignored.
func (a *applier) edit(edit *signal.EditMessage, author string) {
	dm := edit.DataMessage
	if dm == nil {
		return
	}
	a.change(author, edit.TargetSentTimestamp, func(m *signal.Message) bool {
		if m.Deleted || dm.Timestamp <= LatestVersion(*m) {
			return false
		}
		SetText(m, dm.Message, dm.Timestamp)
		m.Mentions, m.TextStyles = dm.Mentions, dm.TextStyles
		if len(dm.Attachments) > 0 {
			m.Attachments = dm.Attachments
		}
		if dm.Quote != nil {
			m.Quote = dm.Quote
		}
		return true
	})
}

// SetText makes text the message's newest version. The old mentions
// and styles belong to the old words, so they go.
func SetText(m *signal.Message, text string, timestamp int64) {
	m.Text = text
	m.Mentions, m.TextStyles = nil, nil
	m.EditTimestamps = append(m.EditTimestamps[:len(m.EditTimestamps):len(m.EditTimestamps)], timestamp)
}

// receipt advances our messages' status (never backwards).
func (a *applier) receipt(receipt *signal.Receipt) {
	want := ""
	switch {
	case receipt.IsRead || receipt.IsViewed:
		want = "read"
	case receipt.IsDelivery:
		want = "delivered"
	default:
		return
	}
	for _, ts := range receipt.Timestamps {
		for i := range a.messages {
			m := &a.messages[i]
			if m.Direction == "outgoing" && hasVersion(*m, ts) && advance(m, want) {
				a.result.changed(m.ChatID)
			}
		}
	}
}
