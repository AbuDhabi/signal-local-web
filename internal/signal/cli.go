package signal

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"os/exec"
	"regexp"
	"strings"
	"sync"
	"time"
)

// RegistrationCLI runs the signal-cli CLI subprocess for the two
// operations that the JSON-RPC daemon does not offer for a single
// account: register and verify. The current signal-cli (AsamK, v0.14.x)
// has no --json/--store flags: the account is selected with `-a` and
// the data directory with `--data-dir`. Register is
// `signal-cli -a <number> register`, verify is
// `signal-cli -a <account> verify <code>`.
// See the local checkout's man/signal-cli.1.adoc.
type RegistrationCLI struct {
	Command []string // invocation prefix, e.g. flatpak run org.asamk.SignalCli
	DataDir string
	Timeout time.Duration

	mu             sync.Mutex
	account        string // configured account, used for verify when nothing was registered
	lastRegistered string // number most recently registered via Register
}

func NewRegistrationCLI(command []string, account, dataDir string, timeout time.Duration) *RegistrationCLI {
	return &RegistrationCLI{Command: command, account: account, DataDir: dataDir, Timeout: timeout}
}

// Register runs `signal-cli -a <number> register` (with --captcha
// when a captcha token is supplied). On success it remembers the
// number so Verify can use it without a settings edit.
func (c *RegistrationCLI) Register(ctx context.Context, number, captcha string) error {
	if !validRecipient(number) {
		return fmt.Errorf("invalid number %q", number)
	}
	args := []string{"register"}
	if captcha != "" {
		// An option of register, so it comes after it.
		args = append(args, "--captcha", captcha)
	}
	// register selects the account itself with -a; no --number flag exists.
	if _, err := c.run(ctx, number, args...); err != nil {
		return err
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	c.lastRegistered = number
	return nil
}

// RegisteredNumber returns the number most recently registered, or "".
func (c *RegistrationCLI) RegisteredNumber() string {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.lastRegistered
}

// SetAccount changes the configured account.
func (c *RegistrationCLI) SetAccount(account string) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.account = account
}

func (c *RegistrationCLI) Verify(ctx context.Context, pin string) error {
	c.mu.Lock()
	account := c.lastRegistered
	if account == "" {
		account = c.account
	}
	c.mu.Unlock()
	if account == "" {
		return errors.New("no account configured in settings.json")
	}
	if !regexp.MustCompile(`^[0-9]{4,8}$`).MatchString(pin) {
		return errors.New("verification code must be 4-8 digits")
	}
	_, err := c.run(ctx, account, "verify", pin)
	return err
}

// run executes `signal-cli -a <account> [--data-dir <dir>] <args...>`.
func (c *RegistrationCLI) run(ctx context.Context, account string, args ...string) ([]byte, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	if c.Timeout > 0 {
		var cancel context.CancelFunc
		ctx, cancel = context.WithTimeout(ctx, c.Timeout)
		defer cancel()
	}
	full := append([]string{}, c.Command...)
	full = append(full, "-a", account)
	if c.DataDir != "" {
		full = append(full, "--data-dir", c.DataDir)
	}
	full = append(full, args...)
	cmd := exec.CommandContext(ctx, full[0], full[1:]...)
	var stdout, stderr bytes.Buffer
	cmd.Stdout = &stdout
	cmd.Stderr = &stderr
	if err := cmd.Run(); err != nil {
		detail := strings.TrimSpace(stderr.String())
		if detail == "" {
			detail = strings.TrimSpace(stdout.String())
		}
		if detail != "" {
			return nil, fmt.Errorf("signal-cli %s failed: %s", strings.Join(args, " "), detail)
		}
		return nil, fmt.Errorf("signal-cli %s failed: %w", strings.Join(args, " "), err)
	}
	return stdout.Bytes(), nil
}

func validRecipient(s string) bool {
	return regexp.MustCompile(`^\+[1-9][0-9]{7,14}$`).MatchString(s)
}
