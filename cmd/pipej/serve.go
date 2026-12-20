package main

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"os/signal"
	"strings"
	"sync"
	"syscall"
	"time"

	"pipej/internal/config"
	"pipej/internal/localstate"
	"pipej/internal/mqtt"
	"pipej/internal/source"
	"pipej/internal/telemetry"
)

func signalContext(terminal bool) (context.Context, context.CancelFunc) {
	signals := []os.Signal{os.Interrupt, syscall.SIGTERM, syscall.SIGHUP}
	if terminal {
		// Treat terminal job control as a clean stop so the shell regains its
		// input settings and owned process groups can finish their cleanup.
		signals = append(signals, syscall.SIGTSTP)
	}
	return signal.NotifyContext(context.Background(), signals...)
}

func runStart(args []string, stderr io.Writer) int {
	path, monitor := "", false
	usage := func() { fmt.Fprintln(stderr, "Usage: pipej start FILE-or-PROFILE [--monitor]") }
	for _, arg := range args {
		switch {
		case arg == "--monitor" || arg == "-monitor":
			monitor = true
		case len(args) == 1 && (arg == "-h" || arg == "--help"):
			usage()
			return 0
		case path == "" && arg != "" && !strings.HasPrefix(arg, "-"):
			path = arg
		default:
			usage()
			return 2
		}
	}
	if path == "" {
		usage()
		return 2
	}
	var screen *os.File
	if monitor {
		screen, _ = stderr.(*os.File)
		if !supportsStatusView(screen) {
			fmt.Fprintln(stderr, "pipej: --monitor requires an ANSI terminal on stderr")
			return 2
		}
	}
	path, err := configPath(path)
	if err != nil {
		return configExit(err, stderr)
	}
	cfg, err := config.Load(path)
	if err != nil {
		fmt.Fprintln(stderr, name+":", err)
		return 2
	}
	ctx, cancel := signalContext(screen != nil)
	defer cancel()
	return serve(ctx, cfg, nil, screen, stderr, true, nil)
}

type bridgeStatus struct {
	mu        sync.Mutex
	started   time.Time
	source    source.Status
	broker    mqtt.Status
	received  uint64
	rejected  uint64
	lastInput time.Time
	store     *telemetry.Store
}

func (d *bridgeStatus) update(apply func()) {
	if d == nil {
		return
	}
	d.mu.Lock()
	defer d.mu.Unlock()
	apply()
}

func (d *bridgeStatus) recordInput(at time.Time, rejected bool) {
	d.update(func() {
		d.received++
		d.lastInput = at
		if rejected {
			d.rejected++
		}
	})
}

func serve(parent context.Context, cfg config.Config, input io.Reader, screen *os.File, stderr io.Writer, managed bool, diag *bridgeStatus) int {
	if output, ok := stderr.(*os.File); ok {
		stderr = terminalOutput{output}
	}
	root, err := localstate.RuntimeDir()
	if err != nil {
		fmt.Fprintln(stderr, name+":", err)
		return 2
	}
	lock, err := localstate.Lock(root, localstate.DeviceKey(cfg.Device, cfg.Mock))
	if err != nil {
		fmt.Fprintln(stderr, name+": device", err)
		return 2
	}
	defer lock.Close()
	var plan source.Plan
	if managed {
		plan, err = source.Prepare(cfg, root)
		if err == nil {
			err = plan.Check(parent)
		}
		if parent.Err() != nil {
			return 0
		}
		if err != nil {
			fmt.Fprintln(stderr, name+":", err)
			return 2
		}
	}
	ctx, cancel := context.WithCancel(parent)
	defer cancel()
	store := telemetry.NewStore(cfg.Source.Definitions(), cfg.Source.Basis(), cfg.Mock)
	var report func(mqtt.Status)
	var viewDone <-chan struct{}
	// MQTT and source retries can log concurrently. Serialize writes so the
	// inherited descriptor flags are restored even when stderr is backlogged.
	var logMu sync.Mutex
	logf := func(message string) {
		logMu.Lock()
		defer logMu.Unlock()
		fmt.Fprintln(stderr, name+":", message)
	}
	if screen != nil {
		diag = &bridgeStatus{}
		logf = nil
	}
	if diag != nil {
		diag.update(func() {
			diag.started = time.Now()
			diag.store = store
			diag.broker.Phase = "connecting"
			if !managed {
				diag.source.Phase = "stdin"
			}
		})
		report = func(s mqtt.Status) {
			diag.update(func() { diag.broker = s })
		}
	}
	if screen != nil {
		viewDone = startStatusView(ctx, screen, diag, cfg)
	}
	result := make(chan error, 1)
	go func() {
		if managed {
			result <- runManaged(ctx, plan, cfg, store, diag, logf)
		} else {
			// The legacy caller owns stdin. Shutdown never waits for a stuck writer.
			result <- readSource(ctx, input, cfg.Source, store, diag)
		}
		cancel()
	}()
	mqtt.Run(ctx, cfg.Broker, mqtt.NewLayout(cfg, version), store, logf, report)
	cancel()
	if viewDone != nil {
		<-viewDone
	}
	if managed {
		return sourceExit(<-result, stderr)
	}
	select {
	case err := <-result:
		return sourceExit(err, stderr)
	default:
		return 0
	}
}

func sourceExit(err error, stderr io.Writer) int {
	if err != nil {
		fmt.Fprintln(stderr, name+":", err)
		if errors.Is(err, source.ErrAsmondRejected) {
			return 2
		}
		return 1
	}
	return 0
}

func runManaged(ctx context.Context, plan source.Plan, cfg config.Config, store *telemetry.Store, diag *bridgeStatus, logf func(string)) error {
	endState := telemetry.EOF
	err := plan.Run(ctx, func(raw []byte, at time.Time) (source.FrameState, error) {
		obs, err := readObservation(cfg.Source, raw, at)
		if err != nil {
			diag.recordInput(at, true)
			return source.Observation, err
		}
		if obs.State.Terminal() {
			// Withhold the final classification until owned child processes exit.
			diag.recordInput(at, !store.Apply(telemetry.Observation{Basis: obs.Basis, ReceivedAt: at, State: telemetry.Waiting}))
			switch obs.State {
			case telemetry.Ended:
				endState = telemetry.Ended
				return source.Completed, nil
			case telemetry.Stopped:
				endState = telemetry.Stopped
				return source.Stopped, nil
			default:
				return source.Failed, nil
			}
		}
		frame := source.Progress
		if obs.State == telemetry.Fresh && obs.Deadline.After(at) {
			for _, reading := range obs.Readings {
				if reading.Value != nil && (reading.Deadline.IsZero() || reading.Deadline.After(at)) {
					frame = source.Observation
					break
				}
			}
		}
		applied := store.Apply(obs)
		diag.recordInput(at, !applied)
		if !applied {
			frame = source.Progress
		}
		return frame, nil
	}, func(s source.Status) {
		diag.update(func() { diag.source = s })
		switch s.Phase {
		case "starting":
			endState = telemetry.EOF
			store.BeginSourceGeneration()
		case "stopping", "backoff":
			store.End(telemetry.Failed)
		}
		if s.Phase == "backoff" && logf != nil {
			logf("source: " + s.Error + ". Retrying with backoff.")
		}
	})
	if err != nil {
		store.End(telemetry.Failed)
	} else if ctx.Err() == nil {
		store.End(endState)
	} else {
		store.End(telemetry.Stopped)
	}
	return err
}
