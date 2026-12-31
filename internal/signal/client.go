package signal

import (
	"context"
	"log"
	"os"
	"os/exec"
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

// StartDaemon runs `signal-cli -a <account> [--data-dir <dir>] daemon
// --http <rpcAddr> --no-receive-stdout` and waits for /api/v1/check.
// If the account is empty (setup phase) or starting is disabled, it is
// a no-op; the server then still serves the UI and register/verify.
func (c *ClientImpl) StartDaemon(ctx context.Context) error {
	if !c.startDaemon || c.account == "" {
		return nil
	}
	if len(c.command) == 0 {
		log.Printf("warning: no signal-cli command configured; daemon not started")
		return nil
	}
	if _, err := exec.LookPath(c.command[0]); err != nil {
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
	cmd.Stdout = os.Stderr
	cmd.Stderr = os.Stderr
	if err := cmd.Start(); err != nil {
		log.Printf("warning: failed to start signal-cli daemon: %v", err)
		return nil
	}
	c.daemonCmd = cmd
	// Wait up to 10s for the daemon to answer /api/v1/check.
	deadline := time.Now().Add(10 * time.Second)
	for time.Now().Before(deadline) {
		if c.Available() {
			log.Printf("signal-cli daemon up at http://%s", c.rpcAddr)
			return nil
		}
		if cmd.ProcessState != nil && cmd.ProcessState.Exited() {
			log.Printf("warning: signal-cli daemon exited early; check its output above")
			return nil
		}
		select {
		case <-ctx.Done():
			return nil
		case <-time.After(200 * time.Millisecond):
		}
	}
	log.Printf("warning: signal-cli daemon did not become ready at http://%s within 10s", c.rpcAddr)
	return nil
}

func (c *ClientImpl) StopDaemon() {
	if c.daemonCmd != nil && c.daemonCmd.Process != nil {
		_ = c.daemonCmd.Process.Kill()
	}
}

// Compile-time check that ClientImpl satisfies Client.
var _ Client = (*ClientImpl)(nil)
