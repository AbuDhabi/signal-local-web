package store

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"sync"

	"github.com/AbuDhabi/signal-local-web/internal/signal"
)

// ChatState is per-chat local state (roadmap 2.3): last read
// timestamp, muted/pinned/archived flags and an unsent draft.
type ChatState struct {
	ChatID    string `json:"chat_id"`
	LastRead  int64  `json:"last_read,omitempty"`
	Muted     bool   `json:"muted,omitempty"`
	Pinned    bool   `json:"pinned,omitempty"`
	Archived  bool   `json:"archived,omitempty"`
	Draft     string `json:"draft,omitempty"`
	// ExpiresInSeconds is the chat's disappearing-messages setting
	// (set by an expiration-update envelope, roadmap 4.9).
	ExpiresInSeconds int `json:"expires_in_seconds,omitempty"`
}

// fileState is the on-disk JSON format: messages plus per-chat
// state. The old bare-array format is not migrated — it is
// renamed to "<path>.bak" and a fresh state is started.
type fileState struct {
	Messages []signal.Message      `json:"messages,omitempty"`
	Chats    map[string]ChatState `json:"chats,omitempty"`
}

// Store keeps messages and per-chat state in memory and persists
// them to a JSON file (write-to-temp-then-rename). It is safe
// for concurrent use. Write errors are returned to callers
// instead of being dropped; the in-memory copy is kept either way.
type Store struct {
	mu       sync.Mutex
	messages []signal.Message
	index    map[string]int // message ID -> position in messages
	chats    map[string]ChatState
	path     string
}

func New(path string) (*Store, error) {
	s := &Store{index: map[string]int{}, chats: map[string]ChatState{}}
	if path != "" {
		if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
			return nil, err
		}
		if data, err := os.ReadFile(path); err == nil && len(data) > 0 {
			if trimmed := strings.TrimSpace(string(data)); trimmed != "" && trimmed[0] == '[' {
				// Old bare-array format: preserve it as .bak
				// rather than migrating it, and start fresh.
				if err := os.Rename(path, path+".bak"); err != nil {
					return nil, fmt.Errorf("rename old store %s: %w", path, err)
				}
			} else {
				var state fileState
				if err := json.Unmarshal(data, &state); err != nil {
					return nil, fmt.Errorf("load %s: %w", path, err)
				}
				s.messages = state.Messages
				for k, v := range state.Chats {
					s.chats[k] = v
				}
				for i, m := range s.messages {
					if m.ID != "" {
						s.index[m.ID] = i
					}
				}
			}
		}
		s.path = path
	}
	return s, nil
}

// Add appends messages, deduplicating by ID (author:timestamp
// when absent). It returns the number of newly added messages
// and any persistence error (the in-memory copy is kept).
func (s *Store) Add(msgs []signal.Message) (int, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	added := 0
	for _, m := range msgs {
		if m.ID == "" {
			if m.Author != "" {
				m.ID = signal.MessageID(m.Author, m.Timestamp)
			} else {
				m.ID = fmt.Sprintf("%s:%d", m.ChatID, m.Timestamp)
			}
		}
		if _, dup := s.index[m.ID]; dup {
			continue
		}
		s.index[m.ID] = len(s.messages)
		s.messages = append(s.messages, m)
		added++
	}
	if added > 0 && s.path != "" {
		return added, s.persistLocked()
	}
	return added, nil
}

// Remove deletes a message by ID (local-only delete, roadmap 4.8).
// Returns true when a message was removed.
func (s *Store) Remove(id string) bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	i, ok := s.index[id]
	if !ok || i >= len(s.messages) {
		return false
	}
	s.messages = append(s.messages[:i], s.messages[i+1:]...)
	// Rebuild the index after the shift.
	s.index = map[string]int{}
	for j, m := range s.messages {
		if m.ID != "" {
			s.index[m.ID] = j
		}
	}
	if s.path != "" {
		_ = s.persistLocked()
	}
	return true
}

// GetByID returns a stored message by its ID.
func (s *Store) GetByID(id string) (signal.Message, bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	i, ok := s.index[id]
	if !ok || i >= len(s.messages) {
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
	if i, ok := s.index[signal.MessageID(author, timestamp)]; ok && i < len(s.messages) {
		return s.messages[i], true
	}
	for _, m := range s.messages {
		if m.Author != author {
			continue
		}
		for _, et := range m.EditTimestamps {
			if et == timestamp {
				return m, true
			}
		}
	}
	return signal.Message{}, false
}

// Update replaces a stored message by ID, or appends it if
// unknown. Persistence errors are returned.
func (s *Store) Update(m signal.Message) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if m.ID == "" {
		if m.Author != "" {
			m.ID = signal.MessageID(m.Author, m.Timestamp)
		} else {
			m.ID = fmt.Sprintf("%s:%d", m.ChatID, m.Timestamp)
		}
	}
	if i, ok := s.index[m.ID]; ok && i < len(s.messages) {
		s.messages[i] = m
	} else {
		s.index[m.ID] = len(s.messages)
		s.messages = append(s.messages, m)
	}
	if s.path != "" {
		return s.persistLocked()
	}
	return nil
}

// GetChatState returns the stored per-chat state (zero value if
// none yet).
func (s *Store) GetChatState(chatID string) ChatState {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.chats[chatID]
}

// SetChatState stores per-chat state and persists it.
func (s *Store) SetChatState(chatID string, state ChatState) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	state.ChatID = chatID
	s.chats[chatID] = state
	if s.path != "" {
		return s.persistLocked()
	}
	return nil
}

// MarkRead records that a chat was read up to timestamp (only
// ever moves forward).
func (s *Store) MarkRead(chatID string, timestamp int64) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	state := s.chats[chatID]
	if timestamp <= state.LastRead {
		return nil
	}
	state.ChatID = chatID
	state.LastRead = timestamp
	s.chats[chatID] = state
	if s.path != "" {
		return s.persistLocked()
	}
	return nil
}

func (s *Store) persistLocked() error {
	data, err := json.MarshalIndent(fileState{Messages: s.messages, Chats: s.chats}, "", "  ")
	if err != nil {
		return err
	}
	tmp := s.path + ".tmp"
	if err := os.WriteFile(tmp, data, 0o600); err != nil {
		return err
	}
	return os.Rename(tmp, s.path)
}

// UnreadByAuthor groups the chat's unread incoming messages by
// author (roadmap 4.1: one sendReceipt call per author).
func (s *Store) UnreadByAuthor(chatID string) map[string][]int64 {
	s.mu.Lock()
	defer s.mu.Unlock()
	lastRead := s.chats[chatID].LastRead
	out := map[string][]int64{}
	for _, m := range s.messages {
		if m.ChatID != chatID || m.Direction != "incoming" || m.Deleted || m.Timestamp <= lastRead {
			continue
		}
		out[m.Author] = append(out[m.Author], m.Timestamp)
	}
	return out
}

// PurgeExpired removes messages past their expiry (roadmap 4.9):
// own messages count from sending, incoming ones from being read
// (LastRead). Local copies of their attachments are deleted too.
// Returns the number of messages removed.
func (s *Store) PurgeExpired(now int64) int {
	s.mu.Lock()
	defer s.mu.Unlock()
	removed := 0
	kept := make([]signal.Message, 0, len(s.messages))
	for _, m := range s.messages {
		if m.ExpiresInSeconds <= 0 {
			kept = append(kept, m)
			continue
		}
		start := m.Timestamp
		if m.Direction == "incoming" {
			if s.chats[m.ChatID].LastRead < m.Timestamp {
				kept = append(kept, m) // not read yet: expiry has not started
				continue
			}
			start = s.chats[m.ChatID].LastRead
		}
		if start+int64(m.ExpiresInSeconds)*1000 <= now {
			removed++
			for _, att := range m.Attachments {
				if att.LocalPath != "" {
					_ = os.Remove(att.LocalPath)
				}
			}
			continue
		}
		kept = append(kept, m)
	}
	if removed > 0 {
		s.messages = kept
		s.index = map[string]int{}
		for i, m := range s.messages {
			if m.ID != "" {
				s.index[m.ID] = i
			}
		}
		if s.path != "" {
			_ = s.persistLocked()
		}
	}
	return removed
}

// SearchResult is one message matching a search query.
type SearchResult struct {
	ChatID    string `json:"chat_id"`
	MessageID string `json:"message_id"`
	Author    string `json:"author"`
	Timestamp int64  `json:"timestamp"`
	Text      string `json:"text"`
}

// Search finds messages whose text contains q (case-insensitive),
// newest first.
func (s *Store) Search(q string) []SearchResult {
	s.mu.Lock()
	defer s.mu.Unlock()
	q = strings.ToLower(strings.TrimSpace(q))
	if q == "" {
		return nil
	}
	var out []SearchResult
	for _, m := range s.messages {
		if m.Deleted || !strings.Contains(strings.ToLower(m.Text), q) {
			continue
		}
		out = append(out, SearchResult{ChatID: m.ChatID, MessageID: m.ID, Author: m.Author, Timestamp: m.Timestamp, Text: m.Text})
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Timestamp > out[j].Timestamp })
	return out
}

// MessagesFor returns the messages in a chat, sorted by timestamp
// ascending.
func (s *Store) MessagesFor(chatID string) []signal.Message {
	s.mu.Lock()
	defer s.mu.Unlock()
	out := make([]signal.Message, 0)
	for _, m := range s.messages {
		if m.ChatID == chatID {
			out = append(out, m)
		}
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Timestamp < out[j].Timestamp })
	return out
}

// MessagesWindow returns the last `limit` messages in a chat
// (sorted ascending), optionally only those with Timestamp
// strictly before `before` (for loading older messages on
// scrolling up). limit <= 0 means all.
func (s *Store) MessagesWindow(chatID string, limit int, before int64) []signal.Message {
	s.mu.Lock()
	defer s.mu.Unlock()
	out := make([]signal.Message, 0)
	for _, m := range s.messages {
		if m.ChatID != chatID {
			continue
		}
		if before != 0 && m.Timestamp >= before {
			continue
		}
		out = append(out, m)
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Timestamp < out[j].Timestamp })
	if limit > 0 && len(out) > limit {
		out = out[len(out)-limit:]
	}
	return out
}

// Conversations derives one entry per chat from stored messages,
// most recent activity first. Unread counts incoming, non-deleted
// messages after the chat's LastRead.
func (s *Store) Conversations() []signal.Conversation {
	s.mu.Lock()
	defer s.mu.Unlock()
	byChat := map[string]*signal.Conversation{}
	for _, m := range s.messages {
		if m.ChatID == "" {
			continue
		}
		c, ok := byChat[m.ChatID]
		if !ok {
			c = &signal.Conversation{ChatID: m.ChatID}
			byChat[m.ChatID] = c
		}
		c.Count++
		cs := s.chats[m.ChatID]
		c.Pinned = cs.Pinned
		c.Muted = cs.Muted
		c.Archived = cs.Archived
		if m.Direction == "incoming" && !m.Deleted && m.Timestamp > cs.LastRead {
			c.Unread++
		}
		if m.Timestamp >= c.LastAt {
			c.LastAt = m.Timestamp
			if m.Deleted {
				c.LastText = ""
			} else {
				c.LastText = m.Text
			}
		}
	}
	out := make([]signal.Conversation, 0, len(byChat))
	for _, c := range byChat {
		out = append(out, *c)
	}
	sort.Slice(out, func(i, j int) bool {
		if out[i].Pinned != out[j].Pinned {
			return out[i].Pinned
		}
		return out[i].LastAt > out[j].LastAt
	})
	return out
}
