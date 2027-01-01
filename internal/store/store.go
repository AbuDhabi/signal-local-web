package store

import (
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/AbuDhabi/signal-local-web/internal/signal"
)

// ChatState is per-chat local state (roadmap 2.3): last read
// timestamp, muted/pinned/archived flags and an unsent draft.
type ChatState struct {
	ChatID   string `json:"chat_id"`
	LastRead int64  `json:"last_read,omitempty"`
	Muted    bool   `json:"muted,omitempty"`
	Pinned   bool   `json:"pinned,omitempty"`
	Archived bool   `json:"archived,omitempty"`
	Draft    string `json:"draft,omitempty"`
	// ExpiresInSeconds is the chat's disappearing-messages setting as
	// last seen in a message (roadmap 4.9).
	ExpiresInSeconds int `json:"expires_in_seconds,omitempty"`
}

// fileState is the on-disk JSON format: messages plus per-chat
// state. The old bare-array format is not migrated — it is
// renamed to "<path>.bak" and a fresh state is started.
type fileState struct {
	Messages []signal.Message     `json:"messages,omitempty"`
	Chats    map[string]ChatState `json:"chats,omitempty"`
	// LastEventID is the last daemon event applied; after a restart the
	// event feed continues from it.
	LastEventID string `json:"last_event_id,omitempty"`
	// OwnUUIDs maps our own phone number(s) to their UUID.
	OwnUUIDs map[string]string `json:"own_uuids,omitempty"`
}

// Store keeps messages and per-chat state in memory and persists
// them to a JSON file (write-to-temp-then-rename). It is safe
// for concurrent use. Write errors are returned to callers
// instead of being dropped; the in-memory copy is kept either way.
//
// Messages handed out share their slices with the store, so a slice is
// replaced, never changed in place.
//
// ponytail: every change rewrites the whole file; move to one file per
// chat or an append-only log if a long history makes that slow.
type Store struct {
	mu          sync.Mutex
	messages    []signal.Message
	index       map[string]int // message ID -> position in messages
	chats       map[string]ChatState
	lastEventID string
	ownUUIDs    map[string]string
	path        string
}

// New loads the store. A file that exists but cannot be read is an
// error: starting empty would overwrite it.
func New(path string) (*Store, error) {
	s := &Store{index: map[string]int{}, chats: map[string]ChatState{}, ownUUIDs: map[string]string{}}
	if path == "" {
		return s, nil
	}
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		return nil, err
	}
	s.path = path
	data, err := os.ReadFile(path)
	if err != nil && !errors.Is(err, fs.ErrNotExist) {
		return nil, fmt.Errorf("cannot read the message history %s (not starting, so that it is not overwritten): %w", path, err)
	}
	trimmed := strings.TrimSpace(string(data))
	if trimmed == "" {
		return s, nil
	}
	if trimmed[0] == '[' {
		// Old bare-array format: preserve it as .bak
		// rather than migrating it, and start fresh.
		if err := os.Rename(path, path+".bak"); err != nil {
			return nil, fmt.Errorf("rename old store %s: %w", path, err)
		}
		return s, nil
	}
	var state fileState
	if err := json.Unmarshal(data, &state); err != nil {
		return nil, fmt.Errorf("the message history %s is damaged (not starting, so that it is not overwritten): %w", path, err)
	}
	s.messages = state.Messages
	for k, v := range state.Chats {
		s.chats[k] = v
	}
	for k, v := range state.OwnUUIDs {
		s.ownUUIDs[k] = v
	}
	s.lastEventID = state.LastEventID
	s.reindexLocked()
	if s.repairLocked(time.Now().UnixMilli()) {
		return s, s.persistLocked()
	}
	return s, nil
}

// repairLocked brings loaded messages up to date: a send that was cut
// off by the end of the program has failed (it can be retried), deleted
// messages lose what older versions kept of them, and messages read
// before countdowns were stored start counting now.
func (s *Store) repairLocked(now int64) bool {
	changed := false
	for i := range s.messages {
		m := &s.messages[i]
		if m.Status == "sending" {
			m.Status = "failed"
			changed = true
		}
		if m.Deleted && (m.Text != "" || m.Quote != nil || len(m.Attachments) > 0 || len(m.Reactions) > 0) {
			old := *m
			m.Deleted = false
			Scrub(m)
			s.removeFilesLocked(old)
			changed = true
		}
		if m.ExpiresInSeconds > 0 && m.ExpireStart == 0 {
			if m.Direction == "outgoing" {
				m.ExpireStart = m.Timestamp
				changed = true
			} else if m.Timestamp <= s.chats[m.ChatID].LastRead {
				m.ExpireStart = now
				changed = true
			}
		}
	}
	return changed
}

func (s *Store) reindexLocked() {
	s.index = make(map[string]int, len(s.messages))
	for i := range s.messages {
		if s.messages[i].ID == "" {
			s.messages[i].ID = messageID(s.messages[i])
		}
		s.index[s.messages[i].ID] = i
	}
}

func messageID(m signal.Message) string {
	if m.Author != "" {
		return signal.MessageID(m.Author, m.Timestamp)
	}
	return signal.MessageID(m.ChatID, m.Timestamp)
}

// findLocked returns the position of a message by ID. An ID made with
// our phone number still works after SetOwnUUID renamed the message.
func (s *Store) findLocked(id string) (int, bool) {
	i, ok := s.index[id]
	if !ok {
		if cut := strings.LastIndex(id, ":"); cut > 0 {
			if uuid := s.ownUUIDs[id[:cut]]; uuid != "" {
				i, ok = s.index[uuid+id[cut:]]
			}
		}
	}
	return i, ok
}

// Add appends messages, deduplicating by ID (author:timestamp
// when absent). It returns the number of newly added messages
// and any persistence error (the in-memory copy is kept).
func (s *Store) Add(msgs []signal.Message) (int, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	added := 0
	for _, m := range msgs {
		if s.addLocked(m) {
			added++
		}
	}
	if added == 0 {
		return 0, nil
	}
	return added, s.persistLocked()
}

func (s *Store) addLocked(m signal.Message) bool {
	if m.ID == "" {
		m.ID = messageID(m)
	}
	if _, dup := s.findLocked(m.ID); dup {
		return false
	}
	s.index[m.ID] = len(s.messages)
	s.messages = append(s.messages, m)
	return true
}

// Modify changes one message under the lock, so that nothing that
// happened meanwhile is lost. change returns whether it changed
// anything. Modify returns the message afterwards and whether it was
// changed (false when it is unknown).
func (s *Store) Modify(id string, change func(m *signal.Message) bool) (signal.Message, bool, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	i, ok := s.findLocked(id)
	if !ok {
		return signal.Message{}, false, nil
	}
	m := s.messages[i]
	if !change(&m) {
		return s.messages[i], false, nil
	}
	old := s.messages[i]
	s.messages[i] = m
	err := s.persistLocked()
	s.removeFilesLocked(old)
	return m, true, err
}

// ModifyChat changes a chat's state under the lock.
func (s *Store) ModifyChat(chatID string, change func(c *ChatState)) (ChatState, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	state := s.chats[chatID]
	change(&state)
	state.ChatID = chatID
	s.chats[chatID] = state
	return state, s.persistLocked()
}

// SetStatus moves an outgoing message to another status if that is
// allowed (see nextStatus).
func (s *Store) SetStatus(id, status string) (signal.Message, bool, error) {
	return s.Modify(id, func(m *signal.Message) bool { return advance(m, status) })
}

// advance applies nextStatus and reports a change.
func advance(m *signal.Message, want string) bool {
	next := nextStatus(m.Status, want)
	if next == m.Status {
		return false
	}
	m.Status = next
	return true
}

// nextStatus holds the rules for an outgoing message's status: sending
// becomes failed or sent, and then only forward to delivered and read.
// A receipt for a failed message means that it did arrive. Only a
// failed message can be sent again.
func nextStatus(current, want string) string {
	rank := map[string]int{"sending": 1, "sent": 2, "delivered": 3, "read": 4}
	switch {
	case want == "failed":
		if current != "sending" {
			return current
		}
	case want == "sending":
		if current != "failed" {
			return current
		}
	case current == "failed":
		if rank[want] < rank["delivered"] {
			return current
		}
	case rank[want] <= rank[current]:
		return current
	}
	return want
}

// Remove deletes a message and our local copies of its files
// ("delete for me"). Returns true when a message was removed.
func (s *Store) Remove(id string) (bool, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	i, ok := s.findLocked(id)
	if !ok {
		return false, nil
	}
	old := s.messages[i]
	s.messages = append(s.messages[:i:i], s.messages[i+1:]...)
	s.reindexLocked()
	err := s.persistLocked()
	s.removeFilesLocked(old)
	return true, err
}

// Scrub turns a message into a "deleted" marker without any content.
func Scrub(m *signal.Message) bool {
	if m.Deleted {
		return false
	}
	*m = signal.Message{
		ID: m.ID, ChatID: m.ChatID, Author: m.Author, Timestamp: m.Timestamp, EditTimestamps: m.EditTimestamps,
		Direction: m.Direction, Status: m.Status, Kind: m.Kind,
		ExpiresInSeconds: m.ExpiresInSeconds, ExpireStart: m.ExpireStart,
		Deleted: true,
	}
	return true
}

func (s *Store) attachmentsDir() string {
	return filepath.Join(filepath.Dir(s.path), "attachments")
}

// usedFilesLocked returns the names of our local copies in use.
func (s *Store) usedFilesLocked() map[string]bool {
	used := map[string]bool{}
	for _, m := range s.messages {
		for _, a := range m.Attachments {
			if a.LocalPath != "" {
				used[filepath.Base(a.LocalPath)] = true
			}
		}
	}
	return used
}

// removeFilesLocked deletes our local copies of the files of messages
// that are gone or were emptied, unless another message uses them.
func (s *Store) removeFilesLocked(old ...signal.Message) {
	var used map[string]bool
	for _, m := range old {
		for _, a := range m.Attachments {
			if a.LocalPath == "" || s.path == "" {
				continue
			}
			if used == nil {
				used = s.usedFilesLocked()
			}
			if name := filepath.Base(a.LocalPath); !used[name] {
				_ = os.Remove(filepath.Join(s.attachmentsDir(), name))
			}
		}
	}
}

// RemoveUnusedFiles deletes uploaded files that no message uses and
// that are older than maxAge (uploads that were never sent).
func (s *Store) RemoveUnusedFiles(maxAge time.Duration) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.path == "" {
		return
	}
	entries, err := os.ReadDir(s.attachmentsDir())
	if err != nil {
		return // no uploads yet
	}
	used := s.usedFilesLocked()
	for _, e := range entries {
		info, err := e.Info()
		if err == nil && info.Mode().IsRegular() && !used[e.Name()] && time.Since(info.ModTime()) > maxAge {
			_ = os.Remove(filepath.Join(s.attachmentsDir(), e.Name()))
		}
	}
}

// GetByID returns a stored message by its ID.
func (s *Store) GetByID(id string) (signal.Message, bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	i, ok := s.findLocked(id)
	if !ok {
		return signal.Message{}, false
	}
	return s.messages[i], true
}

// Lookup finds a message by author and a timestamp — the original
// timestamp or any edit timestamp (roadmap 4: targets may point
// at any version). Returns false when unknown.
func (s *Store) Lookup(author string, timestamp int64) (signal.Message, bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	i, ok := s.lookupLocked(author, timestamp)
	if !ok {
		return signal.Message{}, false
	}
	return s.messages[i], true
}

func (s *Store) lookupLocked(author string, timestamp int64) (int, bool) {
	if i, ok := s.findLocked(signal.MessageID(author, timestamp)); ok {
		return i, true
	}
	if uuid := s.ownUUIDs[author]; uuid != "" {
		author = uuid
	}
	for i, m := range s.messages {
		if m.Author == author && hasVersion(m, timestamp) {
			return i, true
		}
	}
	return 0, false
}

func hasVersion(m signal.Message, timestamp int64) bool {
	if m.Timestamp == timestamp {
		return true
	}
	for _, et := range m.EditTimestamps {
		if et == timestamp {
			return true
		}
	}
	return false
}

// LatestVersion is the timestamp of a message's newest version.
func LatestVersion(m signal.Message) int64 {
	if n := len(m.EditTimestamps); n > 0 {
		return m.EditTimestamps[n-1]
	}
	return m.Timestamp
}

// GetChatState returns the stored per-chat state (zero value if
// none yet).
func (s *Store) GetChatState(chatID string) ChatState {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.chats[chatID]
}

// LastEventID is the last daemon event that was applied, "" if none.
func (s *Store) LastEventID() string {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.lastEventID
}

// OwnUUID returns the saved UUID of our own account, "" if unknown.
func (s *Store) OwnUUID(account string) string {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.ownUUIDs[account]
}

// SetOwnUUID saves our own UUID and moves everything stored under our
// phone number while it was unknown over to it. Returns whether
// messages were changed.
func (s *Store) SetOwnUUID(account, uuid string) (bool, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if account == "" || uuid == "" || s.ownUUIDs[account] == uuid {
		return false, nil
	}
	moved := false
	kept := make([]signal.Message, 0, len(s.messages))
	for _, m := range s.messages {
		if m.ChatID == account { // Note to Self
			m.ChatID = uuid
			moved = true
		}
		for _, r := range m.Reactions {
			if r.Author == account {
				m.Reactions = WithReaction(WithReaction(m.Reactions, account, ""), uuid, r.Emoji)
				moved = true
				break
			}
		}
		if m.Author == account {
			moved = true
			m.Author = uuid
			m.ID = signal.MessageID(uuid, m.Timestamp)
			if _, dup := s.index[m.ID]; dup {
				continue
			}
		}
		kept = append(kept, m)
	}
	if state, ok := s.chats[account]; ok {
		delete(s.chats, account)
		if _, exists := s.chats[uuid]; !exists {
			state.ChatID = uuid
			s.chats[uuid] = state
		}
	}
	s.messages = kept
	s.ownUUIDs[account] = uuid
	s.reindexLocked()
	return moved, s.persistLocked()
}

// WithReaction returns reactions with author's one replaced by emoji
// ("" = removed). There is one reaction per person.
func WithReaction(reactions []signal.ReactionEntry, author, emoji string) []signal.ReactionEntry {
	out := make([]signal.ReactionEntry, 0, len(reactions)+1)
	for _, r := range reactions {
		if r.Author != author {
			out = append(out, r)
		}
	}
	if emoji != "" {
		out = append(out, signal.ReactionEntry{Author: author, Emoji: emoji})
	}
	return out
}

// Unread is what ReadChat marked read: the timestamps of ordinary
// messages by author (one read receipt per author).
type Unread map[string][]int64

// isUnread: messages from others after the last read one. Info lines
// never count.
func isUnread(m signal.Message, lastRead int64) bool {
	return m.Direction == "incoming" && m.Kind != signal.KindInfo && !m.Deleted && m.Timestamp > lastRead
}

// ReadChat marks a whole chat read and returns what was unread.
func (s *Store) ReadChat(chatID string, now int64) (Unread, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	lastRead := s.chats[chatID].LastRead
	newest := int64(0)
	out := Unread{}
	for _, m := range s.messages {
		if m.ChatID != chatID || !isUnread(m, lastRead) {
			continue
		}
		if m.Timestamp > newest {
			newest = m.Timestamp
		}
		if m.Kind == "" {
			out[m.Author] = append(out[m.Author], m.Timestamp)
		}
	}
	if newest == 0 {
		return nil, nil
	}
	s.markReadLocked(chatID, newest, now)
	return out, s.persistLocked()
}

// markReadLocked records that a chat was read up to timestamp (only
// ever moves forward) at the moment now, which starts the countdown of
// disappearing messages. Returns whether anything changed.
func (s *Store) markReadLocked(chatID string, timestamp, now int64) bool {
	state := s.chats[chatID]
	if timestamp <= state.LastRead {
		return false
	}
	state.ChatID = chatID
	state.LastRead = timestamp
	s.chats[chatID] = state
	for i := range s.messages {
		m := &s.messages[i]
		if m.ChatID == chatID && m.Direction == "incoming" && m.Timestamp <= timestamp && m.ExpiresInSeconds > 0 && m.ExpireStart == 0 {
			m.ExpireStart = now
		}
	}
	return true
}

func (s *Store) persistLocked() error {
	if s.path == "" {
		return nil
	}
	data, err := json.MarshalIndent(fileState{
		Messages: s.messages, Chats: s.chats, LastEventID: s.lastEventID, OwnUUIDs: s.ownUUIDs,
	}, "", "  ")
	if err != nil {
		return err
	}
	tmp := s.path + ".tmp"
	if err := os.WriteFile(tmp, data, 0o600); err != nil {
		return err
	}
	return os.Rename(tmp, s.path)
}

// PurgeExpired removes messages whose countdown has run out, with our
// local copies of their files. Returns the chats that changed.
func (s *Store) PurgeExpired(now int64) ([]string, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	kept := make([]signal.Message, 0, len(s.messages))
	var gone []signal.Message
	var chats []string
	seen := map[string]bool{}
	for _, m := range s.messages {
		if m.ExpiresInSeconds <= 0 || m.ExpireStart == 0 || m.ExpireStart+int64(m.ExpiresInSeconds)*1000 > now {
			kept = append(kept, m)
			continue
		}
		gone = append(gone, m)
		if !seen[m.ChatID] {
			seen[m.ChatID] = true
			chats = append(chats, m.ChatID)
		}
	}
	if len(gone) == 0 {
		return nil, nil
	}
	s.messages = kept
	s.reindexLocked()
	err := s.persistLocked()
	s.removeFilesLocked(gone...)
	return chats, err
}

// Search finds messages whose text contains q (case-insensitive),
// newest first, at most limit of them.
func (s *Store) Search(q string, limit int) []signal.Message {
	s.mu.Lock()
	defer s.mu.Unlock()
	q = strings.ToLower(strings.TrimSpace(q))
	out := []signal.Message{}
	if q == "" {
		return out
	}
	for _, m := range s.messages {
		if m.Kind == "" && strings.Contains(strings.ToLower(m.Text), q) {
			out = append(out, m)
		}
	}
	sort.SliceStable(out, func(i, j int) bool { return out[i].Timestamp > out[j].Timestamp })
	if len(out) > limit {
		out = out[:limit]
	}
	return out
}

// Range selects a part of a chat's messages. Zero values mean "no
// limit".
type Range struct {
	From   int64 // from this timestamp on, including it
	Before int64 // before this timestamp, not including it
	Limit  int   // only the last Limit of them
}

// MessagesFor returns the messages in a chat, sorted by timestamp
// ascending.
func (s *Store) MessagesFor(chatID string) []signal.Message {
	return s.Messages(chatID, Range{})
}

// Messages returns part of a chat, sorted by timestamp ascending.
func (s *Store) Messages(chatID string, r Range) []signal.Message {
	s.mu.Lock()
	defer s.mu.Unlock()
	out := make([]signal.Message, 0)
	for _, m := range s.messages {
		if m.ChatID == chatID && m.Timestamp >= r.From && (r.Before == 0 || m.Timestamp < r.Before) {
			out = append(out, m)
		}
	}
	sort.SliceStable(out, func(i, j int) bool { return out[i].Timestamp < out[j].Timestamp })
	if r.Limit > 0 && len(out) > r.Limit {
		start := len(out) - r.Limit
		// Never cut between messages with the same timestamp: the next
		// page is asked for by timestamp and would skip the others.
		for start > 0 && out[start-1].Timestamp == out[start].Timestamp {
			start--
		}
		out = out[start:]
	}
	return out
}

// Conversations derives one entry per chat from stored messages:
// pinned chats first and archived ones last, most recent activity first
// within each.
func (s *Store) Conversations() []signal.Conversation {
	s.mu.Lock()
	defer s.mu.Unlock()
	byChat := map[string]*signal.Conversation{}
	for _, m := range s.messages {
		if m.ChatID == "" {
			continue
		}
		cs := s.chats[m.ChatID]
		c, ok := byChat[m.ChatID]
		if !ok {
			c = &signal.Conversation{ChatID: m.ChatID, Pinned: cs.Pinned, Muted: cs.Muted, Archived: cs.Archived}
			byChat[m.ChatID] = c
		}
		c.Count++
		if isUnread(m, cs.LastRead) {
			c.Unread++
		}
		if m.Timestamp >= c.LastAt {
			c.LastAt = m.Timestamp
			c.LastText = m.Text
			c.Last = m
		}
	}
	out := make([]signal.Conversation, 0, len(byChat))
	for _, c := range byChat {
		out = append(out, *c)
	}
	sort.Slice(out, func(i, j int) bool {
		if out[i].Archived != out[j].Archived {
			return out[j].Archived
		}
		if out[i].Pinned != out[j].Pinned {
			return out[i].Pinned
		}
		return out[i].LastAt > out[j].LastAt
	})
	return out
}
