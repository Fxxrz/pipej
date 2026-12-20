package main

import "syscall"

const (
	readTerminalAttributes    = syscall.TCGETS
	replaceTerminalAttributes = syscall.TCSETS
)

func terminalSelect(n int, read *syscall.FdSet, wait *syscall.Timeval) error {
	_, err := syscall.Select(n, read, nil, nil, wait)
	return err
}

func discardTerminalInput(fd uintptr) {
	const tcflsh = 0x540b
	_, _, _ = syscall.Syscall(syscall.SYS_IOCTL, fd, tcflsh, 0) // TCIFLUSH
}
