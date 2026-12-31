package config

import (
	"os"
	"testing"
)

func TestLoadDefaults(t *testing.T) {
	os.Clearenv()
	c, err := Load()
	if err != nil {
		t.Fatalf("Load: %v", err)
	}
	if c.Addr != "127.0.0.1:8080" || c.RPCAddr != "127.0.0.1:7584" || len(c.CLICommand) != 4 || c.CLICommand[0] != "flatpak" || !c.StartDaemon {
		t.Fatalf("unexpected defaults: %+v", c)
	}
}

func TestValidateRejectsNonLoopback(t *testing.T) {
	os.Setenv("SIGNAL_WEB_ADDR", "0.0.0.0:8080")
	defer os.Unsetenv("SIGNAL_WEB_ADDR")
	if _, err := Load(); err == nil {
		t.Fatal("expected error for 0.0.0.0 bind")
	}
}

func TestValidateRejectsNonLoopbackRPC(t *testing.T) {
	os.Setenv("SIGNAL_CLI_HTTP_ADDR", "0.0.0.0:7584")
	defer os.Unsetenv("SIGNAL_CLI_HTTP_ADDR")
	if _, err := Load(); err == nil {
		t.Fatal("expected error for non-loopback daemon address")
	}
}

func TestValidateRejectsBadAccount(t *testing.T) {
	os.Setenv("SIGNAL_CLI_ACCOUNT", "12345")
	defer os.Unsetenv("SIGNAL_CLI_ACCOUNT")
	if _, err := Load(); err == nil {
		t.Fatal("expected error for invalid account")
	}
}

func TestValidateAcceptsLocalhost(t *testing.T) {
	os.Setenv("SIGNAL_WEB_ADDR", "localhost:8080")
	defer os.Unsetenv("SIGNAL_WEB_ADDR")
	if _, err := Load(); err != nil {
		t.Fatalf("localhost should be allowed: %v", err)
	}
}
