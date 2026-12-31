package config

import (
	"fmt"
	"net"
	"os"
	"regexp"
	"strconv"
	"strings"
	"time"
)

// Config holds all runtime settings, sourced from environment variables.
// Both addresses are intentionally loopback-only: Load refuses to start
// if either would bind or talk to a non-loopback address.
type Config struct {
	Addr         string // web UI bind address
	CLICommand   []string // signal-cli invocation prefix, e.g. flatpak run org.asamk.SignalCli signal-cli
	Account      string // E.164 account for the daemon; empty = setup phase
	CLIDataDir   string // optional --data-dir for signal-cli
	RPCAddr      string // signal-cli daemon --http address (JSON-RPC + SSE)
	StartDaemon  bool   // auto-start the signal-cli daemon subprocess
	CLITimeout   time.Duration
	DataDir      string // web store directory (messages.json)
	Token        string
}

var phoneRe = regexp.MustCompile(`^\+[1-9][0-9]{7,14}$`)

func Load() (*Config, error) {
	c := &Config{
		Addr:        envOr("SIGNAL_WEB_ADDR", "127.0.0.1:8080"),
		CLICommand:  cliCommand(),
		Account:     envOr("SIGNAL_CLI_ACCOUNT", ""),
		CLIDataDir:  envOr("SIGNAL_CLI_DATA_DIR", ""),
		RPCAddr:     envOr("SIGNAL_CLI_HTTP_ADDR", "127.0.0.1:7584"),
		StartDaemon: parseBool(envOr("SIGNAL_CLI_START_DAEMON", "1"), true),
		CLITimeout:  parseDuration(envOr("SIGNAL_CLI_TIMEOUT", "30s"), 30*time.Second),
		DataDir:     envOr("SIGNAL_DATA_DIR", "./data"),
		Token:       os.Getenv("SIGNAL_WEB_TOKEN"),
	}
	if err := c.Validate(); err != nil {
		return nil, err
	}
	return c, nil
}

func (c *Config) Validate() error {
	if err := validateLoopbackAddr("SIGNAL_WEB_ADDR", c.Addr); err != nil {
		return err
	}
	if err := validateLoopbackAddr("SIGNAL_CLI_HTTP_ADDR", c.RPCAddr); err != nil {
		return err
	}
	if len(c.CLICommand) == 0 {
		return fmt.Errorf("SIGNAL_CLI_CMD / SIGNAL_CLI_BIN must not be empty")
	}
	if c.Account != "" && !phoneRe.MatchString(c.Account) {
		return fmt.Errorf("SIGNAL_CLI_ACCOUNT %q is not a valid E.164 number", c.Account)
	}
	if c.CLITimeout <= 0 {
		return fmt.Errorf("SIGNAL_CLI_TIMEOUT must be positive")
	}
	if c.DataDir == "" {
		return fmt.Errorf("SIGNAL_DATA_DIR must not be empty")
	}
	return nil
}

func validateLoopbackAddr(name, addr string) error {
	host, port, err := net.SplitHostPort(addr)
	if err != nil {
		return fmt.Errorf("invalid %s %q: %w", name, addr, err)
	}
	if p, err := strconv.Atoi(port); err != nil || p < 1 || p > 65535 {
		return fmt.Errorf("invalid port in %s %q", name, addr)
	}
	if !isLoopbackHost(host) {
		return fmt.Errorf("%s %q must be loopback (127.0.0.1, ::1 or localhost); refusing to use a non-localhost address", name, addr)
	}
	return nil
}

// isLoopbackHost reports whether host is 127.0.0.1, ::1, or localhost.
func isLoopbackHost(host string) bool {
	if host == "localhost" {
		return true
	}
	ip := net.ParseIP(host)
	return ip != nil && ip.IsLoopback()
}

// cliCommand resolves the signal-cli invocation prefix. The installed
// form here is the Flatpak app, so the default is
// `flatpak run org.asamk.SignalCli signal-cli`. Override with
// SIGNAL_CLI_CMD (whitespace-split, no quoting) or, for a plain
// binary, SIGNAL_CLI_BIN (single token).
func cliCommand() []string {
	if v := os.Getenv("SIGNAL_CLI_CMD"); v != "" {
		return strings.Fields(v)
	}
	if v := os.Getenv("SIGNAL_CLI_BIN"); v != "" {
		return strings.Fields(v)
	}
	return strings.Fields("flatpak run org.asamk.SignalCli signal-cli")
}

func envOr(key, fallback string) string {
	if v := os.Getenv(key); v != "" {
		return v
	}
	return fallback
}

func parseBool(v string, fallback bool) bool {
	switch strings.ToLower(strings.TrimSpace(v)) {
	case "1", "true", "yes", "on":
		return true
	case "0", "false", "no", "off":
		return false
	}
	return fallback
}

func parseDuration(v string, fallback time.Duration) time.Duration {
	if d, err := time.ParseDuration(v); err == nil {
		return d
	}
	return fallback
}
