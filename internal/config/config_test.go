package config

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// writeSettingsFile writes raw JSON to path, creating parent dirs.
func writeSettingsFile(t *testing.T, path, body string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(body), 0o600); err != nil {
		t.Fatal(err)
	}
}

func TestLoadCreatesDefaultsWhenMissing(t *testing.T) {
	path := filepath.Join(t.TempDir(), ".signal", "settings.json")
	c, err := LoadFrom(path)
	if err != nil {
		t.Fatalf("LoadFrom: %v", err)
	}
	if c.Addr != "127.0.0.1:8080" || c.RPCAddr != "127.0.0.1:7584" || len(c.CLICommand) != 3 || c.CLICommand[0] != "flatpak" || !c.StartDaemon || c.CLITimeout.String() != "30s" || c.DataDir != "./data" {
		t.Fatalf("unexpected defaults: %+v", c)
	}
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("settings file was not created: %v", err)
	}
	for _, want := range []string{`"web_addr": "127.0.0.1:8080"`, `"cli_command": "flatpak run org.asamk.SignalCli"`, `"cli_http_addr": "127.0.0.1:7584"`, `"start_daemon": true`} {
		if !strings.Contains(string(data), want) {
			t.Fatalf("created settings missing %s:\n%s", want, data)
		}
	}
}

func TestLoadUsesExistingFileAndFillsMissingKeys(t *testing.T) {
	path := filepath.Join(t.TempDir(), ".signal", "settings.json")
	writeSettingsFile(t, path, `{"account": "+12025550101", "start_daemon": false, "cli_timeout": "5s"}`)
	c, err := LoadFrom(path)
	if err != nil {
		t.Fatalf("LoadFrom: %v", err)
	}
	if c.Account != "+12025550101" || c.StartDaemon || c.CLITimeout.String() != "5s" {
		t.Fatalf("explicit values not honoured: %+v", c)
	}
	if c.Addr != "127.0.0.1:8080" || c.RPCAddr != "127.0.0.1:7584" || len(c.CLICommand) != 3 || c.DataDir != "./data" {
		t.Fatalf("missing keys should fall back to defaults: %+v", c)
	}
}

func TestLoadStripsRedundantSignalCliToken(t *testing.T) {
	// Old default: flatpak run already launches signal-cli (command=signal-cli
	// in the Flatpak metadata), so a trailing "signal-cli" would be an
	// invalid subcommand choice.
	path := filepath.Join(t.TempDir(), "settings.json")
	writeSettingsFile(t, path, `{"cli_command": "flatpak run org.asamk.SignalCli signal-cli"}`)
	c, err := LoadFrom(path)
	if err != nil {
		t.Fatalf("LoadFrom: %v", err)
	}
	if len(c.CLICommand) != 3 || c.CLICommand[2] != "org.asamk.SignalCli" {
		t.Fatalf("expected normalized cli_command, got %v", c.CLICommand)
	}
}

func TestLoadRejectsNonLoopbackWebAddr(t *testing.T) {
	path := filepath.Join(t.TempDir(), "settings.json")
	writeSettingsFile(t, path, `{"web_addr": "0.0.0.0:8080"}`)
	if _, err := LoadFrom(path); err == nil {
		t.Fatal("expected error for 0.0.0.0 bind")
	}
}

func TestLoadRejectsNonLoopbackCLIHTTPAddr(t *testing.T) {
	path := filepath.Join(t.TempDir(), "settings.json")
	writeSettingsFile(t, path, `{"cli_http_addr": "0.0.0.0:7584"}`)
	if _, err := LoadFrom(path); err == nil {
		t.Fatal("expected error for non-loopback daemon address")
	}
}

func TestLoadRejectsBadAccount(t *testing.T) {
	path := filepath.Join(t.TempDir(), "settings.json")
	writeSettingsFile(t, path, `{"account": "12345"}`)
	if _, err := LoadFrom(path); err == nil {
		t.Fatal("expected error for invalid account")
	}
}

func TestLoadAcceptsLocalhost(t *testing.T) {
	path := filepath.Join(t.TempDir(), "settings.json")
	writeSettingsFile(t, path, `{"web_addr": "localhost:8080"}`)
	if _, err := LoadFrom(path); err != nil {
		t.Fatalf("localhost should be allowed: %v", err)
	}
}

func TestLoadRejectsInvalidTimeout(t *testing.T) {
	path := filepath.Join(t.TempDir(), "settings.json")
	writeSettingsFile(t, path, `{"cli_timeout": "bogus"}`)
	if _, err := LoadFrom(path); err == nil {
		t.Fatal("expected error for invalid cli_timeout")
	}
}

func TestLoadRejectsEmptyCLICommand(t *testing.T) {
	path := filepath.Join(t.TempDir(), "settings.json")
	writeSettingsFile(t, path, `{"cli_command": ""}`)
	if _, err := LoadFrom(path); err == nil {
		t.Fatal("expected error for empty cli_command")
	}
}

func TestLoadRejectsInvalidJSON(t *testing.T) {
	path := filepath.Join(t.TempDir(), "settings.json")
	writeSettingsFile(t, path, `{not json`)
	if _, err := LoadFrom(path); err == nil {
		t.Fatal("expected error for invalid JSON")
	}
}

func TestSaveAccountPreservesOtherSettings(t *testing.T) {
	path := filepath.Join(t.TempDir(), ".signal", "settings.json")
	writeSettingsFile(t, path, `{"web_addr": "127.0.0.1:8081", "start_daemon": false}`)
	c, err := LoadFrom(path)
	if err != nil {
		t.Fatalf("LoadFrom: %v", err)
	}
	if err := c.SaveAccount("+12025550101"); err != nil {
		t.Fatalf("SaveAccount: %v", err)
	}
	reloaded, err := LoadFrom(path)
	if err != nil {
		t.Fatalf("reload: %v", err)
	}
	if reloaded.Account != "+12025550101" || reloaded.Addr != "127.0.0.1:8081" || reloaded.StartDaemon {
		t.Fatalf("account saved but other settings lost: %+v", reloaded)
	}
	if err := c.SaveAccount("not-a-number"); err == nil {
		t.Fatal("expected error for invalid account")
	}
}

func TestDefaultSettingsPath(t *testing.T) {
	t.Setenv("HOME", "/home/test-user")
	path, err := DefaultSettingsPath()
	if err != nil {
		t.Fatalf("DefaultSettingsPath: %v", err)
	}
	if path != "/home/test-user/.signal/settings.json" {
		t.Fatalf("unexpected default path: %q", path)
	}
}
