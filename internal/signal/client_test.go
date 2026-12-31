package signal

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// writeFakeDaemon writes a shell script that ignores daemon args and
// behaves like the given behaviour ("exit" prints and exits 1,
// "sleep" sleeps for 5s).
func writeFakeDaemon(t *testing.T, behaviour string) string {
	t.Helper()
	dir := t.TempDir()
	path := filepath.Join(dir, "daemon")
	var script string
	switch behaviour {
	case "exit":
		script = "#!/bin/sh\necho 'User +12025550101 is not registered.' >&2\nexit 1\n"
	case "sleep":
		script = "#!/bin/sh\nsleep 5\n"
	default:
		t.Fatalf("unknown behaviour %q", behaviour)
	}
	if err := os.WriteFile(path, []byte(script), 0o755); err != nil {
		t.Fatal(err)
	}
	return path
}

func TestStartDaemonReportsEarlyExit(t *testing.T) {
	bin := writeFakeDaemon(t, "exit")
	c := NewClient([]string{bin}, "+12025550101", "", "127.0.0.1:7584", true, 30*time.Second)
	defer c.StopDaemon()
	if err := c.StartDaemon(context.Background()); err != nil {
		t.Fatalf("StartDaemon should be non-fatal: %v", err)
	}
	state, detail := c.DaemonState()
	if state != "exited" {
		t.Fatalf("expected state exited, got %q (%s)", state, detail)
	}
	if !strings.Contains(detail, "not registered") {
		t.Fatalf("detail should include daemon output, got %q", detail)
	}
}

func TestStartDaemonNoAccount(t *testing.T) {
	c := NewClient([]string{"flatpak"}, "", "", "127.0.0.1:7584", true, time.Second)
	if err := c.StartDaemon(context.Background()); err != nil {
		t.Fatalf("StartDaemon: %v", err)
	}
	if state, _ := c.DaemonState(); state != "no_account" {
		t.Fatalf("expected no_account, got %q", state)
	}
}

func TestStartDaemonDisabled(t *testing.T) {
	c := NewClient([]string{"flatpak"}, "+12025550101", "", "127.0.0.1:7584", false, time.Second)
	if err := c.StartDaemon(context.Background()); err != nil {
		t.Fatalf("StartDaemon: %v", err)
	}
	if state, _ := c.DaemonState(); state != "disabled" {
		t.Fatalf("expected disabled, got %q", state)
	}
}

func TestStartDaemonTimeout(t *testing.T) {
	bin := writeFakeDaemon(t, "sleep")
	c := NewClient([]string{bin}, "+12025550101", "", "127.0.0.1:7584", true, time.Second)
	defer c.StopDaemon()
	if err := c.StartDaemon(context.Background()); err != nil {
		t.Fatalf("StartDaemon should be non-fatal: %v", err)
	}
	if state, _ := c.DaemonState(); state != "timeout" {
		t.Fatalf("expected timeout, got %q", state)
	}
}
