package signal

import (
	"encoding/json"
	"strings"
)

// Typed views of the daemon's /api/v1/events envelopes, checked
// against signal-cli 0.14.11's JsonMessageEnvelope and friends
// (../signal-cli/src/main/java/org/asamk/signal/json/). Unknown
// fields and unknown kinds are ignored: decoding never fails on
// an envelope kind we do not handle.

// Envelope is one event from the daemon's SSE feed.
type Envelope struct {
	Source       string `json:"source,omitempty"`
	SourceNumber string `json:"sourceNumber,omitempty"`
	SourceUUID   string `json:"sourceUuid,omitempty"`
	SourceName   string `json:"sourceName,omitempty"`
	Timestamp    int64  `json:"timestamp"`

	DataMessage *DataMessage `json:"dataMessage,omitempty"`
	EditMessage *EditMessage `json:"editMessage,omitempty"`
	SyncMessage *SyncMessage `json:"syncMessage,omitempty"`
	Receipt     *Receipt     `json:"receiptMessage,omitempty"`
	Typing      *Typing      `json:"typingMessage,omitempty"`
	CallMessage *CallMessage `json:"callMessage,omitempty"`
	// storyMessage is not handled; kept as raw so it is never mistaken
	// for another kind.
	StoryMessage json.RawMessage `json:"storyMessage,omitempty"`
}

// CallMessage is one step of a call. A call arrives as several of these
// (offer, connection updates, hang-up); only the offer starts one.
type CallMessage struct {
	Offer *CallOffer `json:"offerMessage,omitempty"`
}

// CallOffer starts a call; Type is "AUDIO_CALL" or "VIDEO_CALL".
type CallOffer struct {
	Type string `json:"type"`
}

// GroupCallUpdate reports a group call; all updates of one call carry
// the same EraID.
type GroupCallUpdate struct {
	EraID string `json:"eraId"`
}

// DataMessage is a message, reaction, remote delete or other
// payload from another device/user. The same shape is used for
// the dataMessage inside editMessage and (unwrapped) inside
// syncMessage.sentMessage.
type DataMessage struct {
	Timestamp          int64            `json:"timestamp"`
	Message            string           `json:"message"`
	ExpiresInSeconds   int              `json:"expiresInSeconds"`
	IsExpirationUpdate bool             `json:"isExpirationUpdate,omitempty"`
	ViewOnce           bool             `json:"viewOnce,omitempty"`
	GroupCallUpdate    *GroupCallUpdate `json:"groupCallUpdate,omitempty"`
	Reaction           *Reaction        `json:"reaction,omitempty"`
	Quote              *Quote           `json:"quote,omitempty"`
	Attachments        []Attachment     `json:"attachments,omitempty"`
	Mentions           []Mention        `json:"mentions,omitempty"`
	TextStyles         []TextStyle      `json:"textStyles,omitempty"`
	Previews           []Preview        `json:"previews,omitempty"`
	Sticker            *Sticker         `json:"sticker,omitempty"`
	RemoteDelete       *RemoteDelete    `json:"remoteDelete,omitempty"`
	GroupInfo          *GroupInfo       `json:"groupInfo,omitempty"`
	Contacts           []SharedContact  `json:"contacts,omitempty"`
	Payment            *Payment         `json:"payment,omitempty"`
	PollCreate         *PollCreate      `json:"pollCreate,omitempty"`
	PollVote           *PollVote        `json:"pollVote,omitempty"`
	PollTerminate      *PollTerminate   `json:"pollTerminate,omitempty"`
	PinMessage         *PinMessage      `json:"pinMessage,omitempty"`
	UnpinMessage       *UnpinMessage    `json:"unpinMessage,omitempty"`
	AdminDelete        *AdminDelete     `json:"adminDelete,omitempty"`
}

// EditMessage edits the message identified by TargetSentTimestamp
// (authored by the envelope's source) to DataMessage.
type EditMessage struct {
	TargetSentTimestamp int64        `json:"targetSentTimestamp"`
	DataMessage         *DataMessage `json:"dataMessage"`
}

// SyncMessage carries messages sent from another device, reads
// done on another device, and contact/group sync notifications.
type SyncMessage struct {
	SentMessage     *SentMessage `json:"sentMessage,omitempty"`
	ReadMessages    []SyncRead   `json:"readMessages,omitempty"`
	Type            string       `json:"type,omitempty"`
	BlockedNumbers  []string     `json:"blockedNumbers,omitempty"`
	BlockedGroupIDs []string     `json:"blockedGroupIds,omitempty"`
}

// SentMessage is a message sent from another device. signal-cli
// unwraps the DataMessage fields into this object (JsonSyncDataMessage
// with @JsonUnwrapped), so the data fields sit alongside the
// destination fields, and an edit arrives as a nested editMessage.
type SentMessage struct {
	DataMessage
	Destination       string       `json:"destination,omitempty"`
	DestinationNumber string       `json:"destinationNumber,omitempty"`
	DestinationUUID   string       `json:"destinationUuid,omitempty"`
	EditMessage       *EditMessage `json:"editMessage,omitempty"`
}

// SyncRead records that a message (timestamp, sender) was read on
// another device.
type SyncRead struct {
	Sender       string `json:"sender,omitempty"`
	SenderNumber string `json:"senderNumber,omitempty"`
	SenderUUID   string `json:"senderUuid,omitempty"`
	Timestamp    int64  `json:"timestamp"`
}

// Receipt reports delivery / read / viewed for messages authored
// by the local account, identified by timestamp.
type Receipt struct {
	When       int64   `json:"when"`
	IsDelivery bool    `json:"isDelivery"`
	IsRead     bool    `json:"isRead"`
	IsViewed   bool    `json:"isViewed"`
	Timestamps []int64 `json:"timestamps"`
}

// Typing reports a peer starting or stopping typing.
type Typing struct {
	Action    string `json:"action"`
	Timestamp int64  `json:"timestamp"`
	GroupID   string `json:"groupId,omitempty"`
}

// Reaction is a reaction to a message identified by
// TargetAuthorUUID + TargetSentTimestamp.
type Reaction struct {
	Emoji               string `json:"emoji"`
	TargetAuthor        string `json:"targetAuthor,omitempty"`
	TargetAuthorNumber  string `json:"targetAuthorNumber,omitempty"`
	TargetAuthorUUID    string `json:"targetAuthorUuid,omitempty"`
	TargetSentTimestamp int64  `json:"targetSentTimestamp"`
	IsRemove            bool   `json:"isRemove,omitempty"`
}

// Quote points at a message identified by AuthorUUID + ID.
type Quote struct {
	ID           int64       `json:"id"`
	Author       string      `json:"author,omitempty"`
	AuthorNumber string      `json:"authorNumber,omitempty"`
	AuthorUUID   string      `json:"authorUuid,omitempty"`
	Text         string      `json:"text,omitempty"`
	Mentions     []Mention   `json:"mentions,omitempty"`
	TextStyles   []TextStyle `json:"textStyles,omitempty"`
	// Attachments of the quoted message: content type and name only.
	Attachments []Attachment `json:"attachments,omitempty"`
	GroupID     string       `json:"groupId,omitempty"`
}

// Attachment is one attachment of a message.
type Attachment struct {
	ContentType     string `json:"contentType"`
	Filename        string `json:"filename,omitempty"`
	ID              string `json:"id,omitempty"`
	Size            *int64 `json:"size,omitempty"`
	Width           *int   `json:"width,omitempty"`
	Height          *int   `json:"height,omitempty"`
	Caption         string `json:"caption,omitempty"`
	UploadTimestamp *int64 `json:"uploadTimestamp,omitempty"`
	IsVoiceNote     bool   `json:"isVoiceNote,omitempty"`
	// LocalPath names our local copy of a file sent from here, inside
	// data_dir/attachments. Not a daemon field.
	LocalPath string `json:"local_path,omitempty"`
}

// GroupInfo describes a group message. Type is "DELIVER" or
// "UPDATE" (an update changes group details, not a chat message).
type GroupInfo struct {
	GroupID   string `json:"groupId"`
	GroupName string `json:"groupName,omitempty"`
	Revision  int    `json:"revision,omitempty"`
	Type      string `json:"type,omitempty"`
}

// Mention is a mention placeholder at UTF-16 offsets Start..Start+Length.
type Mention struct {
	Name   string `json:"name,omitempty"`
	Number string `json:"number,omitempty"`
	UUID   string `json:"uuid,omitempty"`
	Start  int    `json:"start"`
	Length int    `json:"length"`
}

// TextStyle is a formatting range at UTF-16 offsets Start..Start+Length.
type TextStyle struct {
	Style  string `json:"style"`
	Start  int    `json:"start"`
	Length int    `json:"length"`
}

// Preview is a link preview attached to a message.
type Preview struct {
	URL         string      `json:"url"`
	Title       string      `json:"title,omitempty"`
	Description string      `json:"description,omitempty"`
	Image       *Attachment `json:"image,omitempty"`
}

// Sticker is a sticker message (pack + sticker id).
type Sticker struct {
	PackID    string `json:"packId"`
	StickerID int    `json:"stickerId"`
}

// RemoteDelete deletes the message with TargetTimestamp.
type RemoteDelete struct {
	TargetTimestamp int64 `json:"targetTimestamp"`
	Timestamp       int64 `json:"timestamp,omitempty"`
}

// Payment is a payment note (receipt bytes are not decoded).
type Payment struct {
	Note    string `json:"note,omitempty"`
	Receipt string `json:"receipt,omitempty"`
}

// PollCreate creates a poll with a question and options.
type PollCreate struct {
	Question      string   `json:"question,omitempty"`
	AllowMultiple bool     `json:"allowMultiple,omitempty"`
	Options       []string `json:"options,omitempty"`
}

// PollVote is a vote on a poll message; it is an action on the
// poll, not a new message.
type PollVote struct {
	Author              string `json:"author,omitempty"`
	AuthorNumber        string `json:"authorNumber,omitempty"`
	AuthorUUID          string `json:"authorUuid,omitempty"`
	TargetSentTimestamp int64  `json:"targetSentTimestamp"`
	OptionIndexes       []int  `json:"optionIndexes,omitempty"`
	VoteCount           int    `json:"voteCount,omitempty"`
}

// PollTerminate ends a poll message.
type PollTerminate struct {
	TargetSentTimestamp int64 `json:"targetSentTimestamp"`
}

// PinMessage pins a message (metadata only; no bubble).
type PinMessage struct {
	TargetAuthorUUID    string `json:"targetAuthorUuid,omitempty"`
	TargetSentTimestamp int64  `json:"targetSentTimestamp"`
	PinDurationSeconds  int64  `json:"pinDurationSeconds,omitempty"`
}

// UnpinMessage unpins a message (metadata only; no bubble).
type UnpinMessage struct {
	TargetAuthorUUID    string `json:"targetAuthorUuid,omitempty"`
	TargetSentTimestamp int64  `json:"targetSentTimestamp"`
}

// AdminDelete deletes another member's message (group admin).
type AdminDelete struct {
	TargetAuthor        string `json:"targetAuthor,omitempty"`
	TargetAuthorNumber  string `json:"targetAuthorNumber,omitempty"`
	TargetAuthorUUID    string `json:"targetAuthorUuid,omitempty"`
	TargetTimestamp     int64  `json:"targetTimestamp,omitempty"`
	TargetSentTimestamp int64  `json:"targetSentTimestamp,omitempty"`
}

// SharedContact is a contact shared in a message; only the
// fields needed to recognise it are decoded.
type SharedContact struct {
	Name *struct {
		GivenName  string `json:"givenName,omitempty"`
		FamilyName string `json:"familyName,omitempty"`
	} `json:"name,omitempty"`
	Organization string `json:"organization,omitempty"`
}

// parseEnvelope decodes one daemon event's JSON. It accepts the
// normal {"account":…, "envelope":{…}} shape and a JSON-RPC
// notification wrapper (method/params). Unknown fields never
// cause an error; only a missing or malformed envelope is
// reported as not ok.
func parseEnvelope(lines []string) (Envelope, bool) {
	joined := strings.Join(lines, "\n")
	var raw map[string]json.RawMessage
	if err := json.Unmarshal([]byte(joined), &raw); err != nil {
		return Envelope{}, false
	}
	var envelopeRaw json.RawMessage
	if v, ok := raw["envelope"]; ok {
		envelopeRaw = v
	} else if params, ok := raw["params"]; ok {
		var p map[string]json.RawMessage
		if err := json.Unmarshal(params, &p); err == nil {
			envelopeRaw = p["envelope"]
		}
	}
	if len(envelopeRaw) == 0 {
		return Envelope{}, false
	}
	var env Envelope
	if err := json.Unmarshal(envelopeRaw, &env); err != nil {
		return Envelope{}, false
	}
	return env, true
}
