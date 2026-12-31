//go:build !linux

package signal

import (
	"errors"
	"os"
)

type ptyPair struct {
	master *os.File
	slave  *os.File
}

// PTYs are only allocated on Linux; other platforms fall back to
// plain pipes (URI only, no QR code).
func openPTY() (*ptyPair, error) {
	return nil, errors.New("pty not supported on this platform")
}
