package source

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"time"

	"pipej/internal/config"
	"pipej/internal/jsonl"
	"pipej/internal/localstate"
)

const (
	startupLimit = 15 * time.Second
	stableRun    = 10 * time.Minute
	maxRestarts  = 3
)

type Plan struct {
	launch          config.Launch
	mock            bool
	staging         string
	streamLineBytes int
	transport       string
}

func Prepare(cfg config.Config, root string) (Plan, error) {
	if cfg.Launch == nil {
		return Plan{}, errors.New("this configuration has no launch section")
	}
	l := *cfg.Launch
	if err := l.Validate(cfg.Profile); err != nil {
		return Plan{}, err
	}
	path, err := localFile(l.Executable, true)
	if err != nil {
		return Plan{}, err
	}
	l.Executable = path
	if l.Script != "" {
		l.Script, err = localFile(l.Script, false)
		if err != nil {
			return Plan{}, err
		}
	}
	if l.Kind == "asmond" {
		if l.Mode == "" {
			l.Mode = config.AsmondAuto
		}
		l.Groups = l.AsmondGroups()
		if l.IntervalSeconds == 0 {
			l.IntervalSeconds = 10
		}
		if l.DurationSeconds == 0 && l.Mode != config.AsmondDirect {
			l.DurationSeconds = 3600
		}
	}
	p := Plan{launch: l, mock: cfg.Mock, transport: l.Kind}
	if root != "" {
		p.staging = filepath.Join(root, localstate.DeviceKey(cfg.Device, cfg.Mock)+"-asmond-recording")
	}
	return p, nil
}

type Status struct {
	Phase     string
	Transport string
	Restarts  int
	Error     string
}

type FrameState int

const (
	Observation FrameState = iota
	Progress               // A valid frame reported no usable measurement.
	Completed
	Stopped
	Failed
)

// Consume validates a line and reports any terminal state separately from invalid input.
type Consume func(raw []byte, received time.Time) (FrameState, error)

type outcome struct {
	err       error
	retryable bool
	stable    bool
}

func (p Plan) Run(ctx context.Context, consume Consume, report func(Status)) error {
	if p.launch.Kind == "asmond" && p.transport == "asmond" {
		return errors.New("Asmond compatibility check is required")
	}
	status := Status{Transport: p.transport}
	attempts := 0
	for ctx.Err() == nil {
		status.Phase = "starting"
		report(status)
		var result outcome
		running := func() {
			if status.Phase != "running" {
				status.Phase = "running"
				report(status)
			}
		}
		unavailable := func() {
			if status.Phase != "stopping" {
				status.Phase = "stopping"
				report(status)
			}
		}
		switch p.transport {
		case config.AsmondDirect:
			result = p.runStream(ctx, consume, running, unavailable)
		case config.AsmondRecordFollow:
			result = p.runAsmond(ctx, consume, running, unavailable)
		default:
			proc, err := startChild(p.launch.Executable, p.launch.Args, true)
			if err == nil {
				result = readOutput(ctx, proc, nil, outputPolicy{startup: startupLimit, idle: time.Duration(p.launch.IdleSeconds) * time.Second}, consume, running, unavailable)
			} else {
				result.err = err
			}
		}
		if ctx.Err() != nil || result.err == nil {
			return nil
		}
		status.Error = result.err.Error()
		if !result.retryable {
			return result.err
		}
		if result.stable {
			attempts = 0
		}
		if attempts >= maxRestarts {
			return fmt.Errorf("source restart limit reached: %w", result.err)
		}
		status.Phase = "backoff"
		report(status)
		delay := time.Second << attempts
		timer := time.NewTimer(delay)
		select {
		case <-ctx.Done():
			timer.Stop()
			return nil
		case <-timer.C:
		}
		attempts++
		status.Restarts++
	}
	return nil
}

func (p Plan) LaunchConfig() config.Launch {
	launch := p.launch
	launch.Args = slices.Clone(launch.Args)
	launch.Groups = slices.Clone(launch.Groups)
	return launch
}

func (p Plan) startAsmond(args []string, output bool) (*child, error) {
	if p.launch.Script != "" {
		script, err := localFile(p.launch.Script, false)
		if err != nil {
			return nil, err
		}
		args = append([]string{script}, args...)
	}
	return startChild(p.launch.Executable, args, output)
}

func (p Plan) runAsmond(ctx context.Context, consume Consume, running, unavailable func()) (result outcome) {
	root := p.staging
	if err := os.Mkdir(root, 0700); err != nil {
		return outcome{err: errors.New("Asmond staging directory is occupied or unavailable; inspect the owned workspace before retrying")}
	}
	defer func() {
		if err := os.RemoveAll(root); err != nil {
			result = outcome{err: errors.New("could not clean up the owned Asmond staging directory")}
		}
	}()
	args := []string{"record", "--groups", strings.Join(p.launch.Groups, ","), "--interval", strconv.Itoa(p.launch.IntervalSeconds),
		"--duration", strconv.Itoa(p.launch.DurationSeconds), "--max-size-mib", "64", "--output-dir", root}
	if p.mock {
		args = append(args, "--mock")
	}
	record, err := p.startAsmond(args, false)
	if err != nil {
		return outcome{err: err}
	}
	defer record.stop()
	session, err := waitSession(ctx, record, root)
	if err != nil {
		return outcome{err: err, retryable: true}
	}
	follow, err := p.startAsmond([]string{"follow", session}, true)
	if err != nil {
		return outcome{err: err}
	}
	interval := time.Duration(p.launch.IntervalSeconds) * time.Second
	idle := time.Duration(p.launch.IdleSeconds) * time.Second
	return readOutput(ctx, follow, record, outputPolicy{startup: max(startupLimit, 2*interval), idle: idle}, consume, running, unavailable)
}

func waitSession(ctx context.Context, record *child, root string) (string, error) {
	timer := time.NewTimer(startupLimit)
	ticker := time.NewTicker(50 * time.Millisecond)
	defer timer.Stop()
	defer ticker.Stop()
	for {
		entries, err := os.ReadDir(root)
		if err != nil || len(entries) > 1 {
			return "", errors.New("could not identify the owned Asmond recording session")
		}
		if len(entries) == 1 {
			entry := entries[0]
			info, err := entry.Info()
			if err != nil || !info.IsDir() || info.Mode().Perm() != 0700 || !strings.HasPrefix(entry.Name(), "asmond-record-") {
				return "", errors.New("unexpected entry in the Asmond staging directory")
			}
			return filepath.Join(root, entry.Name()), nil
		}
		select {
		case <-ctx.Done():
			return "", ctx.Err()
		case <-record.done:
			return "", errors.New("Asmond exited before opening a recording")
		case <-timer.C:
			return "", errors.New("Asmond recording did not become ready")
		case <-ticker.C:
		}
	}
}

func await(ctx context.Context, done <-chan struct{}, timeout time.Duration) bool {
	timer := time.NewTimer(timeout)
	defer timer.Stop()
	select {
	case <-done:
		return true
	case <-ctx.Done():
		return false
	case <-timer.C:
		return false
	}
}

type outputPolicy struct {
	startup, idle   time.Duration
	streamLineBytes int
	finiteStream    bool
}

func readOutput(ctx context.Context, proc, recorder *child, policy outputPolicy, consume Consume, running, unavailable func()) (result outcome) {
	direct := policy.streamLineBytes != 0
	stop := proc.stop
	if direct {
		stop = func() { proc.stopWithin(streamStopGrace) }
	}
	type frame struct {
		raw []byte
		at  time.Time
		err error
	}
	frames := make(chan frame)
	readerCtx, cancel := context.WithCancel(context.Background())
	drained := make(chan struct{})
	go func() {
		defer close(drained)
		limit := jsonl.MaxLine
		if direct {
			limit = policy.streamLineBytes
		}
		reader := jsonl.NewLimitedReader(proc.out, limit)
		for readerCtx.Err() == nil {
			raw, err := reader.Read()
			select {
			case frames <- frame{raw, time.Now(), err}:
			case <-readerCtx.Done():
				return
			}
			if err != nil {
				return
			}
		}
	}()
	defer func() {
		if result.err != nil && ctx.Err() == nil {
			unavailable()
		}
		if recorder != nil && ctx.Err() != nil {
			recorder.stop()
			await(context.Background(), proc.done, time.Second)
		}
		cancel()
		stop()
		<-drained
	}()
	timer := time.NewTimer(policy.startup)
	defer timer.Stop()
	var recordDone <-chan struct{}
	if recorder != nil {
		recordDone = recorder.done
	}
	var endTimer <-chan time.Time
	var stability stablePeriod
	for {
		select {
		case <-ctx.Done():
			return result
		case <-timer.C:
			result.err, result.retryable = errors.New("source output timed out"), true
			return result
		case <-recordDone:
			recordDone = nil
			if recorder.err != nil {
				result.err, result.retryable = errors.New("Asmond recorder exited with an error"), true
				return result
			}
			finish := time.NewTimer(stopGrace)
			defer finish.Stop()
			endTimer = finish.C
		case <-endTimer:
			result.err = errors.New("Asmond recording finished without a follower end marker")
			return result
		case f := <-frames:
			if direct && (f.err == io.EOF || errors.Is(f.err, jsonl.ErrIncompleteLine)) {
				unavailable()
				result.err, result.retryable = streamExit(ctx, proc, Observation)
				return result
			}
			if f.err == io.EOF {
				if recorder != nil {
					result.err, result.retryable = errors.New("Asmond follower ended without an end marker"), true
				} else if !await(ctx, proc.done, stopGrace) || proc.err != nil {
					result.err, result.retryable = errors.New("source ended unexpectedly"), true
				}
				return result
			}
			if f.err != nil {
				result.err = f.err
				return result
			}
			state, err := consume(f.raw, f.at)
			if err != nil {
				result.err = err
				return result
			}
			switch state {
			case Observation:
				gap := max(30*time.Second, policy.startup, policy.idle)
				if stability.observe(f.at, gap) {
					result.stable = true
				}
			case Progress:
			default:
				result.err, result.retryable = terminalExit(ctx, proc, recorder, policy, state)
				return result
			}
			running()
			if policy.idle == 0 {
				timer.Stop()
			} else {
				timer.Reset(policy.idle)
			}
		}
	}
}

// Record stability while valid measurements are flowing. A later idle timeout
// or slow process cleanup cannot undo a previously earned restart budget.
type stablePeriod struct {
	first, last time.Time
}

func (s *stablePeriod) observe(at time.Time, maxGap time.Duration) bool {
	if s.first.IsZero() || at.Sub(s.last) > maxGap {
		s.first = at
	}
	s.last = at
	return at.Sub(s.first) >= stableRun
}

func terminalExit(ctx context.Context, proc, recorder *child, policy outputPolicy, state FrameState) (error, bool) {
	if policy.streamLineBytes != 0 {
		if state == Completed && !policy.finiteStream {
			state = Stopped
		}
		return streamExit(ctx, proc, state)
	}
	if state == Failed {
		return errors.New("managed source reported an error"), false
	}
	if recorder == nil {
		if state != Completed && state != Stopped {
			return errors.New("unexpected terminal source state"), false
		}
		if !await(ctx, proc.done, stopGrace) || proc.err != nil {
			return errors.New("source did not exit successfully after its end marker"), true
		}
		return nil, false
	}
	if state != Completed {
		return errors.New("Asmond follower stopped before recording completed"), true
	}
	finish, cancel := context.WithTimeout(ctx, stopGrace)
	defer cancel()
	if !await(finish, proc.done, stopGrace) || proc.err != nil {
		return errors.New("Asmond follower did not exit successfully after its end marker"), true
	}
	if !await(finish, recorder.done, stopGrace) || recorder.err != nil {
		return errors.New("Asmond recorder did not exit successfully after its end marker"), true
	}
	return nil, false
}
