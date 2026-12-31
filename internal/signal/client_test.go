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

func waitForDaemonState(t *testing.T, c *ClientImpl, want string) string {
	t.Helper()
	deadline := time.Now().Add(10 * time.Second)
	for time.Now().Before(deadline) {
		if state, detail := c.DaemonState(); state == want {
			return detail
		}
		time.Sleep(100 * time.Millisecond)
	}
	state, detail := c.DaemonState()
	t.Fatalf("expected state %q, got %q (%s)", want, state, detail)
	return ""
}

func TestStartDaemonReportsEarlyExit(t *testing.T) {
	bin := writeFakeDaemon(t, "exit")
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	c := NewClient([]string{bin}, "+12025550101", "", "127.0.0.1:7584", true, 30*time.Second)
	defer c.StopDaemon()
	if err := c.StartDaemon(ctx); err != nil {
		t.Fatalf("StartDaemon should be non-fatal: %v", err)
	}
	if detail := waitForDaemonState(t, c, "exited"); !strings.Contains(detail, "not registered") {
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

// writeFakeLink records its args, prints a half-block QR block
// (as signal-cli does under a terminal), then a link URI, then
// (after a short delay, as if the phone scanned it)
// "Associated with:".
func writeFakeLink(t *testing.T) string {
	t.Helper()
	dir := t.TempDir()
	path := filepath.Join(dir, "link")
	script := "#!/bin/sh\n" +
		"printf '%s' \"$*\" > " + filepath.Join(dir, "args") + "\n" +
		"printf '\\033[37;40m\\n'\n" +
		"printf '█▀▄\\n'\n" +
		"printf '▄▀█\\n'\n" +
		"printf '\\033[39;49m\\n'\n" +
		"echo 'sgnl://linkdevice?uuid=abc&pub_key=xyz'\n" +
		"sleep 1\n" +
		"echo 'Associated with: +12025550101'\n"
	if err := os.WriteFile(path, []byte(script), 0o755); err != nil {
		t.Fatal(err)
	}
	return path
}

func TestStartLinkReturnsURIAndLinks(t *testing.T) {
	bin := writeFakeLink(t)
	c := NewClient([]string{bin}, "", "/data", "127.0.0.1:7584", true, time.Second)
	defer c.StopDaemon()
	uri, qr, err := c.StartLink("web")
	if err != nil {
		t.Fatalf("StartLink: %v", err)
	}
	if uri != "sgnl://linkdevice?uuid=abc&pub_key=xyz" {
		t.Fatalf("unexpected URI %q", uri)
	}
	if !strings.Contains(qr, "<svg") || !strings.Contains(qr, `<rect x="50" y="40"`) {
		t.Fatalf("expected QR SVG, got %q", qr)
	}
	if data, err := os.ReadFile(filepath.Join(filepath.Dir(bin), "args")); err != nil || string(data) != "--data-dir /data link -n web" {
		t.Fatalf("link must use no -a, got %q (%v)", data, err)
	}
	deadline := time.Now().Add(5 * time.Second)
	for time.Now().Before(deadline) {
		if st := c.LinkStatus(); st.State == "linked" && st.Account == "+12025550101" {
			return
		}
		time.Sleep(100 * time.Millisecond)
	}
	t.Fatalf("expected linked, got %+v", c.LinkStatus())
}

func TestStartLinkMissingCommand(t *testing.T) {
	c := NewClient([]string{"definitely-not-a-real-binary"}, "", "", "127.0.0.1:7584", true, time.Second)
	if _, _, err := c.StartLink("web"); err == nil {
		t.Fatal("expected error for missing command")
	}
}

func TestHalfBlockQRToSVG(t *testing.T) {
	// '▀' = upper black, '▄' = lower black, ' ' = both black,
	// '█' = both white. With quiet zone 4 and scale 10:
	// black modules at (0,0), (1,1), (0,2).
	svg := halfBlockQRToSVG([]string{"▀▄", " █"})
	for _, want := range []string{
		`<rect x="40" y="40"`,
		`<rect x="50" y="50"`,
		`<rect x="40" y="60"`,
	} {
		if !strings.Contains(svg, want) {
			t.Fatalf("missing %s in %s", want, svg)
		}
	}
	if halfBlockQRToSVG(nil) != "" || halfBlockQRToSVG([]string{"▀", "▀▄"}) != "" {
		t.Fatal("expected empty SVG for empty/ragged QR")
	}
}

func TestDieWithParentPrefix(t *testing.T) {
	got := dieWithParentPrefix([]string{"flatpak", "run", "org.asamk.SignalCli"})
	want := "flatpak run --die-with-parent org.asamk.SignalCli"
	if strings.Join(got, " ") != want {
		t.Fatalf("flatpak prefix: got %q, want %q", strings.Join(got, " "), want)
	}
	if got := dieWithParentPrefix([]string{"signal-cli"}); strings.Join(got, " ") != "signal-cli" {
		t.Fatalf("plain binary should be unchanged, got %v", got)
	}
}

func TestStartDaemonTimeout(t *testing.T) {
	bin := writeFakeDaemon(t, "sleep")
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	c := NewClient([]string{bin}, "+12025550101", "", "127.0.0.1:7584", true, time.Second)
	defer c.StopDaemon()
	if err := c.StartDaemon(ctx); err != nil {
		t.Fatalf("StartDaemon should be non-fatal: %v", err)
	}
	waitForDaemonState(t, c, "timeout")
}
