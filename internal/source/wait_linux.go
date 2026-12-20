package source

import (
	"syscall"
	"unsafe"
)

func waitForExit(pid int) error {
	var info [128]byte // siginfo_t, output only
	const pidType = 1  // P_PID
	for {
		_, _, err := syscall.Syscall6(syscall.SYS_WAITID, pidType, uintptr(pid), uintptr(unsafe.Pointer(&info)), syscall.WEXITED|syscall.WNOWAIT, 0, 0)
		if err == syscall.EINTR {
			continue
		}
		if err != 0 {
			return err
		}
		return nil
	}
}
