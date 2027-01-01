package web

import (
	"log"
	"net/http"
	"sort"
	"strings"
	"time"
	"unicode/utf16"

	"github.com/AbuDhabi/signal-local-web/internal/signal"
	"github.com/AbuDhabi/signal-local-web/internal/store"
)

// maxTextBytes is the longest message text accepted.
const maxTextBytes = 64 << 10

// handleMessages returns part of a chat: the last messages (limit,
// default 100), optionally only those before a timestamp, or everything
// from a timestamp on.
func (s *Server) handleMessages(w http.ResponseWriter, r *http.Request) {
	chatID := chatIDParam(w, r)
	if chatID == "" {
		return
	}
	window := store.Range{From: intParam(r, "from"), Before: intParam(r, "before"), Limit: int(intParam(r, "limit"))}
	if window.From == 0 {
		if window.Limit == 0 {
			window.Limit = 100
		} else if window.Limit > 500 {
			window.Limit = 500
		}
	}
	writeJSON(w, http.StatusOK, s.store.Messages(chatID, window))
}

// handleRead marks a chat read and sends the read receipts, one call
// per author. A failed receipt is only logged.
func (s *Server) handleRead(w http.ResponseWriter, r *http.Request) {
	var req struct {
		ChatID string `json:"chat_id"`
	}
	if !readJSON(w, r, &req) {
		return
	}
	if req.ChatID == "" {
		writeError(w, http.StatusBadRequest, "chat_id is required")
		return
	}
	unread, err := s.store.ReadChat(req.ChatID, time.Now().UnixMilli())
	logStoreError(err)
	if unread != nil {
		s.broadcast(broadcastEvent{Kind: "chat", ChatID: req.ChatID})
	}
	// Receipts go out over the network; the page need not wait for them.
	go func() {
		ctx, cancel := s.operation()
		defer cancel()
		for author, timestamps := range unread {
			if err := s.client.SendReceipt(ctx, author, timestamps, "read"); err != nil {
				log.Printf("send read receipt: %v", err)
			}
		}
	}()
	writeJSON(w, http.StatusOK, map[string]string{"status": "read"})
}

// handleTyping forwards an outgoing typing indicator to the daemon.
func (s *Server) handleTyping(w http.ResponseWriter, r *http.Request) {
	var req struct {
		ChatID string `json:"chat_id"`
		Stop   bool   `json:"stop"`
	}
	if !readJSON(w, r, &req) {
		return
	}
	if req.ChatID == "" {
		writeError(w, http.StatusBadRequest, "chat_id is required")
		return
	}
	if err := s.client.SendTyping(r.Context(), req.ChatID, req.Stop); err != nil {
		writeError(w, http.StatusBadGateway, err.Error())
		return
	}
	writeJSON(w, http.StatusOK, map[string]string{"status": "ok"})
}

// nextSendTimestamp picks the timestamp, and with it the id, of a new
// message: always higher than the one before, and in the past, because
// signal-cli refuses others.
func (s *Server) nextSendTimestamp() int64 {
	s.sendMu.Lock()
	defer s.sendMu.Unlock()
	ts := time.Now().UnixMilli() - 1
	if ts <= s.lastSendTimestamp {
		ts = s.lastSendTimestamp + 1
	}
	s.lastSendTimestamp = ts
	for time.Now().UnixMilli() <= ts {
		time.Sleep(time.Millisecond)
	}
	return ts
}

// handleSend stores a message as "sending", tells the page, and sends
// it. When that fails, the answer says "stored": the message is in the
// chat as "failed" and can be sent again from there.
func (s *Server) handleSend(w http.ResponseWriter, r *http.Request) {
	var req struct {
		ChatID      string   `json:"chat_id"`
		Text        string   `json:"text,omitempty"`
		Attachments []string `json:"attachments,omitempty"` // names returned by /api/upload
		QuoteID     string   `json:"quote_id,omitempty"`    // id of the message this replies to
	}
	if !readJSON(w, r, &req) {
		return
	}
	if req.ChatID == "" {
		writeError(w, http.StatusBadRequest, "chat_id is required")
		return
	}
	if len(req.Text) > maxTextBytes || (req.Text == "" && len(req.Attachments) == 0) {
		writeError(w, http.StatusBadRequest, "the text is empty or too long")
		return
	}
	msg := signal.Message{ChatID: req.ChatID, Author: s.ownID(), Text: req.Text, Direction: "outgoing", Status: "sending"}
	for _, name := range req.Attachments {
		att, err := s.uploadedFile(name)
		if err != nil {
			writeError(w, http.StatusBadRequest, "attachment: "+err.Error())
			return
		}
		msg.Attachments = append(msg.Attachments, att)
	}
	if req.QuoteID != "" {
		quoted, ok := s.store.GetByID(req.QuoteID)
		if !ok || quoted.ChatID != req.ChatID || quoted.Deleted {
			writeError(w, http.StatusBadRequest, "the message you reply to is gone")
			return
		}
		msg.Quote = quoteOf(quoted)
	}
	msg.Timestamp = s.nextSendTimestamp()
	msg.ID = signal.MessageID(msg.Author, msg.Timestamp)
	// signal-cli applies the same setting to what it sends.
	if msg.ExpiresInSeconds = s.chatTimer(req.ChatID); msg.ExpiresInSeconds > 0 {
		msg.ExpireStart = msg.Timestamp
	}
	_, err := s.store.Add([]signal.Message{msg})
	logStoreError(err)
	s.deliver(w, msg)
}

func quoteOf(m signal.Message) *signal.Quote {
	q := &signal.Quote{ID: m.Timestamp, Author: m.Author, Text: m.Text, Mentions: m.Mentions, TextStyles: m.TextStyles}
	if strings.HasPrefix(m.Author, "+") {
		q.AuthorNumber = m.Author
	} else {
		q.AuthorUUID = m.Author
	}
	for _, a := range m.Attachments {
		q.Attachments = append(q.Attachments, signal.Attachment{ContentType: a.ContentType, Filename: a.Filename})
	}
	return q
}

// handleRetry sends a failed message again: the same message with the
// same timestamp, so that nobody gets it twice if the first try did
// arrive after all.
func (s *Server) handleRetry(w http.ResponseWriter, r *http.Request) {
	var req struct {
		MessageID string `json:"message_id"`
	}
	if !readJSON(w, r, &req) {
		return
	}
	msg, changed, err := s.store.SetStatus(req.MessageID, "sending")
	logStoreError(err)
	if !changed {
		writeError(w, http.StatusConflict, "this message is not waiting to be sent again")
		return
	}
	s.deliver(w, msg)
}

// deliver sends a message that is stored as "sending", records the
// outcome and answers the request.
func (s *Server) deliver(w http.ResponseWriter, msg signal.Message) {
	s.broadcast(broadcastEvent{Kind: "chat", ChatID: msg.ChatID})
	ctx, cancel := s.operation()
	defer cancel()
	req, err := s.sendRequest(ctx, msg)
	if err == nil {
		req.Timestamp = msg.Timestamp
		_, err = s.client.SendMessage(ctx, msg.ChatID, req)
	}
	status := "sent"
	if err != nil {
		status = "failed"
		log.Printf("send: %v", err)
	}
	// By now it can have become "delivered", which then stays.
	_, _, storeErr := s.store.SetStatus(msg.ID, status)
	logStoreError(storeErr)
	s.broadcast(broadcastEvent{Kind: "chat", ChatID: msg.ChatID})
	if err != nil {
		writeJSON(w, http.StatusBadGateway, map[string]any{"error": err.Error(), "stored": true})
		return
	}
	writeJSON(w, http.StatusOK, map[string]string{"status": "sent", "message_id": msg.ID})
}

// ownMessage returns one of our own messages that did get sent, for
// changing it for everyone (possible for 24 hours). Otherwise it
// answers with an error.
func (s *Server) ownMessage(w http.ResponseWriter, id string) (signal.Message, bool) {
	m, ok := s.store.GetByID(id)
	problem := ""
	switch {
	case !ok || m.Direction != "outgoing" || m.Deleted || m.Kind != "":
		writeError(w, http.StatusNotFound, "own message not found")
		return m, false
	case m.Status == "sending" || m.Status == "failed":
		problem = "this message has not been sent"
	case time.Now().UnixMilli()-m.Timestamp > 24*60*60*1000:
		problem = "this message is older than 24 hours"
	default:
		return m, true
	}
	writeError(w, http.StatusBadRequest, problem)
	return m, false
}

// handleEdit changes the text of one of our own messages.
func (s *Server) handleEdit(w http.ResponseWriter, r *http.Request) {
	var req struct {
		MessageID string `json:"message_id"`
		Text      string `json:"text"`
	}
	if !readJSON(w, r, &req) {
		return
	}
	if req.Text == "" || len(req.Text) > maxTextBytes {
		writeError(w, http.StatusBadRequest, "the text is empty or too long")
		return
	}
	msg, ok := s.ownMessage(w, req.MessageID)
	if !ok {
		return
	}
	ctx, cancel := s.operation()
	defer cancel()
	// An edit replaces the whole message, so attachments and quote go
	// along again.
	edited := msg
	edited.Text = req.Text
	send, err := s.sendRequest(ctx, edited)
	var ts int64
	if err == nil {
		send.EditTimestamp = store.LatestVersion(msg)
		ts, err = s.client.SendMessage(ctx, msg.ChatID, send)
	}
	if err != nil {
		writeError(w, http.StatusBadGateway, err.Error())
		return
	}
	_, _, err = s.store.Modify(msg.ID, func(m *signal.Message) bool {
		if m.Deleted || ts <= store.LatestVersion(*m) {
			return false
		}
		store.SetText(m, req.Text, ts)
		return true
	})
	logStoreError(err)
	s.broadcast(broadcastEvent{Kind: "chat", ChatID: msg.ChatID})
	writeJSON(w, http.StatusOK, map[string]string{"status": "edited"})
}

// handleDelete deletes a message: for "everyone" (our own only) or just
// for "me" (any message, here only).
func (s *Server) handleDelete(w http.ResponseWriter, r *http.Request) {
	var req struct {
		MessageID string `json:"message_id"`
		Scope     string `json:"scope"`
	}
	if !readJSON(w, r, &req) {
		return
	}
	var msg signal.Message
	var ok bool
	var err error
	switch req.Scope {
	case "everyone":
		if msg, ok = s.ownMessage(w, req.MessageID); !ok {
			return
		}
		ctx, cancel := s.operation()
		defer cancel()
		if err := s.client.RemoteDelete(ctx, msg.ChatID, msg.Timestamp); err != nil {
			writeError(w, http.StatusBadGateway, err.Error())
			return
		}
		_, _, err = s.store.Modify(msg.ID, store.Scrub)
	case "me":
		if msg, ok = s.store.GetByID(req.MessageID); !ok {
			writeError(w, http.StatusNotFound, "message not found")
			return
		}
		_, err = s.store.Remove(msg.ID)
	default:
		writeError(w, http.StatusBadRequest, "scope must be everyone or me")
		return
	}
	logStoreError(err)
	s.broadcast(broadcastEvent{Kind: "chat", ChatID: msg.ChatID})
	writeJSON(w, http.StatusOK, map[string]string{"status": "deleted"})
}

// handleReact sets our reaction to a message; an empty emoji removes it.
func (s *Server) handleReact(w http.ResponseWriter, r *http.Request) {
	var req struct {
		MessageID string `json:"message_id"`
		Emoji     string `json:"emoji"`
	}
	if !readJSON(w, r, &req) {
		return
	}
	msg, ok := s.store.GetByID(req.MessageID)
	if !ok || msg.Deleted || msg.Kind != "" {
		writeError(w, http.StatusNotFound, "message not found")
		return
	}
	emoji := req.Emoji
	if emoji == "" {
		// signal-cli wants to know which one to remove.
		for _, entry := range msg.Reactions {
			if s.isOwn(entry.Author) {
				emoji = entry.Emoji
			}
		}
	}
	if emoji != "" { // else there is nothing to remove
		ctx, cancel := s.operation()
		defer cancel()
		if err := s.client.SendReaction(ctx, msg.ChatID, emoji, msg.Author, msg.Timestamp, req.Emoji == ""); err != nil {
			writeError(w, http.StatusBadGateway, err.Error())
			return
		}
	}
	_, _, err := s.store.Modify(msg.ID, func(m *signal.Message) bool {
		m.Reactions = store.WithReaction(m.Reactions, s.ownID(), req.Emoji)
		return !m.Deleted
	})
	logStoreError(err)
	s.broadcast(broadcastEvent{Kind: "chat", ChatID: msg.ChatID})
	writeJSON(w, http.StatusOK, map[string]string{"status": "ok"})
}

// plainText returns a message's text with names in place of mentions
// and, on request, without what is hidden as a spoiler. Mentions and
// styles count in UTF-16 units.
func (s *Server) plainText(text string, mentions []signal.Mention, styles []signal.TextStyle, hideSpoilers bool) string {
	type cut struct {
		start, length int
		with          string
	}
	var cuts []cut
	for _, m := range mentions {
		id := m.UUID
		if id == "" {
			id = m.Number
		}
		name := s.personName(id)
		if name == "Unknown" && m.Name != "" {
			name = m.Name
		}
		cuts = append(cuts, cut{m.Start, m.Length, "@" + name})
	}
	if hideSpoilers {
		for _, st := range styles {
			if st.Style == "SPOILER" {
				cuts = append(cuts, cut{st.Start, st.Length, "▒▒▒"})
			}
		}
	}
	sort.SliceStable(cuts, func(i, j int) bool {
		// A spoiler hides a mention that starts where it does.
		return cuts[i].start < cuts[j].start || cuts[i].start == cuts[j].start && cuts[i].length > cuts[j].length
	})
	units := utf16.Encode([]rune(text))
	out := ""
	pos := 0
	for _, c := range cuts {
		if c.start < pos || c.length < 0 || c.start+c.length > len(units) {
			continue
		}
		out += string(utf16.Decode(units[pos:c.start])) + c.with
		pos = c.start + c.length
	}
	return out + string(utf16.Decode(units[pos:]))
}

// preview describes a message in one line for the chat list.
func (s *Server) preview(m signal.Message, chatType string) string {
	if m.Kind != "" {
		return m.Text
	}
	text := s.plainText(m.Text, m.Mentions, m.TextStyles, true)
	switch {
	case m.Deleted:
		text = "This message was deleted"
	case text == "" && len(m.Attachments) > 0:
		a := m.Attachments[0]
		switch kind := strings.SplitN(a.ContentType, "/", 2)[0]; {
		case a.IsVoiceNote:
			text = "Voice message"
		case kind == "image":
			text = "Photo"
		case kind == "video":
			text = "Video"
		case kind == "audio":
			text = "Audio"
		case a.Filename != "":
			text = a.Filename
		default:
			text = "File"
		}
	}
	if chatType != "self" && m.Direction == "outgoing" || chatType == "group" {
		text = s.personName(m.Author) + ": " + text
	}
	return text
}

// handleSearch finds messages by their text in all chats.
func (s *Server) handleSearch(w http.ResponseWriter, r *http.Request) {
	type result struct {
		MessageID string `json:"message_id"`
		ChatID    string `json:"chat_id"`
		ChatName  string `json:"chat_name"`
		Timestamp int64  `json:"timestamp"`
		Text      string `json:"text"`
	}
	out := []result{}
	for _, m := range s.store.Search(r.URL.Query().Get("q"), 50) {
		kind, name := s.chatName(m.ChatID)
		out = append(out, result{MessageID: m.ID, ChatID: m.ChatID, ChatName: name, Timestamp: m.Timestamp, Text: s.preview(m, kind)})
	}
	writeJSON(w, http.StatusOK, out)
}
