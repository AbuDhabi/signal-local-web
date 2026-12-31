package signal

// Message is a normalized view of a Signal message, regardless of whether
// it came from the daemon's /api/v1/events feed (incoming) or from a
// local send. Timestamp is milliseconds since epoch.
type Message struct {
	ID        string `json:"id,omitempty"`
	Sender    string `json:"sender"`
	Recipient string `json:"recipient"`
	Text      string `json:"text"`
	Timestamp int64  `json:"timestamp"`
	// Direction is "incoming" or "outgoing".
	Direction string `json:"direction"`
}

// Conversation summarizes one peer (one other party).
type Conversation struct {
	Peer       string `json:"peer"`
	LastText   string `json:"last_text,omitempty"`
	LastAt     int64  `json:"last_at"`
	Count      int    `json:"count"`
	Unread     int    `json:"unread,omitempty"`
}

// Device mirrors the daemon JSON-RPC `listDevices` result
// (JsonDevice in signal-cli: id, name, createdTimestamp, lastSeenTimestamp).
type Device struct {
	ID            int64  `json:"id"`
	Name          string `json:"name,omitempty"`
	Created       int64  `json:"createdTimestamp,omitempty"`
	LastSeen      int64  `json:"lastSeenTimestamp,omitempty"`
}
