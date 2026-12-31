package store

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"sync"

	"github.com/AbuDhabi/signal-local-web/internal/signal"
)

// Store keeps messages in memory and persists them to a JSON file.
// It is safe for concurrent use. Persistence is best-effort: a failed
// write logs an error via the returned error but does not lose the
// in-memory copy.
type Store struct {
	mu       sync.Mutex
	messages []signal.Message
	byID     map[string]struct{}
	path     string
}

func New(path string) (*Store, error) {
	s := &Store{byID: map[string]struct{}{}}
	if path != "" {
		if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
			return nil, err
		}
		if data, err := os.ReadFile(path); err == nil && len(data) > 0 {
			var msgs []signal.Message
			if err := json.Unmarshal(data, &msgs); err != nil {
				return nil, fmt.Errorf("load %s: %w", path, err)
			}
			s.messages = msgs
			for _, m := range msgs {
				if m.ID != "" {
					s.byID[m.ID] = struct{}{}
				}
			}
		}
		s.path = path
	}
	return s, nil
}

// Add appends messages, deduplicating by ID (author:timestamp
// when absent). It returns the number of newly added messages.
func (s *Store) Add(msgs []signal.Message) int {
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
		if _, dup := s.byID[m.ID]; dup {
			continue
		}
		s.byID[m.ID] = struct{}{}
		s.messages = append(s.messages, m)
		added++
	}
	if added > 0 && s.path != "" {
		_ = s.persistLocked()
	}
	return added
}

func (s *Store) persistLocked() error {
	data, err := json.MarshalIndent(s.messages, "", "  ")
	if err != nil {
		return err
	}
	tmp := s.path + ".tmp"
	if err := os.WriteFile(tmp, data, 0o600); err != nil {
		return err
	}
	return os.Rename(tmp, s.path)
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

// Conversations derives one entry per chat from stored messages,
// most recent activity first.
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
		if m.Timestamp >= c.LastAt {
			c.LastAt = m.Timestamp
			c.LastText = m.Text
		}
	}
	out := make([]signal.Conversation, 0, len(byChat))
	for _, c := range byChat {
		out = append(out, *c)
	}
	sort.Slice(out, func(i, j int) bool { return out[i].LastAt > out[j].LastAt })
	return out
}
