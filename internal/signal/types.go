package signal

import "fmt"

// Chat and message identity (roadmap 2.2):
//   - Chat id: the other person's UUID, or "group:<base64 group id>".
//     Your own UUID is "Note to Self".
//   - Message id: "<author uuid>:<timestamp>".
// Group ids contain '/' and '+', so chat ids go in query
// parameters or JSON, never in the URL path.

// Message is a stored message in one chat. Author is a UUID when
// known, falling back to the phone number. Status is "received"
// for incoming messages and "sending"/"sent"/"delivered"/"read"/
// "failed" for outgoing ones (never goes backwards).
type Message struct {
	ID        string `json:"id"`
	ChatID    string `json:"chat_id"`
	Author    string `json:"author"`
	Text      string `json:"text"`
	Timestamp int64  `json:"timestamp"`
	// Direction is "incoming" or "outgoing".
	Direction   string          `json:"direction"`
	Status      string          `json:"status,omitempty"`
	Quote       *Quote          `json:"quote,omitempty"`
	Attachments []Attachment    `json:"attachments,omitempty"`
	Reactions   []ReactionEntry `json:"reactions,omitempty"`
	// EditTimestamps lists every edit version's timestamp (the
	// message's original timestamp plus each edit's). Lookups by
	// timestamp match the original or any edit timestamp.
	EditTimestamps []int64 `json:"edit_timestamps,omitempty"`
	Deleted        bool    `json:"deleted,omitempty"`
	// Kind is empty for an ordinary message, KindInfo for a line about
	// the chat itself (never unread) and KindCall for a call.
	Kind             string `json:"kind,omitempty"`
	ExpiresInSeconds int    `json:"expires_in_seconds,omitempty"`
	// ExpireStart is when the disappearing-messages countdown started
	// (milliseconds): the send time for our own messages, the moment of
	// reading for others. 0 = not started. Never changed once set.
	ExpireStart int64 `json:"expire_start,omitempty"`
	ViewOnce    bool  `json:"view_once,omitempty"`
	// Mentions and TextStyles are UTF-16 ranges applied by the
	// frontend (roadmap 4.10).
	Mentions   []Mention   `json:"mentions,omitempty"`
	TextStyles []TextStyle `json:"text_styles,omitempty"`
	// Sticker, when present, renders as a "Sticker" placeholder
	// (roadmap 4.11).
	Sticker *Sticker `json:"sticker,omitempty"`
}

// Message kinds other than an ordinary message.
const (
	KindInfo = "info"
	KindCall = "call"
)

// ReactionEntry is one active reaction on a stored message.
type ReactionEntry struct {
	Author string `json:"author"`
	Emoji  string `json:"emoji"`
}

// Conversation summarizes one chat, most recent activity first.
// Name and Type are enriched by the web layer from contacts/groups
// (roadmap 2.5), LastText is made ready to show there too; the store
// derives the rest from messages.
type Conversation struct {
	ChatID   string `json:"chat_id"`
	Name     string `json:"name,omitempty"`
	Type     string `json:"type,omitempty"` // "direct", "group" or "self"
	LastText string `json:"last_text,omitempty"`
	LastAt   int64  `json:"last_at"`
	Count    int    `json:"count"`
	Unread   int    `json:"unread,omitempty"`
	Pinned   bool   `json:"pinned,omitempty"`
	Muted    bool   `json:"muted,omitempty"`
	Archived bool   `json:"archived,omitempty"`
	Blocked  bool   `json:"blocked,omitempty"`
	// Last is the newest message, for building LastText.
	Last Message `json:"-"`
}

// Device mirrors the daemon JSON-RPC `listDevices` result
// (JsonDevice in signal-cli: id, name, createdTimestamp, lastSeenTimestamp).
type Device struct {
	ID       int64  `json:"id"`
	Name     string `json:"name,omitempty"`
	Created  int64  `json:"createdTimestamp,omitempty"`
	LastSeen int64  `json:"lastSeenTimestamp,omitempty"`
}

// UserStatus is one entry of the daemon's `getUserStatus` result, which
// is a list. UUID is empty (null) when the number is not on Signal.
type UserStatus struct {
	Recipient    string `json:"recipient,omitempty"`
	Number       string `json:"number,omitempty"`
	UUID         string `json:"uuid"`
	IsRegistered bool   `json:"isRegistered"`
}

// MessageID identifies a message by its author's UUID and timestamp.
func MessageID(author string, timestamp int64) string {
	return fmt.Sprintf("%s:%d", author, timestamp)
}

// GroupChatID returns the chat id for a group.
func GroupChatID(groupID string) string {
	return "group:" + groupID
}

// IsGroupChat reports whether a chat id names a group.
func IsGroupChat(chatID string) bool {
	return len(chatID) > len("group:") && chatID[:len("group:")] == "group:"
}

// ChatIDFor returns the chat id for a message: a group when the
// message carries a group id, otherwise the author's identity
// (UUID, falling back to the phone number).
func ChatIDFor(author, groupID string) string {
	if groupID != "" {
		return GroupChatID(groupID)
	}
	return author
}

// ChatIDForEnvelope returns the chat id for an incoming envelope:
// a group when the data message has group info, otherwise the
// envelope's source UUID (falling back to its number, then its
// legacy source).
func ChatIDForEnvelope(env Envelope) string {
	author := env.SourceUUID
	if author == "" {
		author = env.SourceNumber
	}
	if author == "" {
		author = env.Source
	}
	if env.DataMessage != nil && env.DataMessage.GroupInfo != nil {
		return ChatIDFor(author, env.DataMessage.GroupInfo.GroupID)
	}
	return author
}
