package main

import (
	"syscall"
	"unsafe"
)

const (
	readTerminalAttributes    = syscall.TIOCGETA
	replaceTerminalAttributes = syscall.TIOCSETA
)

func terminalSelect(n int, read *syscall.FdSet, wait *syscall.Timeval) error {
	return syscall.Select(n, read, nil, nil, wait)
}

func discardTerminalInput(fd uintptr) {
	input := int32(1) // FREAD
	_, _, _ = syscall.Syscall(syscall.SYS_IOCTL, fd, syscall.TIOCFLUSH, uintptr(unsafe.Pointer(&input)))
}
