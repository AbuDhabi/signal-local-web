//go:build linux

package signal

import (
	"fmt"
	"os"
	"strconv"
	"syscall"
	"unsafe"
)

// Linux ioctl numbers for ptmx / pts handling.
const (
	tioCGPTN   = 0x80045431
	tioCSPTLCK = 0x40045432
	tioCSWINSZ = 0x5414
)

type ptyPair struct {
	master *os.File
	slave  *os.File
}

// openPTY allocates a pseudo-terminal pair. signal-cli prints its
// QR code only when it has a terminal (System.console() != nil), so
// `link` must run with stdin/stdout/stderr attached to the slave.
func openPTY() (*ptyPair, error) {
	masterFd, err := syscall.Open("/dev/ptmx", syscall.O_RDWR, 0)
	if err != nil {
		return nil, fmt.Errorf("open /dev/ptmx: %w", err)
	}
	var ptsNum int
	if err := ioctl(masterFd, tioCGPTN, unsafe.Pointer(&ptsNum)); err != nil {
		syscall.Close(masterFd)
		return nil, fmt.Errorf("TIOCGPTN: %w", err)
	}
	if err := ioctl(masterFd, tioCSPTLCK, nil); err != nil {
		syscall.Close(masterFd)
		return nil, fmt.Errorf("TIOCSPTLCK: %w", err)
	}
	slavePath := "/dev/pts/" + strconv.Itoa(ptsNum)
	slaveFd, err := syscall.Open(slavePath, syscall.O_RDWR, 0)
	if err != nil {
		syscall.Close(masterFd)
		return nil, fmt.Errorf("open %s: %w", slavePath, err)
	}
	// Wide enough for a QR block (up to ~57 modules).
	winsize := struct {
		Rows, Cols, Xpixel, Ypixel uint16
	}{60, 120, 0, 0}
	_ = ioctl(slaveFd, tioCSWINSZ, unsafe.Pointer(&winsize))
	return &ptyPair{
		master: os.NewFile(uintptr(masterFd), "/dev/ptmx"),
		slave:  os.NewFile(uintptr(slaveFd), slavePath),
	}, nil
}

func ioctl(fd int, req uint, arg unsafe.Pointer) error {
	_, _, errno := syscall.Syscall(syscall.SYS_IOCTL, uintptr(fd), uintptr(req), uintptr(arg))
	if errno != 0 {
		return errno
	}
	return nil
}
