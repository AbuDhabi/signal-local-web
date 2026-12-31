package signal

import (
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
	Send(ctx context.Context, recipient, text string) error
	Devices(ctx context.Context) ([]Device, error)
	Register(ctx context.Context, number string) error
	Verify(ctx context.Context, pin string) error
	// SubscribeEvents blocks until ctx ends, forwarding incoming messages.
	SubscribeEvents(ctx context.Context, handler func(Message)) error
	// StartDaemon starts the signal-cli daemon subprocess (no-op if disabled
	// or no account configured). StopDaemon terminates it.
	// DaemonState reports the daemon lifecycle: state ("up", "starting",
	// "exited", "timeout", "disabled", "no_account", "failed") plus a
	// human-readable detail (e.g. the daemon's exit output).
	DaemonState() (state, detail string)
	StartDaemon(ctx context.Context) error
	StopDaemon()
}

type ClientImpl struct {
	rpc    *DaemonClient
	reg    *RegistrationCLI
	command []string // invocation prefix, e.g. flatpak run org.asamk.SignalCli signal-cli
	account string
	dataDir string
	rpcAddr string
	startDaemon bool
	timeout time.Duration

	daemonCmd *exec.Cmd

	daemonMu    sync.Mutex
	daemonState string
	daemonDetail string
}

func NewClient(command []string, account, dataDir, rpcAddr string, startDaemon bool, timeout time.Duration) *ClientImpl {
	return &ClientImpl{
		rpc:    NewDaemonClient(rpcAddr, timeout),
		reg:    NewRegistrationCLI(command, account, dataDir, timeout),
		command: command,
		account: account,
		dataDir: dataDir,
		rpcAddr: rpcAddr,
		startDaemon: startDaemon,
		timeout: timeout,
	}
}

func (c *ClientImpl) Available() bool { return c.rpc.Available() }
func (c *ClientImpl) Send(ctx context.Context, recipient, text string) error {
	return c.rpc.Send(ctx, recipient, text)
}
func (c *ClientImpl) Devices(ctx context.Context) ([]Device, error) {
	return c.rpc.Devices(ctx)
}
func (c *ClientImpl) Register(ctx context.Context, number string) error {
	return c.reg.Register(ctx, number)
}
func (c *ClientImpl) Verify(ctx context.Context, pin string) error {
	return c.reg.Verify(ctx, pin)
}
func (c *ClientImpl) SubscribeEvents(ctx context.Context, handler func(Message)) error {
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

// StartDaemon runs `signal-cli -a <account> [--data-dir <dir>] daemon
// --http <rpcAddr> --no-receive-stdout` and waits for /api/v1/check.
// If the account is empty (setup phase) or starting is disabled, it is
// a no-op; the server then still serves the UI and register/verify.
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
	args := append([]string{}, c.command...)
	args = append(args, "-a", c.account)
	if c.dataDir != "" {
		args = append(args, "--data-dir", c.dataDir)
	}
	args = append(args, "daemon", "--http", c.rpcAddr, "--no-receive-stdout")
	cmd := exec.CommandContext(ctx, args[0], args[1:]...)
	var output bytes.Buffer
	cmd.Stdout = io.MultiWriter(os.Stderr, &output)
	cmd.Stderr = io.MultiWriter(os.Stderr, &output)
	if err := cmd.Start(); err != nil {
		c.setDaemonState("failed", fmt.Sprintf("failed to start daemon: %v", err))
		log.Printf("warning: failed to start signal-cli daemon: %v", err)
		return nil
	}
	c.daemonCmd = cmd
	c.setDaemonState("starting", fmt.Sprintf("starting %s", strings.Join(args, " ")))
	// Wait for /api/v1/check, up to CLITimeout (a Flatpak/Java daemon
	// can take well over 10s to start). A Wait goroutine reports an
	// early exit (e.g. unregistered account) instead of waiting out
	// the deadline.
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
			return nil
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
			return nil
		case <-ctx.Done():
			return nil
		case <-time.After(200 * time.Millisecond):
		}
	}
	c.setDaemonState("timeout", fmt.Sprintf("daemon did not become ready at http://%s within %s", c.rpcAddr, wait))
	log.Printf("warning: signal-cli daemon did not become ready at http://%s within %s", c.rpcAddr, wait)
	return nil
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
}

// Compile-time check that ClientImpl satisfies Client.
var _ Client = (*ClientImpl)(nil)
