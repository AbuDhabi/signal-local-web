package signal

import (
	"bufio"
	"context"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"io"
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
		stream:  &http.Client{},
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

func (d *DaemonClient) SendMessage(ctx context.Context, chatID, ownUUID string, req SendRequest) error {
	if chatID == "" {
		return fmt.Errorf("chat id must not be empty")
	}
	if req.Text == "" && len(req.Attachments) == 0 {
		return fmt.Errorf("message must have text or attachments")
	}
	params := map[string]any{}
	if req.Text != "" {
		params["message"] = req.Text
	}
	if len(req.Attachments) > 0 {
		params["attachments"] = req.Attachments
	}
	switch {
	case IsGroupChat(chatID):
		params["groupId"] = strings.TrimPrefix(chatID, "group:")
	case ownUUID != "" && chatID == ownUUID:
		params["noteToSelf"] = true
	default:
		params["recipient"] = []string{chatID}
	}
	if req.Timestamp != 0 {
		params["timestamp"] = req.Timestamp
	}
	if req.EditTimestamp != 0 {
		params["editTimestamp"] = req.EditTimestamp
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
	_, err := d.callClient(ctx, client, "send", params)
	return err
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

// (SendChat replaced by SendMessage above.)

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
	params := map[string]any{}
	if IsGroupChat(chatID) {
		params["groupId"] = strings.TrimPrefix(chatID, "group:")
	} else {
		params["recipient"] = []string{chatID}
	}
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
	raw, err := d.call(ctx, "getAttachment", params)
	if err != nil {
		return nil, err
	}
	var res struct {
		Data string `json:"data"`
	}
	if err := json.Unmarshal(raw, &res); err != nil {
		return nil, fmt.Errorf("unparseable getAttachment result: %w", err)
	}
	return base64.StdEncoding.DecodeString(res.Data)
}

// SendReaction sends a reaction (roadmap 4.7): one per person
// per message; a new one replaces the old, remove removes it.
func (d *DaemonClient) SendReaction(ctx context.Context, chatID, ownUUID, emoji, targetAuthor string, targetTimestamp int64, remove bool) error {
	if targetTimestamp == 0 {
		return fmt.Errorf("reaction requires a target timestamp")
	}
	params := map[string]any{
		"targetAuthor": targetAuthor, "targetTimestamp": targetTimestamp,
	}
	if remove {
		params["remove"] = true
	} else {
		if emoji == "" {
			return fmt.Errorf("reaction requires an emoji")
		}
		params["emoji"] = emoji
	}
	switch {
	case IsGroupChat(chatID):
		params["groupId"] = strings.TrimPrefix(chatID, "group:")
	case ownUUID != "" && chatID == ownUUID:
		params["noteToSelf"] = true
	default:
		params["recipient"] = []string{chatID}
	}
	_, err := d.call(ctx, "sendReaction", params)
	return err
}

// RemoteDelete deletes one message for everyone (roadmap 4.8).
func (d *DaemonClient) RemoteDelete(ctx context.Context, chatID, ownUUID string, targetTimestamp int64) error {
	if targetTimestamp == 0 {
		return fmt.Errorf("remoteDelete requires a target timestamp")
	}
	params := map[string]any{"targetTimestamp": targetTimestamp}
	switch {
	case IsGroupChat(chatID):
		params["groupId"] = strings.TrimPrefix(chatID, "group:")
	case ownUUID != "" && chatID == ownUUID:
		params["noteToSelf"] = true
	default:
		params["recipient"] = []string{chatID}
	}
	_, err := d.call(ctx, "remoteDelete", params)
	return err
}

// GetAvatar fetches a chat's avatar (roadmap 5.1) via the
// daemon's getAvatar, returning the decoded bytes ({data}).
// Groups use groupId; direct chats use contact.
func (d *DaemonClient) GetAvatar(ctx context.Context, chatID string) ([]byte, error) {
	if chatID == "" {
		return nil, fmt.Errorf("chat id must not be empty")
	}
	var params map[string]any
	if IsGroupChat(chatID) {
		params = map[string]any{"groupId": strings.TrimPrefix(chatID, "group:")}
	} else {
		params = map[string]any{"contact": chatID}
	}
	raw, err := d.call(ctx, "getAvatar", params)
	if err != nil {
		return nil, err
	}
	var res struct {
		Data string `json:"data"`
	}
	if err := json.Unmarshal(raw, &res); err != nil {
		return nil, fmt.Errorf("unparseable getAvatar result: %w", err)
	}
	return base64.StdEncoding.DecodeString(res.Data)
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
	params := map[string]any{}
	if IsGroupChat(chatID) {
		params["groupId"] = strings.TrimPrefix(chatID, "group:")
	} else {
		params["recipient"] = []string{chatID}
	}
	_, err := d.call(ctx, method, params)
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

// GetUserStatus looks up a phone number's UUID and registration
// state via the daemon's `getUserStatus`.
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
	var st UserStatus
	if err := json.Unmarshal(raw, &st); err != nil {
		return UserStatus{}, fmt.Errorf("unparseable getUserStatus result: %w", err)
	}
	return st, nil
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
		return nil, fmt.Errorf("daemon RPC %s: %w", method, err)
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
		return nil, fmt.Errorf("daemon RPC %s failed (%d): %s", method, rpcResp.Error.Code, rpcResp.Error.Message)
	}
	if len(rpcResp.Result) == 0 {
		return nil, fmt.Errorf("daemon RPC %s: empty result", method)
	}
	return rpcResp.Result, nil
}

// SubscribeEvents consumes the daemon's /api/v1/events SSE stream and
// forwards each typed envelope to handler. It reconnects (with a
// Last-Event-ID, so the daemon replays missed events) until ctx ends.
func (d *DaemonClient) SubscribeEvents(ctx context.Context, handler func(Envelope)) error {
	// Start with "0" so the first connection replays everything the
	// daemon kept (an unknown id replays all kept events); every
	// connection sends a Last-Event-ID so gaps are replayed.
	lastEventID := "0"
	for {
		if ctx.Err() != nil {
			return ctx.Err()
		}
		err := d.streamEvents(ctx, lastEventID, handler, &lastEventID)
		if ctx.Err() != nil {
			return ctx.Err()
		}
		if err != nil {
			// Daemon not up yet or connection dropped: retry.
			select {
			case <-ctx.Done():
				return ctx.Err()
			case <-time.After(2 * time.Second):
			}
		}
	}
}

// streamEvents reads one SSE connection until it closes or ctx ends.
func (d *DaemonClient) streamEvents(ctx context.Context, lastEventID string, handler func(Envelope), seenID *string) error {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, d.baseURL+"/api/v1/events", nil)
	if err != nil {
		return err
	}
	if lastEventID != "" {
		req.Header.Set("Last-Event-ID", lastEventID)
	}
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
	type lineResult struct {
		line string
		err  error
	}
	lines := make(chan lineResult, 8)
	go func() {
		reader := bufio.NewReader(resp.Body)
		for {
			line, err := reader.ReadString('\n')
			if line != "" {
				lines <- lineResult{line: line}
			}
			if err != nil {
				lines <- lineResult{err: err}
				return
			}
		}
	}()
	var dataLines []string
	flush := func() {
		if len(dataLines) == 0 {
			return
		}
		if env, ok := parseEnvelope(dataLines); ok {
			handler(env)
		}
		dataLines = nil
	}
	timer := time.NewTimer(eventsIdleTimeout)
	defer timer.Stop()
	for {
		select {
		case <-ctx.Done():
			flush()
			return ctx.Err()
		case <-timer.C:
			flush()
			return fmt.Errorf("events stream idle for %s", eventsIdleTimeout)
		case res := <-lines:
			if res.err != nil {
				flush()
				return res.err
			}
			if !timer.Reset(eventsIdleTimeout) {
				// Timer already fired; the select will take the
				// timeout branch on the next iteration.
			}
			line := strings.TrimRight(res.line, "\r\n")
			switch {
			case line == "":
				flush()
			case strings.HasPrefix(line, "id:"):
				*seenID = strings.TrimSpace(line[3:])
			case strings.HasPrefix(line, "data:"):
				dataLines = append(dataLines, strings.TrimSpace(line[5:]))
			case strings.HasPrefix(line, "data"):
				dataLines = append(dataLines, "")
			}
			// event:, : (keep-alive) and other fields are ignored.
		}
	}
}
