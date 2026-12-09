//go:build linux && (amd64 || arm64)

package terminal

import "syscall"

// tcflsh is the TCFLSH ioctl request, the generic Linux value. The syscall package does not export it on amd64.
const tcflsh = 0x540B

// discardInput flushes the terminal's input queue; tcflush(fd, TCIFLUSH) in C.
func discardInput(fd uintptr) {
	_, _, _ = syscall.Syscall(syscall.SYS_IOCTL, fd, tcflsh, syscall.TCIFLUSH)
}
