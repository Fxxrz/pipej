// Package mqtt publishes the latest store state through a single MQTT session.
package mqtt

import (
	"context"
	"errors"
	"time"

	"pipej/internal/config"
	"pipej/internal/telemetry"
)

const (
	publishInterval  = time.Second
	birthMinInterval = 10 * time.Second
	maxBackoff       = 30 * time.Second
	shutdownTimeout  = 1500 * time.Millisecond
)

var errIdleStop = errors.New("MQTT session stopped between operations")

type session interface {
	publish(context.Context, string, bool, []byte) error
	done() <-chan struct{}
	births() <-chan struct{}
}

type Status struct {
	Phase       string
	LastError   string
	Attempts    uint64
	Disconnects uint64
	Published   uint64
	LastPublish time.Time
}

// Run owns all connections. Each failed connection is closed before retrying.
// A status observer may be used independently of the rate-limited log.
func Run(ctx context.Context, broker config.Broker, layout Layout, store *telemetry.Store, logf func(string), report func(Status)) {
	delay := time.Second
	var lastLogged time.Time
	var status Status
	update := func() {
		if report != nil {
			report(status)
		}
	}
	setPhase := func(phase string) {
		status.Phase = phase
		update()
	}
	var published func()
	if report != nil {
		published = func() {
			status.Published++
			status.LastPublish = time.Now()
			update()
		}
	}
	for ctx.Err() == nil {
		status.Attempts++
		setPhase("connecting")
		started := time.Now()
		conn, err := open(ctx, broker, layout)
		if err == nil {
			setPhase("connected")
			ticker := time.NewTicker(publishInterval)
			err = runSession(ctx, conn, layout, store, ticker.C, time.Now, published)
			ticker.Stop()
			if ctx.Err() != nil {
				store.End(telemetry.Stopped)
				graceful := false
				// Only send a final packet if the preceding QoS 1 operation
				// completed. A canceled Paho publish may remain in flight.
				if err == errIdleStop {
					flushCtx, cancel := context.WithTimeout(context.Background(), shutdownTimeout)
					graceful = sendSnapshot(flushCtx, conn, layout, store, time.Now()) == nil
					if graceful && published != nil {
						published()
					}
					cancel()
				}
				conn.close(graceful)
				return
			}
			conn.close(false)
			status.Disconnects++
			if time.Since(started) >= maxBackoff {
				delay = time.Second
			}
		}
		if ctx.Err() != nil {
			return
		}
		if err != nil {
			status.LastError = err.Error()
			if logf != nil && time.Since(lastLogged) >= maxBackoff {
				logf(status.LastError + "; retrying with backoff")
				lastLogged = time.Now()
			}
		}
		setPhase("retrying")
		timer := time.NewTimer(delay)
		select {
		case <-ctx.Done():
			timer.Stop()
			return
		case <-timer.C:
		}
		delay = min(2*delay, maxBackoff)
	}
}

func runSession(ctx context.Context, c session, layout Layout, store *telemetry.Store, ticks <-chan time.Time, now func() time.Time, published func()) error {
	discover := func() error {
		if layout.DiscoveryTopic == "" {
			return nil
		}
		return c.publish(ctx, layout.DiscoveryTopic, true, layout.discovery)
	}
	if err := discover(); err != nil {
		return err
	}
	send := func() error {
		err := sendSnapshot(ctx, c, layout, store, now())
		if err == nil && published != nil {
			published()
		}
		return err
	}
	if err := send(); err != nil {
		return err
	}
	var lastBirth time.Time
	pending := false
	for {
		select {
		case <-ctx.Done():
			return errIdleStop
		case <-c.done():
			return errLost
		case <-ticks:
			select {
			case <-c.births():
				pending = true
			default:
			}
			if pending && now().Sub(lastBirth) >= birthMinInterval {
				if err := discover(); err != nil {
					return err
				}
				pending, lastBirth = false, now()
			}
			if err := send(); err != nil {
				return err
			}
		}
	}
}

func sendSnapshot(ctx context.Context, c session, layout Layout, store *telemetry.Store, now time.Time) error {
	return c.publish(ctx, layout.SnapshotTopic, false, encode(store.Snapshot(now)))
}
