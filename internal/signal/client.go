package signal

import (
	"bufio"
	"bytes"
	"context"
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
// send/devices/events, CLI subprocess for register/verify.
type Client interface {
	Available() bool
	// SendMessage sends a message (text, attachments as data
	// URIs, optional quote/edit) to a chat id.
	SendMessage(ctx context.Context, chatID string, req SendRequest) error
	// OwnUUID resolves the local account's UUID via getUserStatus.
	OwnUUID(ctx context.Context) (string, error)
	GetUserStatus(ctx context.Context, number string) (UserStatus, error)
	Contacts(ctx context.Context, allRecipients bool) ([]Contact, error)
	Groups(ctx context.Context) ([]Group, error)
	SendSyncRequest(ctx context.Context) error
	// SendReceipt sends a read receipt for one author's messages.
	SendReceipt(ctx context.Context, recipient string, timestamps []int64, typ string) error
	// SendTyping sends a typing indicator (stop=true ends it).
	SendTyping(ctx context.Context, chatID string, stop bool) error
	// GetAttachment fetches an attachment's bytes by id.
	GetAttachment(ctx context.Context, id, chatID string) ([]byte, error)
	// SendReaction sends (or removes) a reaction to a message.
	SendReaction(ctx context.Context, chatID, emoji, targetAuthor string, targetTimestamp int64, remove bool) error
	// RemoteDelete deletes a message for everyone.
	RemoteDelete(ctx context.Context, chatID string, targetTimestamp int64) error
	// GetAvatar fetches a chat's avatar bytes.
	GetAvatar(ctx context.Context, chatID string) ([]byte, error)
	// Block sets or clears a block on a chat.
	Block(ctx context.Context, chatID string, blocked bool) error
	// UpdateGroup renames/adds members (no groupId creates one).
	UpdateGroup(ctx context.Context, groupID, name string, members []string) (string, error)
	// QuitGroup leaves a group.
	QuitGroup(ctx context.Context, groupID string) error
	Devices(ctx context.Context) ([]Device, error)
	Register(ctx context.Context, number, captcha string) error
	Verify(ctx context.Context, pin string) error
	// RegisteredNumber returns the number most recently registered, or "".
	RegisteredNumber() string
	// SubscribeEvents blocks until ctx ends, forwarding incoming envelopes.
	SubscribeEvents(ctx context.Context, handler func(Envelope)) error
	// StartDaemon starts the signal-cli daemon subprocess (no-op if disabled
	// or no account configured). StopDaemon terminates it.
	// DaemonState reports the daemon lifecycle: state ("up", "starting",
	// "exited", "timeout", "disabled", "no_account", "failed") plus a
	// human-readable detail (e.g. the daemon's exit output).
	DaemonState() (state, detail string)
	StartDaemon(ctx context.Context) error
	StopDaemon()
	// StartLink starts `signal-cli link` (no -a: linking creates the
	// account) and returns the sgnl://linkdevice URI (and, when
	// available, an SVG QR code of it) as soon as they are printed,
	// so the caller can show them for scanning while the subprocess
	// waits for the phone. LinkStatus reports progress:
	// "linking" / "linked" / "failed" / "timeout" / "idle".
	StartLink(name string) (uri, qr string, err error)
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
	account     string
	dataDir     string
	rpcAddr     string
	startDaemon bool
	timeout     time.Duration

	daemonCmd *exec.Cmd

	daemonMu     sync.Mutex
	daemonState  string
	daemonDetail string

	ownMu        sync.Mutex
	ownUUID      string

	linkMu       sync.Mutex
	linkCmd      *exec.Cmd
	linkStatus   LinkStatus
	linkQRActive bool
	linkQRLines  []string
	linkOutMu    sync.Mutex
	linkOut      bytes.Buffer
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
func (c *ClientImpl) SendMessage(ctx context.Context, chatID string, req SendRequest) error {
	ownUUID, _ := c.OwnUUID(ctx)
	return c.rpc.SendMessage(ctx, chatID, ownUUID, req)
}
func (c *ClientImpl) OwnUUID(ctx context.Context) (string, error) {
	c.ownMu.Lock()
	cached := c.ownUUID
	c.ownMu.Unlock()
	if cached != "" {
		return cached, nil
	}
	if c.account == "" {
		return "", fmt.Errorf("no account configured")
	}
	st, err := c.rpc.GetUserStatus(ctx, c.account)
	if err != nil {
		return "", err
	}
	if st.UUID == "" {
		return "", fmt.Errorf("no UUID for account %q", c.account)
	}
	c.ownMu.Lock()
	c.ownUUID = st.UUID
	c.ownMu.Unlock()
	return st.UUID, nil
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
	ownUUID, _ := c.OwnUUID(ctx)
	return c.rpc.SendReaction(ctx, chatID, ownUUID, emoji, targetAuthor, targetTimestamp, remove)
}
func (c *ClientImpl) RemoteDelete(ctx context.Context, chatID string, targetTimestamp int64) error {
	ownUUID, _ := c.OwnUUID(ctx)
	return c.rpc.RemoteDelete(ctx, chatID, ownUUID, targetTimestamp)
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
func (c *ClientImpl) SubscribeEvents(ctx context.Context, handler func(Envelope)) error {
	return c.rpc.SubscribeEvents(ctx, handler)
}

func (c *ClientImpl) setDaemonState(state, detail string) {
	c.daemonMu.Lock()
	defer c.daemonMu.Unlock()
	c.daemonState = state
	c.daemonDetail = detail
}

func (c *ClientImpl) DaemonState() (string, string) {
	c.daemonMu.Lock()
	defer c.daemonMu.Unlock()
	return c.daemonState, c.daemonDetail
}

func (c *ClientImpl) setLinkStatus(status LinkStatus) {
	c.linkMu.Lock()
	defer c.linkMu.Unlock()
	c.linkStatus = status
}

func (c *ClientImpl) LinkStatus() LinkStatus {
	c.linkMu.Lock()
	defer c.linkMu.Unlock()
	return c.linkStatus
}

func (c *ClientImpl) appendLinkOutput(s string) {
	c.linkOutMu.Lock()
	defer c.linkOutMu.Unlock()
	c.linkOut.WriteString(s + "\n")
}

func (c *ClientImpl) linkOutputTail() string {
	c.linkOutMu.Lock()
	defer c.linkOutMu.Unlock()
	s := strings.TrimSpace(c.linkOut.String())
	if len(s) > 500 {
		s = s[len(s)-500:]
	}
	return s
}

// StartLink runs `signal-cli [--data-dir <dir>] link [-n <name>]` in the
// background and returns the device-link URI once it is printed.
// signal-cli waits up to 120s for the phone to scan the QR code / URI,
// so this must not block the HTTP handler: a Wait goroutine records
// the outcome ("linked" / "failed" / "timeout") in LinkStatus.
// For an account that already exists (phone / Signal Desktop), this is
// the correct setup — SMS register/verify is only for a new number.
func (c *ClientImpl) StartLink(name string) (string, string, error) {
	c.linkMu.Lock()
	if c.linkStatus.State == "linking" && c.linkStatus.URI != "" {
		uri, qr := c.linkStatus.URI, c.linkStatus.QR
		c.linkMu.Unlock()
		return uri, qr, nil
	}
	if c.linkStatus.State == "linked" {
		c.linkMu.Unlock()
		return "", "", fmt.Errorf("already linked as %s", c.linkStatus.Account)
	}
	c.linkMu.Unlock()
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
	cmd := exec.Command(args[0], args[1:]...)
	// signal-cli only prints the QR code when it has a terminal
	// (System.console() != nil). Run under a PTY so the QR appears;
	// fall back to plain pipes (URI only) if a PTY is unavailable.
	var pty *ptyPair
	if p, err := openPTY(); err == nil {
		pty = p
		cmd.Stdin = p.slave
		cmd.Stdout = p.slave
		cmd.Stderr = p.slave
	}
	if pty == nil {
		stdout, err := cmd.StdoutPipe()
		if err != nil {
			return "", "", fmt.Errorf("stdout pipe: %w", err)
		}
		stderr, err := cmd.StderrPipe()
		if err != nil {
			return "", "", fmt.Errorf("stderr pipe: %w", err)
		}
		if err := cmd.Start(); err != nil {
			return "", "", fmt.Errorf("failed to start link: %w", err)
		}
		c.linkCmd = cmd
		c.setLinkStatus(LinkStatus{State: "linking", Detail: fmt.Sprintf("starting %s", strings.Join(args, " "))})
		var readers sync.WaitGroup
		readers.Add(2)
		go func() {
			defer readers.Done()
			scanLinkOutput(stdout, c.handleLinkLine)
		}()
		go func() {
			defer readers.Done()
			sc := bufio.NewScanner(stderr)
			sc.Buffer(make([]byte, 64*1024), 1024*1024)
			for sc.Scan() {
				if line := strings.TrimSpace(sc.Text()); line != "" {
					c.appendLinkOutput(line)
				}
			}
		}()
		return c.waitForLinkURI(cmd, &readers)
	}
	if err := cmd.Start(); err != nil {
		pty.master.Close()
		pty.slave.Close()
		return "", "", fmt.Errorf("failed to start link: %w", err)
	}
	pty.slave.Close()
	c.linkCmd = cmd
	c.setLinkStatus(LinkStatus{State: "linking", Detail: fmt.Sprintf("starting %s", strings.Join(args, " "))})
	var readers sync.WaitGroup
	readers.Add(1)
	go func() {
		defer readers.Done()
		scanLinkOutput(pty.master, c.handleLinkLine)
	}()
	return c.waitForLinkURI(cmd, &readers)
}

// waitForLinkURI starts the background Wait/timeout goroutines for a
// link subprocess already started, then waits (up to 45s) for the
// URI to be printed.
func (c *ClientImpl) waitForLinkURI(cmd *exec.Cmd, readers *sync.WaitGroup) (string, string, error) {
	go func() {
		// signal-cli waits 30s for the URI and 120s for the scan;
		// kill a link attempt that outlives both.
		time.Sleep(180 * time.Second)
		st := c.LinkStatus()
		if st.State == "linking" && c.linkCmd != nil && c.linkCmd.Process != nil {
			_ = c.linkCmd.Process.Kill()
		}
	}()
	go func() {
		err := cmd.Wait()
		readers.Wait()
		st := c.LinkStatus()
		if st.State != "linking" {
			return
		}
		if st.Account != "" && err == nil {
			st.State = "linked"
			st.Detail = fmt.Sprintf("linked as %s", st.Account)
			log.Printf("signal-cli link finished: associated with %s", st.Account)
		} else {
			st.State = "failed"
			st.Detail = fmt.Sprintf("link exited: %v", err)
			if tail := c.linkOutputTail(); tail != "" {
				st.Detail += "\n" + tail
			}
			log.Printf("warning: signal-cli link failed: %v", err)
		}
		c.setLinkStatus(st)
	}()

	deadline := time.Now().Add(45 * time.Second)
	for time.Now().Before(deadline) {
		st := c.LinkStatus()
		if st.URI != "" {
			return st.URI, st.QR, nil
		}
		if st.State != "linking" {
			return "", "", fmt.Errorf("link failed before URI: %s", st.Detail)
		}
		time.Sleep(100 * time.Millisecond)
	}
	if c.linkCmd != nil && c.linkCmd.Process != nil {
		_ = c.linkCmd.Process.Kill()
	}
	c.setLinkStatus(LinkStatus{State: "timeout", Detail: "link URI not printed within 45s"})
	return "", "", fmt.Errorf("link URI not printed within 45s")
}

// scanLinkOutput feeds every line of reader to handle.
func scanLinkOutput(reader io.Reader, handle func(string)) {
	sc := bufio.NewScanner(reader)
	sc.Buffer(make([]byte, 64*1024), 1024*1024)
	for sc.Scan() {
		handle(strings.TrimRight(sc.Text(), "\r"))
	}
}

// handleLinkLine records the link URI, the terminal QR block
// (converted to an SVG), and the "Associated with:" result.
func (c *ClientImpl) handleLinkLine(line string) {
	switch line {
	case "\x1b[37;40m": // QR block start (signal-cli LinkCommand)
		c.linkMu.Lock()
		c.linkQRActive = true
		c.linkQRLines = nil
		c.linkMu.Unlock()
		return
	case "\x1b[39;49m": // QR block end
		c.linkMu.Lock()
		c.linkQRActive = false
		lines := c.linkQRLines
		c.linkQRLines = nil
		if qr := halfBlockQRToSVG(lines); qr != "" {
			c.linkStatus.QR = qr
		}
		c.linkMu.Unlock()
		return
	}
	if line == "" {
		return
	}
	c.appendLinkOutput(line)
	c.linkMu.Lock()
	if c.linkQRActive {
		c.linkQRLines = append(c.linkQRLines, line)
		c.linkMu.Unlock()
		return
	}
	if c.linkStatus.URI == "" && strings.Contains(line, "sgnl://") {
		if strings.HasPrefix(line, "sgnl://") {
			c.linkStatus.URI = line
		} else {
			c.linkStatus.URI = line[strings.Index(line, "sgnl://"):]
		}
	}
	if strings.HasPrefix(line, "Associated with:") {
		c.linkStatus.Account = strings.TrimSpace(strings.TrimPrefix(line, "Associated with:"))
	}
	c.linkMu.Unlock()
}

// halfBlockQRToSVG converts signal-cli's half-block terminal QR
// (each character encodes two vertically stacked modules) to an
// SVG image: ' ' = both black, '▀' = upper black, '▄' = lower
// black, '█' = both white.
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
			case '▀':
				grid[2*y][x] = true
			case '▄':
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

// StartDaemon starts `signal-cli -a <account> [--data-dir <dir>] daemon
// --http <rpcAddr> --no-receive-stdout --ignore-stories` in the
// background (returns at once) and restarts it with a growing delay
// if it exits. If the account is empty (setup phase) or starting is
// disabled, it is a no-op; the server then still serves the UI and
// register/verify.
func (c *ClientImpl) StartDaemon(ctx context.Context) error {
	if !c.startDaemon {
		c.setDaemonState("disabled", "start_daemon is false in settings.json")
		return nil
	}
	if c.account == "" {
		c.setDaemonState("no_account", "no account configured in settings.json")
		return nil
	}
	if len(c.command) == 0 {
		c.setDaemonState("failed", "no signal-cli command configured")
		log.Printf("warning: no signal-cli command configured; daemon not started")
		return nil
	}
	if _, err := exec.LookPath(c.command[0]); err != nil {
		c.setDaemonState("failed", fmt.Sprintf("%q not found in PATH", c.command[0]))
		log.Printf("warning: %q not found in PATH; daemon not started", c.command[0])
		return nil
	}
	// Start in the background so the web page loads at once; the
	// loop restarts the daemon with a growing delay if it exits.
	go c.daemonLoop(ctx)
	return nil
}

// daemonLoop starts the daemon, waits for it to exit or time out,
// then retries after a delay that doubles (capped at 30s) and
// resets after a run that reached "up".
func (c *ClientImpl) daemonLoop(ctx context.Context) {
	delay := time.Second
	for {
		if ctx.Err() != nil {
			return
		}
		if c.startDaemonAttempt(ctx) {
			delay = time.Second
		}
		if ctx.Err() != nil {
			return
		}
		select {
		case <-ctx.Done():
			return
		case <-time.After(delay):
		}
		if delay < 30*time.Second {
			delay *= 2
		}
	}
}

// startDaemonAttempt runs one daemon attempt: start the process,
// wait for /api/v1/check up to CLITimeout, then (if it came up)
// wait for it to exit. Returns true only if the daemon reached "up".
func (c *ClientImpl) startDaemonAttempt(ctx context.Context) bool {
	args := dieWithParentPrefix(c.command)
	args = append(args, "-a", c.account)
	if c.dataDir != "" {
		args = append(args, "--data-dir", c.dataDir)
	}
	args = append(args, "daemon", "--http", c.rpcAddr, "--no-receive-stdout", "--ignore-stories")
	cmd := exec.CommandContext(ctx, args[0], args[1:]...)
	var output bytes.Buffer
	cmd.Stdout = io.MultiWriter(os.Stderr, &output)
	cmd.Stderr = io.MultiWriter(os.Stderr, &output)
	if err := cmd.Start(); err != nil {
		c.setDaemonState("failed", fmt.Sprintf("failed to start daemon: %v", err))
		log.Printf("warning: failed to start signal-cli daemon: %v", err)
		return false
	}
	c.daemonCmd = cmd
	c.setDaemonState("starting", fmt.Sprintf("starting %s", strings.Join(args, " ")))
	done := make(chan error, 1)
	go func() { done <- cmd.Wait() }()
	wait := c.timeout
	if wait <= 0 {
		wait = 10 * time.Second
	}
	deadline := time.Now().Add(wait)
	for time.Now().Before(deadline) {
		if c.Available() {
			c.setDaemonState("up", fmt.Sprintf("up at http://%s", c.rpcAddr))
			log.Printf("signal-cli daemon up at http://%s", c.rpcAddr)
			// Stay "up" until the process exits, so a later exit
			// is reported (and restarted by daemonLoop).
			select {
			case err := <-done:
				detail := fmt.Sprintf("daemon exited: %v", err)
				if tail := daemonOutputTail(&output); tail != "" {
					detail += "\n" + tail
				}
				c.setDaemonState("exited", detail)
				log.Printf("warning: signal-cli daemon exited: %v", err)
				return true
			case <-ctx.Done():
				return true
			}
		}
		select {
		case err := <-done:
			detail := fmt.Sprintf("daemon exited: %v", err)
			if tail := daemonOutputTail(&output); tail != "" {
				detail += "\n" + tail
			}
			c.setDaemonState("exited", detail)
			log.Printf("warning: signal-cli daemon exited early: %v", err)
			if tail := daemonOutputTail(&output); tail != "" {
				log.Printf("daemon output: %s", tail)
			}
			return false
		case <-ctx.Done():
			return false
		case <-time.After(200 * time.Millisecond):
		}
	}
	// Not ready within the timeout: kill it and let the loop retry.
	_ = cmd.Process.Kill()
	<-done
	c.setDaemonState("timeout", fmt.Sprintf("daemon did not become ready at http://%s within %s", c.rpcAddr, wait))
	log.Printf("warning: signal-cli daemon did not become ready at http://%s within %s", c.rpcAddr, wait)
	return false
}

// daemonOutputTail returns the last 500 bytes of captured daemon
// output, trimmed — enough to show e.g. "User +… is not registered."
func daemonOutputTail(buf *bytes.Buffer) string {
	s := strings.TrimSpace(buf.String())
	if len(s) > 500 {
		s = s[len(s)-500:]
	}
	return s
}

func (c *ClientImpl) StopDaemon() {
	if c.daemonCmd != nil && c.daemonCmd.Process != nil {
		_ = c.daemonCmd.Process.Kill()
	}
	if c.linkCmd != nil && c.linkCmd.Process != nil {
		_ = c.linkCmd.Process.Kill()
	}
}

// Compile-time check that ClientImpl satisfies Client.
var _ Client = (*ClientImpl)(nil)
