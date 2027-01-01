package web

import (
	"log"
	"net/http"
	"reflect"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/AbuDhabi/signal-local-web/internal/signal"
	"github.com/AbuDhabi/signal-local-web/internal/store"
)

// directory is our copy of signal-cli's contact and group lists.
type directory struct {
	loading sync.Mutex // one load at a time

	mu       sync.Mutex
	queued   chan struct{}             // closed when the next load, not started yet, is done
	contacts map[string]signal.Contact // by UUID and by phone number; nil = not loaded
	groups   map[string]signal.Group   // by chat id; nil = not loaded
	asked    map[string]time.Time      // when we last loaded because of this unknown id
	synced   bool                      // asked the phone for contacts, once
}

func (d *directory) contact(id string) (signal.Contact, bool) {
	d.mu.Lock()
	defer d.mu.Unlock()
	c, ok := d.contacts[id]
	return c, ok
}

func (d *directory) group(chatID string) (signal.Group, bool) {
	d.mu.Lock()
	defer d.mu.Unlock()
	g, ok := d.groups[chatID]
	return g, ok
}

// unknown reports that an id is not in the lists and that it is worth
// loading them again. For an id that stays unknown that is only every
// few minutes.
func (d *directory) unknown(id string) bool {
	d.mu.Lock()
	defer d.mu.Unlock()
	_, isContact := d.contacts[id]
	_, isGroup := d.groups[id]
	if id == "" || isContact || isGroup || time.Since(d.asked[id]) < 5*time.Minute {
		return false
	}
	d.asked[id] = time.Now()
	return true
}

// reloadDirectory loads contacts and groups and returns when that is
// done. Calls that come while a load is running share the next one.
func (s *Server) reloadDirectory() {
	d := &s.directory
	d.mu.Lock()
	if d.queued != nil {
		done := d.queued
		d.mu.Unlock()
		<-done
		return
	}
	done := make(chan struct{})
	d.queued = done
	d.mu.Unlock()

	d.loading.Lock()
	defer d.loading.Unlock()
	defer close(done)
	d.mu.Lock()
	d.queued = nil
	d.mu.Unlock()
	s.loadDirectory()
}

// loadDirectory does the work of reloadDirectory. A list that cannot be
// loaded stays as it was.
func (s *Server) loadDirectory() {
	ctx, cancel := s.operation()
	defer cancel()
	list, err := s.client.Contacts(ctx, true)
	if err != nil {
		log.Printf("load contacts: %v", err)
	}
	groupList, groupErr := s.client.Groups(ctx)
	if groupErr != nil {
		log.Printf("load groups: %v", groupErr)
	}

	d := &s.directory
	d.mu.Lock()
	oldContacts, oldGroups := d.contacts, d.groups
	if err == nil {
		d.contacts = make(map[string]signal.Contact, 2*len(list))
		for _, c := range list {
			for _, id := range []string{c.UUID, c.Number} {
				if id != "" {
					d.contacts[id] = c
				}
			}
		}
	}
	if groupErr == nil {
		d.groups = make(map[string]signal.Group, len(groupList))
		for _, g := range groupList {
			if g.ID != "" {
				d.groups[signal.GroupChatID(g.ID)] = g
			}
		}
	}
	changed := !reflect.DeepEqual(oldContacts, d.contacts) || !reflect.DeepEqual(oldGroups, d.groups)
	groups := d.groups
	own := d.contacts[s.account()].UUID
	askPhone := err == nil && len(list) == 0 && !d.synced
	d.synced = d.synced || askPhone
	d.mu.Unlock()

	s.adoptOwnUUID(own)
	// A group's disappearing-messages setting is part of the group; no
	// message announces a change.
	for chatID, g := range groups {
		if old, ok := oldGroups[chatID]; ok && old.ExpirationTime != g.ExpirationTime {
			now := time.Now().UnixMilli()
			_, err := s.store.Add([]signal.Message{store.TimerLine(signal.Message{
				ID: signal.MessageID("info:"+chatID, now), ChatID: chatID, Timestamp: now, Direction: "incoming", Status: "received",
			}, g.ExpirationTime)})
			logStoreError(err)
			s.broadcast(broadcastEvent{Kind: "chat", ChatID: chatID})
		}
	}
	if changed {
		// Pictures may have changed along with the names. The old ones
		// stay until then.
		s.avatarMu.Lock()
		for chatID, p := range s.avatars {
			s.avatars[chatID] = picture{data: p.data}
		}
		s.avatarMu.Unlock()
		s.broadcast(broadcastEvent{Kind: "names"})
	}
	if askPhone {
		if err := s.client.SendSyncRequest(ctx); err != nil {
			log.Printf("sendSyncRequest: %v", err)
		}
	}
}

// isOwn reports whether an id is our own UUID or phone number.
func (s *Server) isOwn(id string) bool {
	return id != "" && (id == s.client.OwnUUID() || id == s.account())
}

// personName is the name to show for a person.
func (s *Server) personName(id string) string {
	if s.isOwn(id) {
		return "You"
	}
	if c, ok := s.directory.contact(id); ok {
		return signal.DisplayName(c)
	}
	if strings.HasPrefix(id, "+") {
		return id
	}
	return "Unknown"
}

// chatName returns a chat's type ("group", "self", "direct") and name.
func (s *Server) chatName(chatID string) (kind, name string) {
	switch {
	case signal.IsGroupChat(chatID):
		if g, _ := s.directory.group(chatID); g.Name != "" {
			return "group", g.Name
		}
		return "group", "Unknown group"
	case s.isOwn(chatID):
		return "self", "Note to Self"
	}
	return "direct", s.personName(chatID)
}

// chatTimer is the disappearing-messages setting that signal-cli applies
// to what we send to a chat, in seconds.
func (s *Server) chatTimer(chatID string) int {
	if g, ok := s.directory.group(chatID); ok {
		return g.ExpirationTime
	}
	if c, ok := s.directory.contact(chatID); ok {
		return c.ExpirationTime
	}
	return s.store.GetChatState(chatID).ExpiresInSeconds
}

func (s *Server) isBlocked(chatID string) bool {
	g, _ := s.directory.group(chatID)
	c, _ := s.directory.contact(chatID)
	return g.IsBlocked || c.IsBlocked
}

func (s *Server) handleConversations(w http.ResponseWriter, _ *http.Request) {
	convs := s.store.Conversations()
	for i := range convs {
		c := &convs[i]
		c.Type, c.Name = s.chatName(c.ChatID)
		c.Blocked = s.isBlocked(c.ChatID)
		c.LastText = s.preview(c.Last, c.Type)
		if runes := []rune(c.LastText); len(runes) > 200 {
			c.LastText = string(runes[:200])
		}
	}
	writeJSON(w, http.StatusOK, convs)
}

// person is a contact or group member as the page sees it.
type person struct {
	ID      string `json:"id"` // also the id of the chat with them
	Name    string `json:"name"`
	Number  string `json:"number,omitempty"`
	Self    bool   `json:"self,omitempty"`
	Hidden  bool   `json:"hidden,omitempty"`
	Blocked bool   `json:"blocked,omitempty"`
	Admin   bool   `json:"admin,omitempty"`
}

func sortByName(people []person) {
	sort.Slice(people, func(i, j int) bool {
		a, b := strings.ToLower(people[i].Name), strings.ToLower(people[j].Name)
		return a < b || a == b && people[i].ID < people[j].ID
	})
}

// handleContacts returns everyone signal-cli knows, for the new-chat
// list and for showing names.
func (s *Server) handleContacts(w http.ResponseWriter, _ *http.Request) {
	s.directory.mu.Lock()
	contacts := s.directory.contacts
	s.directory.mu.Unlock()
	out := []person{}
	for id, c := range contacts { // the maps are replaced, never changed
		if c.UUID != "" && id != c.UUID {
			continue // listed under the UUID
		}
		out = append(out, person{
			ID: id, Name: signal.DisplayName(c), Number: c.Number, Self: s.isOwn(id),
			Hidden: c.IsHidden, Blocked: c.IsBlocked,
		})
	}
	sortByName(out)
	writeJSON(w, http.StatusOK, out)
}

// handleGroups returns the groups we are a member of.
func (s *Server) handleGroups(w http.ResponseWriter, _ *http.Request) {
	s.directory.mu.Lock()
	groups := s.directory.groups
	s.directory.mu.Unlock()
	out := []person{}
	for chatID, g := range groups {
		if g.IsMember {
			_, name := s.chatName(chatID)
			out = append(out, person{ID: chatID, Name: name, Blocked: g.IsBlocked})
		}
	}
	sortByName(out)
	writeJSON(w, http.StatusOK, out)
}

// handleUserStatus looks up a typed phone number: is it on Signal, and
// what is its UUID?
func (s *Server) handleUserStatus(w http.ResponseWriter, r *http.Request) {
	number := r.URL.Query().Get("number")
	if number == "" {
		writeError(w, http.StatusBadRequest, "number query parameter required")
		return
	}
	st, err := s.client.GetUserStatus(r.Context(), number)
	if err != nil {
		writeError(w, http.StatusBadGateway, err.Error())
		return
	}
	if s.directory.unknown(st.UUID) {
		s.reloadDirectory() // signal-cli knows them from now on
	}
	writeJSON(w, http.StatusOK, st)
}

// chatDetails is everything about a chat except its messages.
type chatDetails struct {
	ChatID           string   `json:"chat_id"`
	Type             string   `json:"type"`
	Name             string   `json:"name"`
	Number           string   `json:"number,omitempty"`
	About            string   `json:"about,omitempty"` // or a group's description
	Members          []person `json:"members,omitempty"`
	IsMember         bool     `json:"is_member"` // false only for a group we left
	Blocked          bool     `json:"blocked"`
	Muted            bool     `json:"muted"`
	Pinned           bool     `json:"pinned"`
	Archived         bool     `json:"archived"`
	ExpiresInSeconds int      `json:"expires_in_seconds"`
	Draft            string   `json:"draft"`
}

func (s *Server) chatDetails(chatID string) chatDetails {
	state := s.store.GetChatState(chatID)
	out := chatDetails{
		ChatID: chatID, IsMember: true, Blocked: s.isBlocked(chatID),
		Muted: state.Muted, Pinned: state.Pinned, Archived: state.Archived, Draft: state.Draft,
		ExpiresInSeconds: s.chatTimer(chatID),
	}
	out.Type, out.Name = s.chatName(chatID)
	if g, ok := s.directory.group(chatID); ok {
		out.About = g.Description
		out.IsMember = g.IsMember
		for _, m := range g.Members {
			id := m.UUID
			if id == "" {
				id = m.Number
			}
			out.Members = append(out.Members, person{ID: id, Name: s.personName(id), Number: m.Number, Self: s.isOwn(id), Admin: m.IsAdmin})
		}
		sortByName(out.Members)
	}
	if c, ok := s.directory.contact(chatID); ok {
		out.Number = c.Number
		if c.Profile != nil {
			out.About = c.Profile.About
		}
	}
	return out
}

func (s *Server) handleChatDetails(w http.ResponseWriter, r *http.Request) {
	if chatID := chatIDParam(w, r); chatID != "" {
		writeJSON(w, http.StatusOK, s.chatDetails(chatID))
	}
}

// handleChatState changes a chat's local state (draft, muted, pinned,
// archived) and returns the same as handleChatDetails.
func (s *Server) handleChatState(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		only(http.MethodGet, s.handleChatDetails)(w, r)
		return
	}
	chatID := chatIDParam(w, r)
	if chatID == "" {
		return
	}
	var req struct {
		Draft    *string `json:"draft,omitempty"`
		Muted    *bool   `json:"muted,omitempty"`
		Pinned   *bool   `json:"pinned,omitempty"`
		Archived *bool   `json:"archived,omitempty"`
	}
	if !readJSON(w, r, &req) {
		return
	}
	_, err := s.store.ModifyChat(chatID, func(c *store.ChatState) {
		if req.Draft != nil {
			c.Draft = *req.Draft
		}
		if req.Muted != nil {
			c.Muted = *req.Muted
		}
		if req.Pinned != nil {
			c.Pinned = *req.Pinned
		}
		if req.Archived != nil {
			c.Archived = *req.Archived
		}
	})
	if err != nil {
		logStoreError(err)
		writeError(w, http.StatusInternalServerError, "could not save: "+err.Error())
		return
	}
	writeJSON(w, http.StatusOK, s.chatDetails(chatID))
}

// handleBlock blocks or unblocks a chat.
func (s *Server) handleBlock(w http.ResponseWriter, r *http.Request) {
	var req struct {
		ChatID  string `json:"chat_id"`
		Blocked bool   `json:"blocked"`
	}
	if !readJSON(w, r, &req) {
		return
	}
	if req.ChatID == "" {
		writeError(w, http.StatusBadRequest, "chat_id is required")
		return
	}
	ctx, cancel := s.operation()
	defer cancel()
	if err := s.client.Block(ctx, req.ChatID, req.Blocked); err != nil {
		writeError(w, http.StatusBadGateway, err.Error())
		return
	}
	s.reloadDirectory()
	writeJSON(w, http.StatusOK, s.chatDetails(req.ChatID))
}

// handleGroup creates a group (no chat_id), renames it, adds members or
// leaves it. Returns the group's details.
func (s *Server) handleGroup(w http.ResponseWriter, r *http.Request) {
	var req struct {
		Action  string   `json:"action"` // create | rename | add | leave
		ChatID  string   `json:"chat_id,omitempty"`
		Name    string   `json:"name,omitempty"`
		Members []string `json:"members,omitempty"`
	}
	if !readJSON(w, r, &req) {
		return
	}
	groupID := strings.TrimPrefix(req.ChatID, "group:")
	name := strings.TrimSpace(req.Name)
	problem := ""
	switch {
	case req.Action == "create" && (name == "" || len(req.Members) == 0):
		problem = "a new group needs a name and members"
	case req.Action != "create" && !signal.IsGroupChat(req.ChatID):
		problem = "chat_id must name a group"
	case req.Action == "rename" && name == "":
		problem = "the name must not be empty"
	case req.Action == "add" && len(req.Members) == 0:
		problem = "choose someone to add"
	}
	if problem != "" {
		writeError(w, http.StatusBadRequest, problem)
		return
	}
	ctx, cancel := s.operation()
	defer cancel()
	var err error
	switch req.Action {
	case "create":
		groupID, err = s.client.UpdateGroup(ctx, "", name, req.Members)
	case "rename":
		_, err = s.client.UpdateGroup(ctx, groupID, name, nil)
	case "add":
		_, err = s.client.UpdateGroup(ctx, groupID, "", req.Members)
	case "leave":
		err = s.client.QuitGroup(ctx, groupID)
	default:
		writeError(w, http.StatusBadRequest, "unknown action")
		return
	}
	if err != nil {
		writeError(w, http.StatusBadGateway, err.Error())
		return
	}
	s.reloadDirectory()
	writeJSON(w, http.StatusOK, s.chatDetails(signal.GroupChatID(groupID)))
}
