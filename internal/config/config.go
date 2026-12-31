package config

import (
	"bytes"
	"encoding/json"
	"fmt"
	"net"
	"os"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"time"
)

// Config holds all runtime settings, loaded from ~/.signal/settings.json.
// Both addresses are intentionally loopback-only: Load refuses to start
// if either would bind or talk to a non-loopback address.
type Config struct {
	SettingsPath string   // path of the settings file that produced this config
	Addr         string   // web UI bind address
	CLICommand   []string // signal-cli invocation prefix, e.g. flatpak run org.asamk.SignalCli
	Account      string   // E.164 account for the daemon; empty = setup phase
	CLIDataDir   string   // optional --data-dir for signal-cli
	RPCAddr      string   // signal-cli daemon --http address (JSON-RPC + SSE)
	StartDaemon  bool     // auto-start the signal-cli daemon subprocess
	CLITimeout   time.Duration
	DataDir      string // web store directory (messages.json)
	Token        string
}

// Settings is the on-disk JSON representation of the settings file.
// Pointer fields let Load distinguish an absent key (keep the default)
// from an explicitly set value, including empty strings and false.
// See settings.example.json for the file format.
type Settings struct {
	WebAddr     *string `json:"web_addr,omitempty"`
	CLICommand  *string `json:"cli_command,omitempty"`
	Account     *string `json:"account,omitempty"`
	CLIDataDir  *string `json:"cli_data_dir,omitempty"`
	CLIHTTPAddr *string `json:"cli_http_addr,omitempty"`
	StartDaemon *bool   `json:"start_daemon,omitempty"`
	CLITimeout  *string `json:"cli_timeout,omitempty"`
	DataDir     *string `json:"data_dir,omitempty"`
	WebToken    *string `json:"web_token,omitempty"`
}

var phoneRe = regexp.MustCompile(`^\+[1-9][0-9]{7,14}$`)

// DefaultSettings returns the settings written when no settings file
// (or no ~/.signal directory) exists yet.
func DefaultSettings() Settings {
	return Settings{
		WebAddr:     strPtr("127.0.0.1:8080"),
		CLICommand:  strPtr("flatpak run org.asamk.SignalCli"),
		Account:     strPtr(""),
		CLIDataDir:  strPtr(""),
		CLIHTTPAddr: strPtr("127.0.0.1:7584"),
		StartDaemon: boolPtr(true),
		CLITimeout:  strPtr("30s"),
		DataDir:     strPtr("./data"),
		WebToken:    strPtr(""),
	}
}

// DefaultSettingsPath returns ~/.signal/settings.json for the current user.
func DefaultSettingsPath() (string, error) {
	home, err := os.UserHomeDir()
	if err != nil {
		return "", fmt.Errorf("home directory: %w", err)
	}
	return filepath.Join(home, ".signal", "settings.json"), nil
}

// Load reads ~/.signal/settings.json. If the file (or its directory)
// does not exist, it is created with defaults and those defaults are
// used. An existing file is used as-is, with any missing keys filled
// from the defaults.
func Load() (*Config, error) {
	path, err := DefaultSettingsPath()
	if err != nil {
		return nil, err
	}
	return LoadFrom(path)
}

// LoadFrom reads the settings file at path, creating it (and its
// parent directory) with defaults when it does not exist.
func LoadFrom(path string) (*Config, error) {
	if path == "" {
		return nil, fmt.Errorf("settings path must not be empty")
	}
	settings := DefaultSettings()
	data, err := os.ReadFile(path)
	switch {
	case err == nil:
		if len(data) == 0 {
			// Treat an empty file as missing: write defaults.
			if err := writeSettings(path, DefaultSettings()); err != nil {
				return nil, err
			}
			data = nil
		} else {
			var loaded Settings
			dec := json.NewDecoder(bytes.NewReader(data))
			dec.DisallowUnknownFields()
			if err := dec.Decode(&loaded); err != nil {
				return nil, fmt.Errorf("parse %s: %w", path, err)
			}
			settings = mergeSettings(settings, loaded)
		}
	case os.IsNotExist(err):
		if err := writeSettings(path, DefaultSettings()); err != nil {
			return nil, err
		}
	default:
		return nil, fmt.Errorf("read %s: %w", path, err)
	}
	cfg, err := settings.toConfig(path)
	if err != nil {
		return nil, err
	}
	if err := cfg.Validate(); err != nil {
		return nil, err
	}
	return cfg, nil
}

// SaveAccount writes account into the settings file, preserving any
// other explicitly set values already present. Used after a link or
// verify so the daemon can start without editing the file by hand.
// The caller should also set cfg.Account in memory.
func (c *Config) SaveAccount(account string) error {
	if c.SettingsPath == "" {
		return fmt.Errorf("no settings path")
	}
	if account == "" || !phoneRe.MatchString(account) {
		return fmt.Errorf("account %q is not a valid E.164 number", account)
	}
	settings := DefaultSettings()
	if data, err := os.ReadFile(c.SettingsPath); err == nil && len(data) > 0 {
		var loaded Settings
		dec := json.NewDecoder(bytes.NewReader(data))
		dec.DisallowUnknownFields()
		if err := dec.Decode(&loaded); err != nil {
			return fmt.Errorf("parse %s: %w", c.SettingsPath, err)
		}
		settings = mergeSettings(settings, loaded)
	} else if err != nil && !os.IsNotExist(err) {
		return fmt.Errorf("read %s: %w", c.SettingsPath, err)
	}
	settings.Account = strPtr(account)
	return writeSettings(c.SettingsPath, settings)
}

// mergeSettings overlays every explicitly set field of over onto base.
func mergeSettings(base, over Settings) Settings {
	if over.WebAddr != nil {
		base.WebAddr = over.WebAddr
	}
	if over.CLICommand != nil {
		base.CLICommand = over.CLICommand
	}
	if over.Account != nil {
		base.Account = over.Account
	}
	if over.CLIDataDir != nil {
		base.CLIDataDir = over.CLIDataDir
	}
	if over.CLIHTTPAddr != nil {
		base.CLIHTTPAddr = over.CLIHTTPAddr
	}
	if over.StartDaemon != nil {
		base.StartDaemon = over.StartDaemon
	}
	if over.CLITimeout != nil {
		base.CLITimeout = over.CLITimeout
	}
	if over.DataDir != nil {
		base.DataDir = over.DataDir
	}
	if over.WebToken != nil {
		base.WebToken = over.WebToken
	}
	return base
}

func (s Settings) toConfig(path string) (*Config, error) {
	timeout, err := time.ParseDuration(strOr(s.CLITimeout, "30s"))
	if err != nil {
		return nil, fmt.Errorf("cli_timeout %q: %w", strOr(s.CLITimeout, "30s"), err)
	}
	// The Flatpak app's metadata sets command=signal-cli, so
	// `flatpak run org.asamk.SignalCli` already launches signal-cli;
	// a trailing "signal-cli" token would be parsed as an invalid
	// subcommand. Drop it from settings written with the old default.
	cmd := strings.Fields(strOr(s.CLICommand, ""))
	if len(cmd) == 4 && cmd[0] == "flatpak" && cmd[1] == "run" && cmd[3] == "signal-cli" {
		cmd = cmd[:3]
	}
	return &Config{
		SettingsPath: path,
		Addr:         strOr(s.WebAddr, "127.0.0.1:8080"),
		CLICommand:   cmd,
		Account:      strOr(s.Account, ""),
		CLIDataDir:   strOr(s.CLIDataDir, ""),
		RPCAddr:      strOr(s.CLIHTTPAddr, "127.0.0.1:7584"),
		StartDaemon:  boolOr(s.StartDaemon, true),
		CLITimeout:   timeout,
		DataDir:      strOr(s.DataDir, "./data"),
		Token:        strOr(s.WebToken, ""),
	}, nil
}

// writeSettings creates the parent directory and writes settings as
// indented JSON, mode 0600, via a temp file + rename.
func writeSettings(path string, settings Settings) error {
	if dir := filepath.Dir(path); dir != "" && dir != "." {
		if err := os.MkdirAll(dir, 0o700); err != nil {
			return fmt.Errorf("create %s: %w", dir, err)
		}
	}
	data, err := json.MarshalIndent(settings, "", "  ")
	if err != nil {
		return fmt.Errorf("encode settings: %w", err)
	}
	tmp := path + ".tmp"
	if err := os.WriteFile(tmp, data, 0o600); err != nil {
		return fmt.Errorf("write %s: %w", tmp, err)
	}
	if err := os.Rename(tmp, path); err != nil {
		return fmt.Errorf("rename %s to %s: %w", tmp, path, err)
	}
	return nil
}

func (c *Config) Validate() error {
	if err := validateLoopbackAddr("web_addr", c.Addr); err != nil {
		return err
	}
	if err := validateLoopbackAddr("cli_http_addr", c.RPCAddr); err != nil {
		return err
	}
	if len(c.CLICommand) == 0 {
		return fmt.Errorf("cli_command must not be empty")
	}
	if c.Account != "" && !phoneRe.MatchString(c.Account) {
		return fmt.Errorf("account %q is not a valid E.164 number", c.Account)
	}
	if c.CLITimeout <= 0 {
		return fmt.Errorf("cli_timeout must be positive")
	}
	if c.DataDir == "" {
		return fmt.Errorf("data_dir must not be empty")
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

func strPtr(s string) *string { return &s }
func boolPtr(b bool) *bool    { return &b }

func strOr(p *string, fallback string) string {
	if p != nil {
		return *p
	}
	return fallback
}

func boolOr(p *bool, fallback bool) bool {
	if p != nil {
		return *p
	}
	return fallback
}
