package signal

import (
	"context"
	"fmt"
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
		script = "#!/bin/sh\nexec sleep 5\n"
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
	c := NewClient([]string{bin}, "+12025550101", "", "127.0.0.1:1", true, 30*time.Second)
	defer c.StopDaemon()
	if err := c.StartDaemon(ctx); err != nil {
		t.Fatalf("StartDaemon should be non-fatal: %v", err)
	}
	if detail := waitForDaemonState(t, c, "restarting"); !strings.Contains(detail, "not registered") {
		t.Fatalf("detail should include daemon output, got %q", detail)
	}
}

func TestStartDaemonNoAccount(t *testing.T) {
	c := NewClient([]string{"flatpak"}, "", "", "127.0.0.1:1", true, time.Second)
	if err := c.StartDaemon(context.Background()); err != nil {
		t.Fatalf("StartDaemon: %v", err)
	}
	if state, _ := c.DaemonState(); state != "no_account" {
		t.Fatalf("expected no_account, got %q", state)
	}
}

func TestStartDaemonDisabled(t *testing.T) {
	c := NewClient([]string{"flatpak"}, "+12025550101", "", "127.0.0.1:1", false, time.Second)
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
	c := NewClient([]string{bin}, "", "/data", "127.0.0.1:1", true, time.Second)
	defer c.StopDaemon()
	uri, qr, err := c.StartLink("web")
	if err != nil {
		t.Fatalf("StartLink: %v", err)
	}
	if uri != "sgnl://linkdevice?uuid=abc&pub_key=xyz" {
		t.Fatalf("unexpected URI %q", uri)
	}
	if !strings.Contains(qr, "<svg") || !strings.Contains(qr, `<rect x="50" y="50"`) {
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

func TestCancelLink(t *testing.T) {
	dir := t.TempDir()
	bin := filepath.Join(dir, "link")
	if err := os.WriteFile(bin, []byte("#!/bin/sh\necho 'sgnl://linkdevice?uuid=abc'\nexec sleep 30\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	c := NewClient([]string{bin}, "", "", "127.0.0.1:1", true, time.Second)
	for i := 0; i < 2; i++ { // a second attempt must work after the first ended
		if _, _, err := c.StartLink("web"); err != nil {
			t.Fatalf("attempt %d: %v", i, err)
		}
		c.CancelLink()
		for deadline := time.Now().Add(5 * time.Second); c.LinkStatus().State == "linking"; time.Sleep(20 * time.Millisecond) {
			if time.Now().After(deadline) {
				t.Fatal("link did not end after cancelling")
			}
		}
	}
}

func TestStartLinkMissingCommand(t *testing.T) {
	c := NewClient([]string{"definitely-not-a-real-binary"}, "", "", "127.0.0.1:1", true, time.Second)
	if _, _, err := c.StartLink("web"); err == nil {
		t.Fatal("expected error for missing command")
	}
}

func TestHalfBlockQRToSVG(t *testing.T) {
	// The top left corner of every QR code: rows of black (#) modules.
	want := []string{
		"#######.",
		"#.....#.",
		"#.###.#.",
		"#.###.#.",
		"#.###.#.",
		"#.....#.",
		"#######.",
	}
	black := func(x, y int) bool { return y < len(want) && want[y][x] == '#' }
	// Draw it the way signal-cli's LinkCommand.formatQRCodeLinePair does.
	var lines []string
	for y := 0; y < len(want); y += 2 {
		line := ""
		for x := range want[0] {
			switch upper, lower := black(x, y), black(x, y+1); {
			case upper && lower:
				line += " "
			case upper:
				line += "▄"
			case lower:
				line += "▀"
			default:
				line += "█"
			}
		}
		lines = append(lines, line)
	}
	svg := halfBlockQRToSVG(lines)
	for y := range want {
		for x := range want[y] {
			rect := fmt.Sprintf(`<rect x="%d" y="%d" width="10" height="10" fill="#000000"/>`, (x+4)*10, (y+4)*10)
			if strings.Contains(svg, rect) != black(x, y) {
				t.Fatalf("module %d,%d: black should be %v", x, y, black(x, y))
			}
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
	c := NewClient([]string{bin}, "+12025550101", "", "127.0.0.1:1", true, time.Second)
	defer c.StopDaemon()
	if err := c.StartDaemon(ctx); err != nil {
		t.Fatalf("StartDaemon should be non-fatal: %v", err)
	}
	if detail := waitForDaemonState(t, c, "restarting"); !strings.Contains(detail, "did not become ready") {
		t.Fatalf("detail should say that it timed out, got %q", detail)
	}
}
