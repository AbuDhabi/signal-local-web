package signal

import (
	"context"
	"os"
	"path/filepath"
	"testing"
	"time"
)

// writeFakeCLI records its arguments to a file so tests can assert the
// exact signal-cli invocation (current signal-cli has no --number or
// --store flags; register/verify use -a and --data-dir).
func writeFakeCLI(t *testing.T) string {
	t.Helper()
	dir := t.TempDir()
	path := filepath.Join(dir, "signal-cli")
	script := `#!/bin/sh
printf '%s' "$*" > ` + filepath.Join(dir, "args") + `
exit 0
`
	if err := os.WriteFile(path, []byte(script), 0o755); err != nil {
		t.Fatal(err)
	}
	return path
}

func readArgs(t *testing.T, bin string) string {
	t.Helper()
	dir := filepath.Dir(bin)
	data, err := os.ReadFile(filepath.Join(dir, "args"))
	if err != nil {
		t.Fatal(err)
	}
	return string(data)
}

func TestRegisterUsesDashA(t *testing.T) {
	bin := writeFakeCLI(t)
	c := NewRegistrationCLI([]string{bin}, "", "/data", 5*time.Second)
	if err := c.Register(context.Background(), "+12025550102", ""); err != nil {
		t.Fatalf("Register: %v", err)
	}
	if got := readArgs(t, bin); got != "-a +12025550102 --data-dir /data register" {
		t.Fatalf("unexpected args: %q", got)
	}
}

func TestVerifyUsesConfiguredAccount(t *testing.T) {
	bin := writeFakeCLI(t)
	c := NewRegistrationCLI([]string{bin}, "+12025550101", "", 5*time.Second)
	if err := c.Verify(context.Background(), "123456"); err != nil {
		t.Fatalf("Verify: %v", err)
	}
	if got := readArgs(t, bin); got != "-a +12025550101 verify 123456" {
		t.Fatalf("unexpected args: %q", got)
	}
}

func TestRegisterWithCaptcha(t *testing.T) {
	bin := writeFakeCLI(t)
	c := NewRegistrationCLI([]string{bin}, "", "", 5*time.Second)
	if err := c.Register(context.Background(), "+12025550102", "signalcaptcha://token"); err != nil {
		t.Fatalf("Register: %v", err)
	}
	if got := readArgs(t, bin); got != "-a +12025550102 register --captcha signalcaptcha://token" {
		t.Fatalf("unexpected args: %q", got)
	}
	if c.RegisteredNumber() != "+12025550102" {
		t.Fatalf("RegisteredNumber should be the registered number, got %q", c.RegisteredNumber())
	}
}

func TestVerifyUsesRegisteredNumber(t *testing.T) {
	bin := writeFakeCLI(t)
	c := NewRegistrationCLI([]string{bin}, "+12025550101", "", 5*time.Second)
	if err := c.Register(context.Background(), "+12025550102", ""); err != nil {
		t.Fatalf("Register: %v", err)
	}
	if err := c.Verify(context.Background(), "123456"); err != nil {
		t.Fatalf("Verify: %v", err)
	}
	if got := readArgs(t, bin); got != "-a +12025550102 verify 123456" {
		t.Fatalf("verify should use the registered number, got %q", got)
	}
}

func TestVerifyRequiresAccount(t *testing.T) {
	c := NewRegistrationCLI([]string{"signal-cli"}, "", "", 5*time.Second)
	if err := c.Verify(context.Background(), "123456"); err == nil {
		t.Fatal("expected error without account")
	}
}
