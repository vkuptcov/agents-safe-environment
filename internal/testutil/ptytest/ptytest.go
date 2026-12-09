// Package ptytest opens Linux pseudo-terminal pairs for tests that need a real terminal file, without a dependency.
package ptytest

import (
	"fmt"
	"os"
	"syscall"
	"testing"
	"unsafe"
)

// Open returns the controller and the terminal side of a new pseudo-terminal pair, both closed when the test ends.
// Writing to the controller queues input on the terminal side; output written to the terminal side waits on the
// controller. A host without /dev/ptmx skips the test.
func Open(t testing.TB) (controller, terminal *os.File) {
	t.Helper()
	controller, err := os.OpenFile("/dev/ptmx", os.O_RDWR|syscall.O_NOCTTY, 0)
	if err != nil {
		t.Skipf("no pseudo-terminal: %v", err)
	}
	t.Cleanup(func() { _ = controller.Close() })
	var unlock int32
	if err := ioctl(controller, syscall.TIOCSPTLCK, uintptr(unsafe.Pointer(&unlock))); err != nil {
		t.Fatalf("unlock pseudo-terminal: %v", err)
	}
	var number uint32
	if err := ioctl(controller, syscall.TIOCGPTN, uintptr(unsafe.Pointer(&number))); err != nil {
		t.Fatalf("pseudo-terminal number: %v", err)
	}
	terminal, err = os.OpenFile(fmt.Sprintf("/dev/pts/%d", number), os.O_RDWR|syscall.O_NOCTTY, 0)
	if err != nil {
		t.Fatalf("open pseudo-terminal: %v", err)
	}
	t.Cleanup(func() { _ = terminal.Close() })
	return controller, terminal
}

// PendingInput returns the number of input bytes queued on a terminal and not yet read.
func PendingInput(t testing.TB, terminal *os.File) int {
	t.Helper()
	var pending int32
	if err := ioctl(terminal, syscall.TIOCINQ, uintptr(unsafe.Pointer(&pending))); err != nil {
		t.Fatalf("pending terminal input: %v", err)
	}
	return int(pending)
}

func ioctl(file *os.File, request, argument uintptr) error {
	if _, _, errno := syscall.Syscall(syscall.SYS_IOCTL, file.Fd(), request, argument); errno != 0 {
		return errno
	}
	return nil
}
