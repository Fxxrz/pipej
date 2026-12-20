package main

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"strings"
	"syscall"
	"time"
	"unsafe"

	"pipej/internal/config"
	"pipej/internal/mqtt"
	"pipej/internal/source"
	"pipej/internal/telemetry"
)

func supportsStatusView(screen *os.File) bool {
	term := os.Getenv("TERM")
	if screen == nil || term == "" || term == "dumb" {
		return false
	}
	_, _, ok := terminalSize(screen)
	return ok
}

func terminalSize(screen *os.File) (columns, rows int, ok bool) {
	var size struct{ rows, columns, xPixels, yPixels uint16 }
	_, _, errno := syscall.Syscall(syscall.SYS_IOCTL, screen.Fd(), syscall.TIOCGWINSZ, uintptr(unsafe.Pointer(&size)))
	if errno != 0 {
		return 0, 0, false
	}
	columns, rows = int(size.columns), int(size.rows)
	if columns == 0 {
		columns = 80
	}
	if rows == 0 {
		rows = 24
	}
	return columns, rows, true
}

// Display and runtime diagnostics are best effort. A backlogged terminal or
// pipe must never hold shutdown open. Restore inherited flags after each write.
type terminalOutput struct{ screen *os.File }

func (t terminalOutput) Write(data []byte) (int, error) {
	fd := t.screen.Fd()
	flags, _, errno := syscall.Syscall(syscall.SYS_FCNTL, fd, syscall.F_GETFL, 0)
	if errno != 0 {
		return 0, errno
	}
	if flags&syscall.O_NONBLOCK == 0 {
		if _, _, errno := syscall.Syscall(syscall.SYS_FCNTL, fd, syscall.F_SETFL, flags|syscall.O_NONBLOCK); errno != 0 {
			return 0, errno
		}
		defer syscall.Syscall(syscall.SYS_FCNTL, fd, syscall.F_SETFL, flags)
	}
	n, err := syscall.Write(int(fd), data)
	if err != nil {
		return max(0, n), err
	}
	if n != len(data) {
		return n, io.ErrShortWrite
	}
	return n, nil
}

// redraw reports a dropped frame separately from a terminal that has gone away.
func (t terminalOutput) redraw(frame string) (bool, error) {
	_, err := io.WriteString(t, frame)
	if errors.Is(err, syscall.EAGAIN) || errors.Is(err, syscall.EINTR) || errors.Is(err, io.ErrShortWrite) {
		return false, nil
	}
	return err == nil, err
}

func startStatusView(ctx context.Context, screen *os.File, diag *bridgeStatus, cfg config.Config) <-chan struct{} {
	done := make(chan struct{})
	go func() {
		defer close(done)
		if ctx.Err() != nil {
			return
		}
		out := terminalOutput{screen}
		defer io.WriteString(out, "\x1b[?25h\x1b[?1049l")
		enter := "\x1b[?1049h\x1b[?25l"

		ticker := time.NewTicker(time.Second)
		defer ticker.Stop()
		color := os.Getenv("NO_COLOR") == ""
		for ctx.Err() == nil {
			width, height, ok := terminalSize(screen)
			if !ok {
				return
			}
			header := fmt.Sprintf("pipej %s / %s (%s)", version, cfg.Profile, sourceMode(cfg.Mock))
			lines := append([]string{header}, diag.lines(time.Now())...)
			lines = append(lines, "Ctrl-C to stop")
			drawn, err := out.redraw(enter + statusFrame(lines, width, height, color))
			if err != nil {
				return
			}
			if drawn {
				enter = ""
			}
			select {
			case <-ctx.Done():
				return
			case <-ticker.C:
			}
		}
	}()
	return done
}

type runStatus struct {
	source             source.Status
	broker             mqtt.Status
	store              *telemetry.Store
	received, rejected uint64
	started, lastInput time.Time
}

func (d *bridgeStatus) snapshot() runStatus {
	d.mu.Lock()
	defer d.mu.Unlock()
	return runStatus{
		source: d.source, broker: d.broker, store: d.store,
		received: d.received, rejected: d.rejected, started: d.started, lastInput: d.lastInput,
	}
}

type dataStatus struct {
	snapshot  telemetry.Snapshot
	available int
}

func (s runStatus) data(now time.Time) dataStatus {
	if s.store == nil {
		return dataStatus{}
	}
	summary := dataStatus{snapshot: s.store.Snapshot(now)}
	for _, metric := range summary.snapshot.Metrics {
		if metric.Available {
			summary.available++
		}
	}
	return summary
}

func (d *bridgeStatus) lines(now time.Time) []string {
	status := d.snapshot()
	src, broker := status.source, status.broker
	received, rejected, started, input := status.received, status.rejected, status.started, status.lastInput
	if status.store == nil {
		return []string{"Starting source"}
	}
	data := status.data(now)
	snapshot := data.snapshot
	phase := src.Phase
	if phase == "" {
		phase = "starting"
	}
	if src.Transport != "" {
		phase += " (" + src.Transport + ")"
	}
	lines := []string{
		fmt.Sprintf("Source %s / %s / %s", phase, sourceStatus(snapshot), observationAge(snapshot, now)),
		fmt.Sprintf("MQTT %s / %d connection attempts / %d disconnects", broker.Phase, broker.Attempts, broker.Disconnects),
		fmt.Sprintf("Metrics %d/%d available / uptime %s", data.available, len(snapshot.Metrics), now.Sub(started).Truncate(time.Second)),
		fmt.Sprintf("Input %d / rejected %d / source restarts %d", received, rejected, src.Restarts),
		fmt.Sprintf("Last input %s / last MQTT PUBACK %s / published %d", statusTime(input), statusTime(broker.LastPublish), broker.Published),
	}
	if src.Error != "" {
		lines = append(lines, "Last source error  "+safeLine(src.Error))
	}
	if broker.LastError != "" {
		lines = append(lines, "Last MQTT error  "+safeLine(broker.LastError))
	}
	return lines
}

func statusTime(at time.Time) string {
	if at.IsZero() {
		return "-"
	}
	return at.Local().Format("15:04:05")
}

func statusFrame(lines []string, width, height int, color bool) string {
	lines = lines[:min(height, len(lines))]
	for i, line := range lines {
		// Reserve the rightmost column to prevent an automatic wrap.
		characters := []rune(line)
		lines[i] = string(characters[:min(max(0, width-1), len(characters))])
	}
	if color && strings.HasPrefix(lines[0], "pipej") {
		lines[0] = solarBlue + "pipe" + solarCyan + "j" + resetColor + lines[0][len("pipej"):]
	}
	return "\x1b[H" + strings.Join(lines, "\x1b[K\r\n") + "\x1b[J"
}

func observationAge(snapshot telemetry.Snapshot, now time.Time) string {
	stamp, basis := snapshot.ObservedAt, "observed"
	if stamp == nil {
		stamp, basis = snapshot.ReceivedAt, "last input"
	}
	if stamp == nil {
		return "age unknown"
	}
	age := now.Sub(*stamp)
	if age < 0 {
		return basis + " clock ahead"
	}
	return fmt.Sprintf("%s %s ago", basis, age.Truncate(time.Second))
}
