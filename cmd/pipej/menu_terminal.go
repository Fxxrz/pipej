package main

import (
	"io"
	"os"
	"syscall"
	"time"
	"unsafe"
)

type menuTerminal struct {
	input, output *os.File
	original      syscall.Termios
	open          bool
	generation    int
	enterScreen   string
}

func terminalAttributes(file *os.File, request uintptr, attrs *syscall.Termios) error {
	_, _, errno := syscall.Syscall(syscall.SYS_IOCTL, file.Fd(), request, uintptr(unsafe.Pointer(attrs)))
	if errno != 0 {
		return errno
	}
	return nil
}

func (t *menuTerminal) enter() error {
	if err := terminalAttributes(t.input, readTerminalAttributes, &t.original); err != nil {
		return err
	}
	attrs := t.original
	attrs.Lflag &^= syscall.ICANON | syscall.ECHO | syscall.IEXTEN
	attrs.Iflag &^= syscall.IXON
	attrs.Cc[syscall.VMIN], attrs.Cc[syscall.VTIME] = 1, 0
	discardTerminalInput(t.input.Fd())
	if err := terminalAttributes(t.input, replaceTerminalAttributes, &attrs); err != nil {
		return err
	}
	t.open = true
	t.generation++
	t.enterScreen = "\x1b[?1049h\x1b[?25l\x1b[?2004h"
	return nil
}

func (t *menuTerminal) redraw(frame string) (bool, error) {
	drawn, err := (terminalOutput{t.output}).redraw(t.enterScreen + frame)
	if drawn {
		t.enterScreen = ""
	}
	return drawn, err
}

func (t *menuTerminal) leave() error {
	if !t.open {
		return nil
	}
	// Restore input immediately even when the terminal is not reading output.
	discardTerminalInput(t.input.Fd())
	err := terminalAttributes(t.input, replaceTerminalAttributes, &t.original)
	t.open = err != nil
	_, _ = io.WriteString(terminalOutput{t.output}, "\x1b[?2004l\x1b[?25h\x1b[?1049l")
	return err
}

func (t *menuTerminal) read(timeout time.Duration) (byte, bool, error) {
	fd := int(t.input.Fd())
	var read syscall.FdSet
	word := int(unsafe.Sizeof(read.Bits[0])) * 8
	if fd >= len(read.Bits)*word {
		return 0, false, syscall.EINVAL
	}
	read.Bits[fd/word] |= 1 << (fd % word)
	wait := syscall.NsecToTimeval(int64(timeout))
	if err := terminalSelect(fd+1, &read, &wait); err != nil {
		if err == syscall.EINTR {
			return 0, false, nil
		}
		return 0, false, err
	}
	if read.Bits[fd/word]&(1<<(fd%word)) == 0 {
		return 0, false, nil
	}
	var one [1]byte
	n, err := syscall.Read(fd, one[:])
	if err == syscall.EINTR || err == syscall.EAGAIN {
		return 0, false, nil
	}
	if n == 0 && err == nil {
		err = io.EOF
	}
	return one[0], n == 1, err
}

type menuKeys struct {
	sequence string
	pasting  bool
	endPaste int
	deadline time.Time
}

func (k *menuKeys) feed(b byte, now time.Time) string {
	if k.pasting {
		const end = "\x1b[201~"
		if b == end[k.endPaste] {
			k.endPaste++
			if k.endPaste == len(end) {
				k.pasting, k.endPaste = false, 0
			}
		} else {
			k.endPaste = 0
			if b == '\x1b' {
				k.endPaste = 1
			}
		}
		return ""
	}
	if b == '\x1b' {
		k.sequence = "\x1b"
		k.deadline = now.Add(100 * time.Millisecond)
		return ""
	}
	if k.sequence != "" {
		switch {
		case k.sequence == "\x1b":
			if b == '[' || b == 'O' {
				k.sequence += string(b)
			} else {
				k.sequence = ""
			}
		case b >= '@' && b <= '~':
			sequence := k.sequence + string(b)
			k.sequence = ""
			switch sequence {
			case "\x1b[A", "\x1bOA":
				return "up"
			case "\x1b[B", "\x1bOB":
				return "down"
			case "\x1b[200~":
				k.pasting = true
			}
		default:
			if len(k.sequence) < 16 {
				k.sequence += string(b)
			}
		}
		return ""
	}
	switch b {
	case '\r', '\n':
		return "enter"
	case '1', '2', '3', '4', '5', '6', '7', 'q', '?':
		return string(b)
	case 3, 26: // Ctrl+C and Ctrl+Z when ISIG is disabled by the caller.
		return "q"
	}
	return ""
}

func (k *menuKeys) expire(now time.Time) string {
	if k.sequence == "" || now.Before(k.deadline) {
		return ""
	}
	sequence := k.sequence
	k.sequence = ""
	if sequence == "\x1b" {
		return "escape"
	}
	return ""
}
