package signal

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"log"
	"os"
	"os/exec"
	"strings"
	"sync"
	"time"
)

// Client is the web server's view of signal-cli: JSON-RPC daemon for
// send/devices/events, CLI subprocess for link/register/verify.
type Client interface {
	Available() bool
	// SetAccount switches to another account (after link or verify) and
	// forgets what belonged to the old one.
	SetAccount(account string)
	// OwnUUID is the local account's UUID as set by SetOwnUUID, or ""
	// while it is not known.
	OwnUUID() string
	SetOwnUUID(uuid string)
	// SendMessage sends a message (text, attachments as data URIs,
	// optional quote/edit) to a chat id and returns its timestamp.
	SendMessage(ctx context.Context, chatID string, req SendRequest) (int64, error)
	// GetUserStatus asks Signal's servers about a number (rate limited).
	GetUserStatus(ctx context.Context, number string) (UserStatus, error)
	Contacts(ctx context.Context, allRecipients bool) ([]Contact, error)
	Groups(ctx context.Context) ([]Group, error)
	SendSyncRequest(ctx context.Context) error
	// SendReceipt sends a read receipt for one author's messages.
	SendReceipt(ctx context.Context, recipient string, timestamps []int64, typ string) error
	// SendTyping sends a typing indicator (stop=true ends it).
	SendTyping(ctx context.Context, chatID string, stop bool) error
	// GetAttachment fetches a received attachment's bytes by id.
	GetAttachment(ctx context.Context, id, chatID string) ([]byte, error)
	// SendReaction sends (or removes) a reaction to a message.
	SendReaction(ctx context.Context, chatID, emoji, targetAuthor string, targetTimestamp int64, remove bool) error
	// RemoteDelete deletes a message for everyone.
	RemoteDelete(ctx context.Context, chatID string, targetTimestamp int64) error
	// GetAvatar fetches a chat's avatar bytes, or ErrNoAvatar.
	GetAvatar(ctx context.Context, chatID string) ([]byte, error)
	// Block sets or clears a block on a chat.
	Block(ctx context.Context, chatID string, blocked bool) error
	// UpdateGroup renames/adds members (no groupID creates one).
	UpdateGroup(ctx context.Context, groupID, name string, members []string) (string, error)
	// QuitGroup leaves a group.
	QuitGroup(ctx context.Context, groupID string) error
	Devices(ctx context.Context) ([]Device, error)
	Register(ctx context.Context, number, captcha string) error
	Verify(ctx context.Context, pin string) error
	// RegisteredNumber returns the number most recently registered, or "".
	RegisteredNumber() string
	// SubscribeEvents blocks until ctx ends, forwarding each envelope
	// with its event id, starting after lastEventID.
	SubscribeEvents(ctx context.Context, lastEventID string, handler func(id string, env Envelope)) error
	// StartDaemon keeps a signal-cli daemon subprocess running (no-op if
	// disabled, no account is configured, or it is running already).
	StartDaemon(ctx context.Context) error
	// StopDaemon ends the daemon and a running link attempt.
	StopDaemon()
	// DaemonState reports the daemon lifecycle: state ("starting", "up",
	// "restarting", "disabled", "no_account", "failed") plus a
	// human-readable detail (e.g. the daemon's last output).
	DaemonState() (state, detail string)
	// StartLink starts `signal-cli link` (no -a: linking creates the
	// account) and returns the sgnl://linkdevice URI (and, when
	// available, an SVG QR code of it) as soon as they are printed,
	// so the caller can show them for scanning while the subprocess
	// waits for the phone. While one is running, it returns the same
	// link again. The daemon pauses meanwhile: signal-cli cannot link an
	// account that is in use.
	StartLink(name string) (uri, qr string, err error)
	// CancelLink ends a running link attempt.
	CancelLink()
	// LinkStatus reports progress: "" / "linking" / "linked" / "failed".
	LinkStatus() LinkStatus
}

// LinkStatus is the progress of a `link` subprocess.
type LinkStatus struct {
	State   string `json:"state"`
	URI     string `json:"uri,omitempty"`
	QR      string `json:"qr,omitempty"` // SVG QR code of URI, when printed
	Account string `json:"account,omitempty"`
	Detail  string `json:"detail,omitempty"`
}

type ClientImpl struct {
	rpc         *DaemonClient
	reg         *RegistrationCLI
	command     []string // invocation prefix, e.g. flatpak run org.asamk.SignalCli
	dataDir     string
	rpcAddr     string
	startDaemon bool
	timeout     time.Duration

	mu            sync.Mutex // guards everything below
	account       string
	ownUUID       string
	daemonLooping bool // the one daemon loop is running
	daemonPaused  bool // a link attempt is running
	daemonCmd     *exec.Cmd
	daemonState   string
	daemonDetail  string
	linkStatus    LinkStatus
	linkCancel    context.CancelFunc
	linkQRActive  bool
	linkQRLines   []string
}

func NewClient(command []string, account, dataDir, rpcAddr string, startDaemon bool, timeout time.Duration) *ClientImpl {
	return &ClientImpl{
		rpc:         NewDaemonClient(rpcAddr, timeout),
		reg:         NewRegistrationCLI(command, account, dataDir, timeout),
		command:     command,
		account:     account,
		dataDir:     dataDir,
		rpcAddr:     rpcAddr,
		startDaemon: startDaemon,
		timeout:     timeout,
	}
}

func (c *ClientImpl) Available() bool { return c.rpc.Available() }

func (c *ClientImpl) SetAccount(account string) {
	c.reg.SetAccount(account)
	c.mu.Lock()
	defer c.mu.Unlock()
	if account == c.account {
		return
	}
	c.account = account
	c.ownUUID = ""
	// A daemon of the old account: the loop starts one for the new.
	if c.daemonCmd != nil {
		_ = c.daemonCmd.Process.Kill()
	}
}

func (c *ClientImpl) OwnUUID() string {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.ownUUID
}

func (c *ClientImpl) SetOwnUUID(uuid string) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.ownUUID = uuid
}

func (c *ClientImpl) SendMessage(ctx context.Context, chatID string, req SendRequest) (int64, error) {
	return c.rpc.SendMessage(ctx, chatID, c.OwnUUID(), req)
}
func (c *ClientImpl) GetUserStatus(ctx context.Context, number string) (UserStatus, error) {
	return c.rpc.GetUserStatus(ctx, number)
}
func (c *ClientImpl) Contacts(ctx context.Context, allRecipients bool) ([]Contact, error) {
	return c.rpc.ListContacts(ctx, allRecipients)
}
func (c *ClientImpl) Groups(ctx context.Context) ([]Group, error) {
	return c.rpc.ListGroups(ctx)
}
func (c *ClientImpl) SendSyncRequest(ctx context.Context) error {
	return c.rpc.SendSyncRequest(ctx)
}
func (c *ClientImpl) SendReceipt(ctx context.Context, recipient string, timestamps []int64, typ string) error {
	return c.rpc.SendReceipt(ctx, recipient, timestamps, typ)
}
func (c *ClientImpl) SendTyping(ctx context.Context, chatID string, stop bool) error {
	return c.rpc.SendTyping(ctx, chatID, stop)
}
func (c *ClientImpl) GetAttachment(ctx context.Context, id, chatID string) ([]byte, error) {
	return c.rpc.GetAttachment(ctx, id, chatID)
}
func (c *ClientImpl) SendReaction(ctx context.Context, chatID, emoji, targetAuthor string, targetTimestamp int64, remove bool) error {
	return c.rpc.SendReaction(ctx, chatID, c.OwnUUID(), emoji, targetAuthor, targetTimestamp, remove)
}
func (c *ClientImpl) RemoteDelete(ctx context.Context, chatID string, targetTimestamp int64) error {
	return c.rpc.RemoteDelete(ctx, chatID, c.OwnUUID(), targetTimestamp)
}
func (c *ClientImpl) GetAvatar(ctx context.Context, chatID string) ([]byte, error) {
	return c.rpc.GetAvatar(ctx, chatID)
}
func (c *ClientImpl) Block(ctx context.Context, chatID string, blocked bool) error {
	return c.rpc.Block(ctx, chatID, blocked)
}
func (c *ClientImpl) UpdateGroup(ctx context.Context, groupID, name string, members []string) (string, error) {
	return c.rpc.UpdateGroup(ctx, groupID, name, members)
}
func (c *ClientImpl) QuitGroup(ctx context.Context, groupID string) error {
	return c.rpc.QuitGroup(ctx, groupID)
}
func (c *ClientImpl) Devices(ctx context.Context) ([]Device, error) {
	return c.rpc.Devices(ctx)
}
func (c *ClientImpl) Register(ctx context.Context, number, captcha string) error {
	return c.reg.Register(ctx, number, captcha)
}
func (c *ClientImpl) Verify(ctx context.Context, pin string) error {
	return c.reg.Verify(ctx, pin)
}
func (c *ClientImpl) RegisteredNumber() string { return c.reg.RegisteredNumber() }
func (c *ClientImpl) SubscribeEvents(ctx context.Context, lastEventID string, handler func(id string, env Envelope)) error {
	return c.rpc.SubscribeEvents(ctx, lastEventID, handler)
}

func (c *ClientImpl) LinkStatus() LinkStatus {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.linkStatus
}

func (c *ClientImpl) CancelLink() {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.linkCancel != nil {
		c.linkCancel()
	}
}

// StartLink runs `signal-cli [--data-dir <dir>] link [-n <name>]` in the
// background and returns the device-link URI once it is printed.
// signal-cli waits up to 120s for the phone to scan it, so this does
// not wait for the end: runLink records the outcome in LinkStatus.
// For an account that already exists (phone / Signal Desktop), this is
// the correct setup — SMS register/verify is only for a new number.
func (c *ClientImpl) StartLink(name string) (string, string, error) {
	if len(c.command) == 0 {
		return "", "", fmt.Errorf("no signal-cli command configured")
	}
	if _, err := exec.LookPath(c.command[0]); err != nil {
		return "", "", fmt.Errorf("%q not found in PATH", c.command[0])
	}
	args := dieWithParentPrefix(c.command)
	if c.dataDir != "" {
		args = append(args, "--data-dir", c.dataDir)
	}
	args = append(args, "link")
	if name != "" {
		args = append(args, "-n", name)
	}
	c.mu.Lock()
	if c.linkStatus.State != "linking" {
		// signal-cli waits 30s for the URI and 120s for the scan; end an
		// attempt that outlives both.
		ctx, cancel := context.WithTimeout(context.Background(), 180*time.Second)
		c.linkStatus = LinkStatus{State: "linking"}
		c.linkCancel = cancel
		c.linkQRActive, c.linkQRLines = false, nil
		go c.runLink(ctx, cancel, args)
	}
	c.mu.Unlock()

	deadline := time.Now().Add(45 * time.Second)
	for time.Now().Before(deadline) {
		st := c.LinkStatus()
		if st.URI != "" {
			return st.URI, st.QR, nil
		}
		if st.State != "linking" {
			return "", "", fmt.Errorf("link failed: %s", st.Detail)
		}
		time.Sleep(100 * time.Millisecond)
	}
	c.CancelLink()
	return "", "", fmt.Errorf("signal-cli did not print a link within 45s")
}

// runLink runs one link attempt to its end.
func (c *ClientImpl) runLink(ctx context.Context, cancel context.CancelFunc, args []string) {
	defer cancel()
	c.pauseDaemon()
	var output tailBuffer
	lines := &lineWriter{handle: func(line string) { c.handleLinkLine(line, &output) }}
	err := runInTerminal(ctx, args, lines)
	if ctx.Err() != nil {
		err = errors.New("cancelled, or not scanned in time")
	}

	c.mu.Lock()
	defer c.mu.Unlock()
	c.daemonPaused = false
	if c.linkStatus.Account != "" && err == nil {
		c.linkStatus.State = "linked"
		log.Printf("signal-cli link finished: associated with %s", c.linkStatus.Account)
		return
	}
	detail := output.String()
	if detail == "" {
		detail = fmt.Sprint(err)
	}
	c.linkStatus = LinkStatus{State: "failed", Detail: detail}
	log.Printf("warning: signal-cli link failed: %v", err)
}

// runInTerminal runs a command and writes all its output to out.
// signal-cli only prints the QR code when it has a terminal
// (System.console() != nil), so it gets a pseudo-terminal; without one
// (other platforms) only the URI appears.
func runInTerminal(ctx context.Context, args []string, out io.Writer) error {
	cmd := exec.CommandContext(ctx, args[0], args[1:]...)
	pty, err := openPTY()
	if err != nil {
		cmd.Stdout, cmd.Stderr = out, out
		return cmd.Run()
	}
	defer pty.master.Close()
	cmd.Stdin, cmd.Stdout, cmd.Stderr = pty.slave, pty.slave, pty.slave
	err = cmd.Start()
	pty.slave.Close()
	if err != nil {
		return err
	}
	read := make(chan struct{})
	go func() {
		defer close(read)
		_, _ = io.Copy(out, pty.master)
	}()
	err = cmd.Wait()
	// The read ends when nobody has the terminal open any more.
	select {
	case <-read:
	case <-time.After(2 * time.Second):
	}
	return err
}

// lineWriter passes on complete lines, without line endings.
type lineWriter struct {
	handle func(string)
	rest   []byte
}

func (w *lineWriter) Write(p []byte) (int, error) {
	w.rest = append(w.rest, p...)
	for {
		i := bytes.IndexByte(w.rest, '\n')
		if i < 0 {
			return len(p), nil
		}
		w.handle(strings.TrimRight(string(w.rest[:i]), "\r"))
		w.rest = w.rest[i+1:]
	}
}

// tailBuffer keeps the last part of what is written to it.
type tailBuffer struct {
	mu  sync.Mutex
	buf []byte
}

func (t *tailBuffer) Write(p []byte) (int, error) {
	t.mu.Lock()
	defer t.mu.Unlock()
	t.buf = append(t.buf, p...)
	if len(t.buf) > 500 {
		t.buf = append([]byte(nil), t.buf[len(t.buf)-500:]...)
	}
	return len(p), nil
}

func (t *tailBuffer) String() string {
	t.mu.Lock()
	defer t.mu.Unlock()
	return strings.ToValidUTF8(strings.TrimSpace(string(t.buf)), "")
}

// handleLinkLine records the link URI, the terminal QR block
// (converted to an SVG), and the "Associated with:" result. Anything
// else goes to output, to explain a failure.
func (c *ClientImpl) handleLinkLine(line string, output io.Writer) {
	c.mu.Lock()
	defer c.mu.Unlock()
	switch {
	case line == "\x1b[37;40m": // QR block start (signal-cli LinkCommand)
		c.linkQRActive, c.linkQRLines = true, nil
	case line == "\x1b[39;49m": // QR block end
		c.linkStatus.QR = halfBlockQRToSVG(c.linkQRLines)
		c.linkQRActive, c.linkQRLines = false, nil
	case c.linkQRActive:
		c.linkQRLines = append(c.linkQRLines, line)
	case strings.Contains(line, "sgnl://"):
		c.linkStatus.URI = strings.TrimSpace(line[strings.Index(line, "sgnl://"):])
	case strings.HasPrefix(line, "Associated with:"):
		c.linkStatus.Account = strings.TrimSpace(strings.TrimPrefix(line, "Associated with:"))
	default:
		fmt.Fprintln(output, line)
	}
}

// halfBlockQRToSVG converts signal-cli's half-block terminal QR
// (each character encodes two vertically stacked modules) to an
// SVG image. It is drawn white on black, so a half block is the white
// half: ' ' = both black, '▄' = upper black, '▀' = lower black,
// '█' = both white.
func halfBlockQRToSVG(lines []string) string {
	if len(lines) == 0 {
		return ""
	}
	rows := [][]rune{}
	for _, line := range lines {
		r := []rune(line)
		if len(r) == 0 {
			return ""
		}
		rows = append(rows, r)
	}
	cols := len(rows[0])
	for _, r := range rows {
		if len(r) != cols {
			return ""
		}
	}
	height := 2*len(rows) - 1 // QR dimensions are odd
	grid := make([][]bool, height)
	for i := range grid {
		grid[i] = make([]bool, cols)
	}
	for y, r := range rows {
		for x, ch := range r {
			switch ch {
			case ' ':
				grid[2*y][x] = true
				if 2*y+1 < height {
					grid[2*y+1][x] = true
				}
			case '▄':
				grid[2*y][x] = true
			case '▀':
				if 2*y+1 < height {
					grid[2*y+1][x] = true
				}
			}
		}
	}
	scale := 10
	quiet := 4
	w := (cols + 2*quiet) * scale
	h := (height + 2*quiet) * scale
	var b strings.Builder
	fmt.Fprintf(&b, `<svg xmlns="http://www.w3.org/2000/svg" width="320" height="320" viewBox="0 0 %d %d">`, w, h)
	fmt.Fprintf(&b, `<rect width="%d" height="%d" fill="#ffffff"/>`, w, h)
	for y := 0; y < height; y++ {
		for x := 0; x < cols; x++ {
			if grid[y][x] {
				fmt.Fprintf(&b, `<rect x="%d" y="%d" width="%d" height="%d" fill="#000000"/>`, (x+quiet)*scale, (y+quiet)*scale, scale, scale)
			}
		}
	}
	b.WriteString("</svg>")
	return b.String()
}

// dieWithParentPrefix copies command, inserting --die-with-parent
// after `flatpak run` so the Flatpak wrapper kills the real
// signal-cli process when this server exits — even on kill -9.
// Non-flatpak invocations are returned unchanged.
func dieWithParentPrefix(command []string) []string {
	if len(command) >= 2 && command[0] == "flatpak" && command[1] == "run" {
		out := make([]string, 0, len(command)+1)
		out = append(out, command[0], command[1], "--die-with-parent")
		out = append(out, command[2:]...)
		return out
	}
	return append([]string{}, command...)
}

func (c *ClientImpl) setDaemonState(state, detail string) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.daemonState, c.daemonDetail = state, detail
}

func (c *ClientImpl) DaemonState() (string, string) {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.daemonState, c.daemonDetail
}

// pauseDaemon stops the daemon and waits for it to end. The loop starts
// it again once daemonPaused is false.
func (c *ClientImpl) pauseDaemon() {
	for deadline := time.Now().Add(5 * time.Second); time.Now().Before(deadline); time.Sleep(50 * time.Millisecond) {
		c.mu.Lock()
		c.daemonPaused = true
		cmd := c.daemonCmd
		if cmd != nil {
			_ = cmd.Process.Kill()
		}
		c.mu.Unlock()
		if cmd == nil {
			return
		}
	}
}

// StartDaemon keeps `signal-cli -a <account> [--data-dir <dir>] daemon
// --http <rpcAddr> --no-receive-stdout --ignore-stories` running in the
// background (returns at once), with a growing delay between restarts.
// If the account is empty (setup phase) or starting is disabled, it is
// a no-op; the server then still serves the UI and register/verify.
func (c *ClientImpl) StartDaemon(ctx context.Context) error {
	c.mu.Lock()
	defer c.mu.Unlock()
	switch {
	case c.daemonLooping:
		return nil
	case !c.startDaemon:
		c.daemonState, c.daemonDetail = "disabled", "start_daemon is false in settings.json"
		return nil
	case c.account == "":
		c.daemonState, c.daemonDetail = "no_account", "no account configured in settings.json"
		return nil
	case len(c.command) == 0:
		c.daemonState, c.daemonDetail = "failed", "no signal-cli command configured"
		log.Printf("warning: no signal-cli command configured; daemon not started")
		return nil
	}
	if _, err := exec.LookPath(c.command[0]); err != nil {
		c.daemonState, c.daemonDetail = "failed", fmt.Sprintf("%q not found in PATH", c.command[0])
		log.Printf("warning: %q not found in PATH; daemon not started", c.command[0])
		return nil
	}
	c.daemonLooping = true
	c.daemonState, c.daemonDetail = "starting", ""
	go c.daemonLoop(ctx)
	return nil
}

// daemonLoop runs the daemon again and again until ctx ends. The delay
// between runs doubles (capped at 30s) and resets after a run that
// reached "up".
func (c *ClientImpl) daemonLoop(ctx context.Context) {
	defer func() {
		c.mu.Lock()
		c.daemonLooping = false
		c.mu.Unlock()
	}()
	delay := time.Second
	for ctx.Err() == nil {
		if c.runDaemon(ctx) {
			delay = time.Second
		}
		select {
		case <-ctx.Done():
		case <-time.After(delay):
		}
		if delay < 30*time.Second {
			delay *= 2
		}
	}
}

// runDaemon runs the daemon once, until it ends or fails to come up
// within the timeout. Returns whether it reached "up" (or was paused).
func (c *ClientImpl) runDaemon(ctx context.Context) bool {
	args := dieWithParentPrefix(c.command)
	var output tailBuffer

	c.mu.Lock()
	if c.daemonPaused {
		c.mu.Unlock()
		return true
	}
	args = append(args, "-a", c.account)
	if c.dataDir != "" {
		args = append(args, "--data-dir", c.dataDir)
	}
	args = append(args, "daemon", "--http", c.rpcAddr, "--no-receive-stdout", "--ignore-stories")
	cmd := exec.CommandContext(ctx, args[0], args[1:]...)
	out := io.MultiWriter(os.Stderr, &output)
	cmd.Stdout, cmd.Stderr = out, out
	if err := cmd.Start(); err != nil {
		c.daemonState, c.daemonDetail = "restarting", fmt.Sprintf("failed to start daemon: %v", err)
		c.mu.Unlock()
		log.Printf("warning: failed to start signal-cli daemon: %v", err)
		return false
	}
	c.daemonCmd = cmd
	c.mu.Unlock()

	done := make(chan error, 1)
	go func() {
		err := cmd.Wait()
		c.mu.Lock()
		c.daemonCmd = nil
		c.mu.Unlock()
		done <- err
	}()
	wait := c.timeout
	if wait <= 0 {
		wait = 10 * time.Second
	}
	deadline := time.After(wait)
	poll := time.NewTicker(200 * time.Millisecond)
	defer poll.Stop()
	up := false
	for {
		select {
		case err := <-done:
			if ctx.Err() != nil {
				return up
			}
			detail := fmt.Sprintf("signal-cli ended: %v", err)
			if tail := output.String(); tail != "" {
				detail += "\n" + tail
			}
			c.setDaemonState("restarting", detail)
			log.Printf("warning: signal-cli daemon ended: %v", err)
			return up
		case <-deadline:
			if !up {
				_ = cmd.Process.Kill()
				<-done
				detail := fmt.Sprintf("signal-cli did not become ready at http://%s within %s", c.rpcAddr, wait)
				c.setDaemonState("restarting", detail)
				log.Printf("warning: %s", detail)
				return false
			}
		case <-poll.C:
			if !up && c.Available() {
				up = true
				poll.Stop()
				c.setDaemonState("up", fmt.Sprintf("up at http://%s", c.rpcAddr))
				log.Printf("signal-cli daemon up at http://%s", c.rpcAddr)
			}
		}
	}
}

func (c *ClientImpl) StopDaemon() {
	c.CancelLink()
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.daemonCmd != nil {
		_ = c.daemonCmd.Process.Kill()
	}
}

// Compile-time check that ClientImpl satisfies Client.
var _ Client = (*ClientImpl)(nil)
