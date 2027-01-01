package store

import (
	"github.com/AbuDhabi/signal-local-web/internal/signal"
)

// ApplyResult reports what applying one envelope changed. The
// web layer uses ReloadContacts / ReloadGroups to refresh
// contacts and groups (roadmap 2.5).
type ApplyResult struct {
	Changed        bool
	ChatID         string
	ReloadContacts bool
	ReloadGroups   bool
}

// ApplyEnvelope is the single place that turns an incoming
// envelope into store changes (roadmap 2.4). It is idempotent:
// replayed envelopes (reconnect replays) add nothing twice.
// Unknown targets (edits, reactions, deletes, receipts for
// messages we do not have) are ignored.
func (s *Store) ApplyEnvelope(env signal.Envelope, ownUUID string) (ApplyResult, error) {
	var result ApplyResult
	switch {
	case env.DataMessage != nil:
		author := envelopeAuthor(env)
		if author == "" {
			return result, nil
		}
		result.ChatID = signal.ChatIDForEnvelope(env)
		changed, err := s.applyDataMessage(env.DataMessage, author, result.ChatID, "incoming")
		result.Changed = changed
		return result, err
	case env.EditMessage != nil:
		author := envelopeAuthor(env)
		if author == "" {
			return result, nil
		}
		changed, err := s.applyEdit(env.EditMessage, author)
		result.Changed = changed
		return result, err
	case env.SyncMessage != nil:
		var firstErr error
		sm := env.SyncMessage
		if sm.Type == "CONTACTS_SYNC" {
			result.ReloadContacts = true
		}
		if sm.Type == "GROUPS_SYNC" {
			result.ReloadGroups = true
		}
		if sm.SentMessage != nil {
			author := ownUUID
			if author == "" {
				author = envelopeAuthor(env)
			}
			if author != "" {
				if sm.SentMessage.EditMessage != nil {
					changed, err := s.applyEdit(sm.SentMessage.EditMessage, author)
					result.Changed = result.Changed || changed
					if err != nil && firstErr == nil {
						firstErr = err
					}
				} else {
					chatID := sm.SentMessage.DestinationUUID
					if chatID == "" {
						chatID = sm.SentMessage.DestinationNumber
					}
					if chatID == "" {
						chatID = sm.SentMessage.Destination
					}
					if sm.SentMessage.GroupInfo != nil && sm.SentMessage.GroupInfo.GroupID != "" {
						chatID = signal.GroupChatID(sm.SentMessage.GroupInfo.GroupID)
					}
					result.ChatID = chatID
					changed, err := s.applyDataMessage(&sm.SentMessage.DataMessage, author, chatID, "outgoing")
					result.Changed = result.Changed || changed
					if err != nil && firstErr == nil {
						firstErr = err
					}
				}
			}
		}
		for _, read := range sm.ReadMessages {
			chatID := read.SenderUUID
			if chatID == "" {
				chatID = read.SenderNumber
			}
			if chatID == "" {
				chatID = read.Sender
			}
			if chatID == "" {
				continue
			}
			if s.GetChatState(chatID).LastRead < read.Timestamp {
				if err := s.MarkRead(chatID, read.Timestamp); err != nil && firstErr == nil {
					firstErr = err
				}
				result.Changed = true
				result.ChatID = chatID
			}
		}
		return result, firstErr
	case env.Receipt != nil:
		changed, err := s.applyReceipt(env.Receipt)
		result.Changed = changed
		return result, err
	case len(env.CallMessage) > 0:
		// Calls are not handled: store a placeholder so the
		// message is never dropped silently (roadmap 4.11).
		author := envelopeAuthor(env)
		if author == "" {
			return result, nil
		}
		result.ChatID = author
		added, err := s.Add([]signal.Message{
			{ID: signal.MessageID(author, env.Timestamp), ChatID: author, Author: author,
				Text: "Call", Timestamp: env.Timestamp, Direction: "incoming", Status: "received"},
		})
		result.Changed = added > 0
		return result, err
	}
	// Typing and other kinds are not stored.
	return result, nil
}

// envelopeAuthor is the envelope's source identity: UUID first,
// then number, then legacy source.
func envelopeAuthor(env signal.Envelope) string {
	if env.SourceUUID != "" {
		return env.SourceUUID
	}
	if env.SourceNumber != "" {
		return env.SourceNumber
	}
	return env.Source
}

// applyDataMessage stores a data message, or applies its
// reaction / remote delete to the target message.
func (s *Store) applyDataMessage(dm *signal.DataMessage, author, chatID, direction string) (bool, error) {
	if dm == nil {
		return false, nil
	}
	if dm.Reaction != nil {
		targetAuthor := dm.Reaction.TargetAuthorUUID
		if targetAuthor == "" {
			targetAuthor = dm.Reaction.TargetAuthorNumber
		}
		if targetAuthor == "" {
			targetAuthor = dm.Reaction.TargetAuthor
		}
		target, ok := s.Lookup(targetAuthor, dm.Reaction.TargetSentTimestamp)
		if !ok {
			return false, nil
		}
		if dm.Reaction.IsRemove {
			kept := make([]signal.ReactionEntry, 0, len(target.Reactions))
			for _, r := range target.Reactions {
				if r.Author != author {
					kept = append(kept, r)
				}
			}
			if len(kept) == len(target.Reactions) {
				return false, nil
			}
			target.Reactions = kept
		} else {
			kept := make([]signal.ReactionEntry, 0, len(target.Reactions)+1)
			for _, r := range target.Reactions {
				if r.Author != author {
					kept = append(kept, r)
				}
			}
			kept = append(kept, signal.ReactionEntry{Author: author, Emoji: dm.Reaction.Emoji})
			target.Reactions = kept
		}
		return true, s.Update(target)
	}
	if dm.AdminDelete != nil {
		// A group admin deletes someone else's message: look up
		// by the target's author, not the envelope's author.
		targetAuthor := dm.AdminDelete.TargetAuthorUUID
		if targetAuthor == "" {
			targetAuthor = dm.AdminDelete.TargetAuthorNumber
		}
		if targetAuthor == "" {
			targetAuthor = dm.AdminDelete.TargetAuthor
		}
		ts := dm.AdminDelete.TargetTimestamp
		if ts == 0 {
			ts = dm.AdminDelete.TargetSentTimestamp
		}
		target, ok := s.Lookup(targetAuthor, ts)
		if !ok || target.Deleted {
			return false, nil
		}
		target.Deleted = true
		return true, s.Update(target)
	}
	if dm.PollVote != nil || dm.PollTerminate != nil || dm.PinMessage != nil || dm.UnpinMessage != nil {
		// Votes, termination, and pins act on an existing
		// message; they are not new bubbles.
		return false, nil
	}
	if dm.RemoteDelete != nil {
		// Only the message's author can delete it: Lookup by
		// the envelope's author enforces that.
		target, ok := s.Lookup(author, dm.RemoteDelete.TargetTimestamp)
		if !ok || target.Deleted {
			return false, nil
		}
		target.Deleted = true
		return true, s.Update(target)
	}
	if dm.IsExpirationUpdate {
		// Disappearing-messages setting change for this chat
		// (roadmap 4.9): record it; messages carry their own
		// expiresInSeconds and are purged from their read/send time.
		state := s.GetChatState(chatID)
		if state.ExpiresInSeconds == dm.ExpiresInSeconds {
			return false, nil
		}
		state.ExpiresInSeconds = dm.ExpiresInSeconds
		return true, s.SetChatState(chatID, state)
	}
	if dm.GroupInfo != nil && dm.GroupInfo.Type == "UPDATE" && dm.Message == "" && len(dm.Attachments) == 0 {
		return false, nil
	}
	if dm.Message == "" && len(dm.Attachments) == 0 && dm.Sticker == nil && dm.Quote == nil && len(dm.Contacts) == 0 && dm.PollCreate == nil && dm.Payment == nil {
		return false, nil
	}
	// Placeholders for content we cannot render (roadmap 4.11):
	// stickers, shared contacts, view-once media, polls, payments.
	text := dm.Message
	if text == "" && dm.Sticker != nil {
		text = "Sticker"
	}
	if text == "" && len(dm.Contacts) > 0 {
		text = "Shared contact"
	}
	if text == "" && dm.ViewOnce {
		text = "View-once message"
	}
	if text == "" && dm.PollCreate != nil {
		text = "Poll"
		if dm.PollCreate.Question != "" {
			text = "Poll: " + dm.PollCreate.Question
		}
	}
	if text == "" && dm.Payment != nil {
		text = "Payment"
	}
	m := signal.Message{
		ID:               signal.MessageID(author, dm.Timestamp),
		ChatID:           chatID,
		Author:           author,
		Text:             text,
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
	added, err := s.Add([]signal.Message{m})
	return added > 0, err
}

// applyEdit replaces the target message's text with the edit's
// data message and records the edit's timestamp.
func (s *Store) applyEdit(edit *signal.EditMessage, author string) (bool, error) {
	if edit == nil || edit.DataMessage == nil {
		return false, nil
	}
	target, ok := s.Lookup(author, edit.TargetSentTimestamp)
	if !ok {
		return false, nil
	}
	target.Text = edit.DataMessage.Message
	if len(edit.DataMessage.Attachments) > 0 {
		target.Attachments = edit.DataMessage.Attachments
	}
	if edit.DataMessage.Quote != nil {
		target.Quote = edit.DataMessage.Quote
	}
	for _, et := range target.EditTimestamps {
		if et == edit.DataMessage.Timestamp {
			return false, nil
		}
	}
	target.EditTimestamps = append(target.EditTimestamps, edit.DataMessage.Timestamp)
	return true, s.Update(target)
}

// applyReceipt advances outgoing messages' status (never
// backwards) from a receipt's timestamps.
func (s *Store) applyReceipt(receipt *signal.Receipt) (bool, error) {
	if receipt == nil {
		return false, nil
	}
	var want string
	switch {
	case receipt.IsRead || receipt.IsViewed:
		want = "read"
	case receipt.IsDelivery:
		want = "delivered"
	default:
		return false, nil
	}
	changed := false
	var firstErr error
	for _, ts := range receipt.Timestamps {
		target, ok := s.lookupOutgoing(ts)
		if !ok || statusRank(target.Status) >= statusRank(want) {
			continue
		}
		target.Status = want
		if err := s.Update(target); err != nil && firstErr == nil {
			firstErr = err
		}
		changed = true
	}
	return changed, firstErr
}

// lookupOutgoing finds an outgoing message by timestamp (original
// or edit timestamp), without needing the author's UUID.
func (s *Store) lookupOutgoing(timestamp int64) (signal.Message, bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	for _, m := range s.messages {
		if m.Direction != "outgoing" {
			continue
		}
		if m.Timestamp == timestamp {
			return m, true
		}
		for _, et := range m.EditTimestamps {
			if et == timestamp {
				return m, true
			}
		}
	}
	return signal.Message{}, false
}

func statusRank(status string) int {
	switch status {
	case "failed":
		return 0
	case "sending":
		return 1
	case "sent":
		return 2
	case "delivered":
		return 3
	case "read":
		return 4
	default:
		return 0
	}
}
