package signal

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log"
	"net/http"
	"strings"
	"time"
)

// DaemonClient talks to the signal-cli daemon's HTTP JSON-RPC interface
// (man/signal-cli-jsonrpc.5.adoc): POST /api/v1/rpc, GET /api/v1/events
// (SSE), GET /api/v1/check. Started with
// `signal-cli -a <account> daemon --http <addr> --no-receive-stdout`.
// The daemon receives messages on start by default and pushes them as
// SSE events; this client therefore does not poll `receive`.
type DaemonClient struct {
	baseURL string
	http    *http.Client
	// stream has no overall timeout: the SSE connection must stay
	// open for minutes (the RPC timeout would cut it). Context
	// cancellation is what ends it.
	stream *http.Client
	// long has a generous timeout for attachment sends (roadmap 4.5).
	long *http.Client
}

func NewDaemonClient(rpcAddr string, timeout time.Duration) *DaemonClient {
	return &DaemonClient{
		baseURL: "http://" + rpcAddr,
		http:    &http.Client{Timeout: timeout},
		stream:  &http.Client{Transport: &http.Transport{ResponseHeaderTimeout: 30 * time.Second}},
		long:    &http.Client{Timeout: 5 * time.Minute},
	}
}

// SendRequest is one outgoing message.
type SendRequest struct {
	Text          string
	Timestamp     int64    // chosen send timestamp (strictly in the past)
	Attachments   []string // data URIs: data:<type>;filename=<name>;base64,...
	Quote         *Quote   // quoteTimestamp / quoteAuthor / quoteMessage
	EditTimestamp int64    // edit the message with this latest-version timestamp
}

// RPCError is an error the daemon answered (as opposed to the daemon
// not being reachable).
type RPCError struct {
	Method  string
	Code    int
	Message string
}

func (e *RPCError) Error() string { return "signal-cli: " + e.Message }

// ErrNoAvatar means the daemon answered that there is no picture.
var ErrNoAvatar = errors.New("no avatar")

// address returns the parameters that address a chat: groupId,
// noteToSelf or recipient.
func address(chatID, ownUUID string) map[string]any {
	switch {
	case IsGroupChat(chatID):
		return map[string]any{"groupId": strings.TrimPrefix(chatID, "group:")}
	case ownUUID != "" && chatID == ownUUID:
		return map[string]any{"noteToSelf": true}
	default:
		return map[string]any{"recipient": []string{chatID}}
	}
}

// SendMessage sends a message and returns its timestamp.
func (d *DaemonClient) SendMessage(ctx context.Context, chatID, ownUUID string, req SendRequest) (int64, error) {
	if chatID == "" {
		return 0, fmt.Errorf("chat id must not be empty")
	}
	if req.Text == "" && len(req.Attachments) == 0 {
		return 0, fmt.Errorf("message must have text or attachments")
	}
	params := address(chatID, ownUUID)
	if req.Text != "" {
		params["message"] = req.Text
	}
	if len(req.Attachments) > 0 {
		params["attachments"] = req.Attachments
	}
	if req.EditTimestamp != 0 {
		// signal-cli refuses a chosen timestamp for an edit.
		params["editTimestamp"] = req.EditTimestamp
	} else if req.Timestamp != 0 {
		params["timestamp"] = req.Timestamp
	}
	if req.Quote != nil {
		params["quoteTimestamp"] = req.Quote.ID
		author := req.Quote.AuthorUUID
		if author == "" {
			author = req.Quote.Author
		}
		if author != "" {
			params["quoteAuthor"] = author
		}
		if req.Quote.Text != "" {
			params["quoteMessage"] = req.Quote.Text
		}
		if req.Quote.GroupID != "" {
			params["quoteGroupId"] = req.Quote.GroupID
		}
	}
	client := d.http
	if len(req.Attachments) > 0 {
		client = d.long
	}
	raw, err := d.callClient(ctx, client, "send", params)
	if err != nil {
		return 0, err
	}
	var res struct {
		Timestamp int64 `json:"timestamp"`
	}
	if err := json.Unmarshal(raw, &res); err != nil {
		return 0, fmt.Errorf("unparseable send result: %w", err)
	}
	return res.Timestamp, nil
}

// eventsIdleTimeout: the daemon sends a keep-alive every 15s, so a
// stream silent for this long is treated as dead and reconnected.
const eventsIdleTimeout = 60 * time.Second

// Available reports whether the daemon answers /api/v1/check.
func (d *DaemonClient) Available() bool {
	req, err := http.NewRequest(http.MethodGet, d.baseURL+"/api/v1/check", nil)
	if err != nil {
		return false
	}
	resp, err := d.http.Do(req)
	if err != nil {
		return false
	}
	_ = resp.Body.Close()
	return resp.StatusCode == http.StatusOK
}

// ListContacts returns the daemon's `listContacts` result.
// allRecipients includes people known only from groups.
func (d *DaemonClient) ListContacts(ctx context.Context, allRecipients bool) ([]Contact, error) {
	var params map[string]any
	if allRecipients {
		params = map[string]any{"allRecipients": true}
	}
	raw, err := d.call(ctx, "listContacts", params)
	if err != nil {
		return nil, err
	}
	var contacts []Contact
	if err := json.Unmarshal(raw, &contacts); err != nil {
		return nil, fmt.Errorf("unparseable listContacts result: %w", err)
	}
	return contacts, nil
}

// ListGroups returns the daemon's `listGroups` result.
func (d *DaemonClient) ListGroups(ctx context.Context) ([]Group, error) {
	raw, err := d.call(ctx, "listGroups", nil)
	if err != nil {
		return nil, err
	}
	var groups []Group
	if err := json.Unmarshal(raw, &groups); err != nil {
		return nil, fmt.Errorf("unparseable listGroups result: %w", err)
	}
	return groups, nil
}

// SendSyncRequest asks the phone for contacts and groups (used
// once when listContacts comes back empty).
func (d *DaemonClient) SendSyncRequest(ctx context.Context) error {
	_, err := d.call(ctx, "sendSyncRequest", nil)
	return err
}

// SendReceipt sends a read receipt for messages from one author
// (roadmap 4.1): one call per author, with all their unread
// timestamps. The recipient is a single string (the author's UUID
// or number).
func (d *DaemonClient) SendReceipt(ctx context.Context, recipient string, timestamps []int64, typ string) error {
	if recipient == "" || len(timestamps) == 0 {
		return fmt.Errorf("sendReceipt requires a recipient and at least one timestamp")
	}
	params := map[string]any{"recipient": recipient, "targetTimestamp": timestamps}
	if typ != "" {
		params["type"] = typ
	}
	_, err := d.call(ctx, "sendReceipt", params)
	return err
}

// SendTyping sends a typing indicator for a chat (roadmap 4.3):
// stop=true ends it. Groups use groupId, direct chats use recipient;
// Note to Self has no typing.
func (d *DaemonClient) SendTyping(ctx context.Context, chatID string, stop bool) error {
	if chatID == "" {
		return fmt.Errorf("chat id must not be empty")
	}
	params := address(chatID, "")
	if stop {
		params["stop"] = true
	}
	_, err := d.call(ctx, "sendTyping", params)
	return err
}

// GetAttachment fetches one attachment of a chat (roadmap 4.4)
// via the daemon's getAttachment, returning the decoded bytes.
// The daemon returns {data: "<base64>"}.
func (d *DaemonClient) GetAttachment(ctx context.Context, id, chatID string) ([]byte, error) {
	if id == "" {
		return nil, fmt.Errorf("attachment id must not be empty")
	}
	params := map[string]any{"id": id}
	if IsGroupChat(chatID) {
		params["groupId"] = strings.TrimPrefix(chatID, "group:")
	} else if chatID != "" {
		params["recipient"] = chatID
	}
	raw, err := d.callClient(ctx, d.long, "getAttachment", params)
	if err != nil {
		return nil, err
	}
	return decodeData(raw)
}

// SendReaction sends a reaction (roadmap 4.7): one per person
// per message; a new one replaces the old. remove removes it, and then
// emoji must be the one to remove.
func (d *DaemonClient) SendReaction(ctx context.Context, chatID, ownUUID, emoji, targetAuthor string, targetTimestamp int64, remove bool) error {
	if targetTimestamp == 0 {
		return fmt.Errorf("reaction requires a target timestamp")
	}
	if emoji == "" {
		return fmt.Errorf("reaction requires an emoji") // also when removing one
	}
	params := address(chatID, ownUUID)
	params["targetAuthor"] = targetAuthor
	params["targetTimestamp"] = targetTimestamp
	params["emoji"] = emoji
	if remove {
		params["remove"] = true
	}
	_, err := d.call(ctx, "sendReaction", params)
	return err
}

// RemoteDelete deletes one message for everyone (roadmap 4.8).
func (d *DaemonClient) RemoteDelete(ctx context.Context, chatID, ownUUID string, targetTimestamp int64) error {
	if targetTimestamp == 0 {
		return fmt.Errorf("remoteDelete requires a target timestamp")
	}
	params := address(chatID, ownUUID)
	params["targetTimestamp"] = targetTimestamp
	_, err := d.call(ctx, "remoteDelete", params)
	return err
}

// GetAvatar fetches a chat's avatar: a group's own, or for a person the
// contact picture and then the profile picture (most people only have
// the latter). ErrNoAvatar means the daemon says there is none.
func (d *DaemonClient) GetAvatar(ctx context.Context, chatID string) ([]byte, error) {
	if chatID == "" {
		return nil, fmt.Errorf("chat id must not be empty")
	}
	if IsGroupChat(chatID) {
		return d.getAvatar(ctx, "groupId", strings.TrimPrefix(chatID, "group:"))
	}
	data, err := d.getAvatar(ctx, "contact", chatID)
	if err == ErrNoAvatar {
		return d.getAvatar(ctx, "profile", chatID)
	}
	return data, err
}

func (d *DaemonClient) getAvatar(ctx context.Context, kind, id string) ([]byte, error) {
	raw, err := d.call(ctx, "getAvatar", map[string]any{kind: id})
	var rpcErr *RPCError
	if errors.As(err, &rpcErr) && strings.Contains(rpcErr.Message, "Could not find avatar") {
		return nil, ErrNoAvatar
	}
	if err != nil {
		return nil, err
	}
	return decodeData(raw)
}

// decodeData reads the {"data": "<base64>"} answer of getAvatar and
// getAttachment.
func decodeData(raw json.RawMessage) ([]byte, error) {
	var res struct {
		Data []byte `json:"data"`
	}
	if err := json.Unmarshal(raw, &res); err != nil {
		return nil, fmt.Errorf("unparseable data result: %w", err)
	}
	return res.Data, nil
}

// Block sets or clears a block on a chat (roadmap 5.4).
func (d *DaemonClient) Block(ctx context.Context, chatID string, blocked bool) error {
	if chatID == "" {
		return fmt.Errorf("chat id must not be empty")
	}
	method := "block"
	if !blocked {
		method = "unblock"
	}
	_, err := d.call(ctx, method, address(chatID, ""))
	return err
}

// UpdateGroup renames a group or adds members; with no groupId
// it creates a new group (roadmap 5.5) and returns its id.
func (d *DaemonClient) UpdateGroup(ctx context.Context, groupID, name string, members []string) (string, error) {
	params := map[string]any{}
	if groupID != "" {
		params["groupId"] = groupID
	}
	if name != "" {
		params["name"] = name
	}
	if len(members) > 0 {
		params["member"] = members
	}
	raw, err := d.call(ctx, "updateGroup", params)
	if err != nil {
		return "", err
	}
	var res struct {
		GroupID string `json:"groupId"`
	}
	if err := json.Unmarshal(raw, &res); err != nil {
		return groupID, nil
	}
	if res.GroupID != "" {
		return res.GroupID, nil
	}
	return groupID, nil
}

// QuitGroup leaves a group (roadmap 5.5).
func (d *DaemonClient) QuitGroup(ctx context.Context, groupID string) error {
	if groupID == "" {
		return fmt.Errorf("group id must not be empty")
	}
	_, err := d.call(ctx, "quitGroup", map[string]any{"groupId": groupID})
	return err
}

// GetUserStatus looks up a phone number's UUID and registration state.
// Every call asks Signal's servers and is rate limited.
func (d *DaemonClient) GetUserStatus(ctx context.Context, number string) (UserStatus, error) {
	if !validRecipient(number) {
		return UserStatus{}, fmt.Errorf("invalid number %q", number)
	}
	raw, err := d.call(ctx, "getUserStatus", map[string]any{
		"recipient": []string{number},
	})
	if err != nil {
		return UserStatus{}, err
	}
	var list []UserStatus
	if err := json.Unmarshal(raw, &list); err != nil {
		return UserStatus{}, fmt.Errorf("unparseable getUserStatus result: %w", err)
	}
	for _, st := range list {
		if st.Recipient == number || st.Number == number {
			return st, nil
		}
	}
	return UserStatus{}, fmt.Errorf("getUserStatus did not answer for %q", number)
}

// Devices returns the daemon's `listDevices` result.
func (d *DaemonClient) Devices(ctx context.Context) ([]Device, error) {
	raw, err := d.call(ctx, "listDevices", nil)
	if err != nil {
		return nil, err
	}
	var devs []Device
	if err := json.Unmarshal(raw, &devs); err != nil {
		return nil, fmt.Errorf("unparseable listDevices result: %w", err)
	}
	return devs, nil
}

// call issues one JSON-RPC request with the normal timeout.
func (d *DaemonClient) call(ctx context.Context, method string, params map[string]any) (json.RawMessage, error) {
	return d.callClient(ctx, d.http, method, params)
}

// callClient issues one JSON-RPC request with the given client.
func (d *DaemonClient) callClient(ctx context.Context, client *http.Client, method string, params map[string]any) (json.RawMessage, error) {
	reqBody := map[string]any{
		"jsonrpc": "2.0",
		"method":  method,
		"id":      "signal-local-web",
	}
	if params != nil {
		reqBody["params"] = params
	}
	payload, err := json.Marshal(reqBody)
	if err != nil {
		return nil, err
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, d.baseURL+"/api/v1/rpc", strings.NewReader(string(payload)))
	if err != nil {
		return nil, err
	}
	req.Header.Set("Content-Type", "application/json")
	resp, err := client.Do(req)
	if err != nil {
		return nil, fmt.Errorf("signal-cli is not reachable: %w", err)
	}
	defer resp.Body.Close()
	body, err := io.ReadAll(resp.Body)
	if err != nil {
		return nil, err
	}
	var rpcResp struct {
		Result json.RawMessage `json:"result"`
		Error  *struct {
			Code    int    `json:"code"`
			Message string `json:"message"`
		} `json:"error"`
	}
	if err := json.Unmarshal(body, &rpcResp); err != nil {
		return nil, fmt.Errorf("daemon RPC %s: unparseable response: %w", method, err)
	}
	if rpcResp.Error != nil {
		return nil, &RPCError{Method: method, Code: rpcResp.Error.Code, Message: rpcResp.Error.Message}
	}
	if len(rpcResp.Result) == 0 {
		return nil, fmt.Errorf("daemon RPC %s: empty result", method)
	}
	return rpcResp.Result, nil
}

// SubscribeEvents consumes the daemon's /api/v1/events SSE stream and
// passes each envelope to handler together with its event id. It
// reconnects until ctx ends, always with a Last-Event-ID, so that the
// daemon replays what was missed. lastEventID is where to continue; an
// unknown id such as "0" replays everything the daemon kept.
func (d *DaemonClient) SubscribeEvents(ctx context.Context, lastEventID string, handler func(id string, env Envelope)) error {
	if lastEventID == "" {
		lastEventID = "0"
	}
	for ctx.Err() == nil {
		_ = d.streamEvents(ctx, &lastEventID, handler)
		// Daemon not up yet or connection dropped: retry.
		select {
		case <-ctx.Done():
		case <-time.After(2 * time.Second):
		}
	}
	return ctx.Err()
}

// streamEvents reads one SSE connection until it closes, falls silent
// or ctx ends. lastEventID moves on only after an event was handled, so
// one that was cut off halfway is asked for again.
func (d *DaemonClient) streamEvents(ctx context.Context, lastEventID *string, handler func(id string, env Envelope)) error {
	// Ending ctx also ends the read in the goroutine below.
	ctx, cancel := context.WithCancel(ctx)
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, d.baseURL+"/api/v1/events", nil)
	if err != nil {
		return err
	}
	req.Header.Set("Last-Event-ID", *lastEventID)
	resp, err := d.stream.Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return fmt.Errorf("events endpoint returned %s", resp.Status)
	}
	// Read lines in a goroutine so the main loop can give up after
	// eventsIdleTimeout of silence (keep-alives reset the timer).
	lines := make(chan string)
	readErr := make(chan error, 1)
	go func() {
		reader := bufio.NewReader(resp.Body)
		for {
			line, err := reader.ReadString('\n')
			if err != nil {
				readErr <- err
				return
			}
			select {
			case lines <- strings.TrimRight(line, "\r\n"):
			case <-ctx.Done():
				return
			}
		}
	}()
	id := ""
	var dataLines []string
	for {
		timer := time.NewTimer(eventsIdleTimeout)
		select {
		case <-ctx.Done():
			timer.Stop()
			return ctx.Err()
		case <-timer.C:
			return fmt.Errorf("events stream idle for %s", eventsIdleTimeout)
		case err := <-readErr:
			timer.Stop()
			return err
		case line := <-lines:
			timer.Stop()
			switch {
			case line == "":
				if len(dataLines) > 0 {
					if env, ok := parseEnvelope(dataLines); ok {
						handler(id, env)
					} else {
						log.Printf("warning: ignored an event that could not be read")
					}
					if id != "" {
						*lastEventID = id
					}
				}
				id, dataLines = "", nil
			case strings.HasPrefix(line, "id:"):
				id = strings.TrimSpace(line[3:])
			case strings.HasPrefix(line, "data:"):
				dataLines = append(dataLines, strings.TrimPrefix(line[5:], " "))
			}
			// event:, : (keep-alive) and other fields are ignored.
		}
	}
}
