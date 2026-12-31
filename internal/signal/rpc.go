package signal

import (
	"bufio"
	"context"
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
}

func NewDaemonClient(rpcAddr string, timeout time.Duration) *DaemonClient {
	return &DaemonClient{
		baseURL: "http://" + rpcAddr,
		http:    &http.Client{Timeout: timeout},
		stream:  &http.Client{},
	}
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

// Send sends a text message via the JSON-RPC `send` method.
// Params use camelCase CLI names: recipient (array), message.
func (d *DaemonClient) Send(ctx context.Context, recipient, text string) error {
	if !validRecipient(recipient) {
		return fmt.Errorf("invalid recipient %q", recipient)
	}
	if strings.TrimSpace(text) == "" {
		return fmt.Errorf("message text must not be empty")
	}
	_, err := d.call(ctx, "send", map[string]any{
		"recipient": []string{recipient},
		"message":   text,
	})
	return err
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

// call issues one JSON-RPC request and returns the raw `result` JSON.
func (d *DaemonClient) call(ctx context.Context, method string, params map[string]any) (json.RawMessage, error) {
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
	resp, err := d.http.Do(req)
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
// forwards each incoming text message to handler. It reconnects (with a
// Last-Event-ID, so the daemon replays missed events) until ctx ends.
func (d *DaemonClient) SubscribeEvents(ctx context.Context, handler func(Message)) error {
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
func (d *DaemonClient) streamEvents(ctx context.Context, lastEventID string, handler func(Message), seenID *string) error {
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
		if msg, ok := parseSSEData(dataLines); ok {
			handler(msg)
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

// parseSSEData decodes one daemon event. The daemon writes
// {"account":..., "envelope":{...}} (JsonReceiveMessageHandler), with
// the text in envelope.dataMessage.message. Only data messages with a
// body are forwarded; sync/receipt/typing envelopes are ignored.
// A JSON-RPC notification wrapper (method/params) is also accepted.
func parseSSEData(lines []string) (Message, bool) {
	joined := strings.Join(lines, "\n")
	var raw map[string]json.RawMessage
	if err := json.Unmarshal([]byte(joined), &raw); err != nil {
		return Message{}, false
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
		return Message{}, false
	}
	var env struct {
		Source       string `json:"source"`
		SourceNumber string `json:"sourceNumber"`
		Timestamp    int64  `json:"timestamp"`
		DataMessage  *struct {
			Timestamp int64  `json:"timestamp"`
			Message   string `json:"message"`
		} `json:"dataMessage"`
	}
	if err := json.Unmarshal(envelopeRaw, &env); err != nil || env.DataMessage == nil || env.DataMessage.Message == "" {
		return Message{}, false
	}
	sender := env.SourceNumber
	if sender == "" {
		sender = env.Source
	}
	if sender == "" {
		return Message{}, false
	}
	ts := env.Timestamp
	if ts == 0 {
		ts = env.DataMessage.Timestamp
	}
	return Message{
		Sender:    sender,
		Text:      env.DataMessage.Message,
		Timestamp: ts,
		Direction: "incoming",
	}, true
}
