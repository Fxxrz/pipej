package source

import "syscall"

// NOTE_EXIT observes termination without reaping and releasing the group leader PID.
func waitForExit(pid int) error {
	queue, err := syscall.Kqueue()
	if err != nil {
		return err
	}
	defer syscall.Close(queue)
	syscall.CloseOnExec(queue)
	change := syscall.Kevent_t{Ident: uint64(pid), Filter: syscall.EVFILT_PROC, Flags: syscall.EV_ADD | syscall.EV_ONESHOT, Fflags: syscall.NOTE_EXIT}
	events := make([]syscall.Kevent_t, 1)
	for {
		n, err := syscall.Kevent(queue, []syscall.Kevent_t{change}, events, nil)
		if err == syscall.EINTR {
			continue
		}
		if err != nil || n == 0 {
			return err
		}
		if events[0].Flags&syscall.EV_ERROR != 0 && events[0].Data != int64(syscall.ESRCH) {
			return syscall.Errno(events[0].Data)
		}
		return nil
	}
}
