package mqtt

import (
	"context"
	"encoding/json"
	"testing"
	"time"

	"pipej/internal/config"
	"pipej/internal/profile"
	"pipej/internal/telemetry"
)

type publication struct {
	topic   string
	retain  bool
	payload []byte
}

type fakeSession struct {
	sent   chan publication
	closed chan struct{}
	birth  chan struct{}
}

func (f fakeSession) publish(ctx context.Context, topic string, retain bool, p []byte) error {
	select {
	case f.sent <- publication{topic, retain, p}:
		return nil
	case <-ctx.Done():
		return ctx.Err()
	}
}

func (f fakeSession) done() <-chan struct{}   { return f.closed }
func (f fakeSession) births() <-chan struct{} { return f.birth }

func TestSessionPublishesLatestAcrossExpiryAndBirth(t *testing.T) {
	source, err := profile.NewAsmond([]string{"cpu_usage"}, true)
	if err != nil {
		t.Fatal(err)
	}
	cfg := config.Config{Mock: true, Source: source, Device: "07ca2b00517f4ea779533e26", HA: &config.HomeAssistant{Prefix: "ha_test", Name: "Fixture"}}
	layout := NewLayout(cfg, "test-version")
	cfg.Mock = false
	if live := NewLayout(cfg, "test-version"); live.ClientID == layout.ClientID || live.SnapshotTopic == layout.SnapshotTopic || live.DiscoveryTopic == layout.DiscoveryTopic {
		t.Fatal("live/mock scope collision")
	}
	store := telemetry.NewStore(source.Definitions(), source.Basis(), true)
	start := time.Now()
	store.Apply(telemetry.Observation{Basis: source.Basis(), State: telemetry.Fresh, Deadline: start.Add(time.Second),
		Readings: map[string]telemetry.Reading{"cpu_usage": {Value: 4.0}}})
	fake := fakeSession{make(chan publication), make(chan struct{}), make(chan struct{}, 1)}
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	ticks, clock := make(chan time.Time), make(chan time.Time)
	done := make(chan error, 1)
	go func() { done <- runSession(ctx, fake, layout, store, ticks, func() time.Time { return <-clock }, nil) }()
	recv := func() publication {
		t.Helper()
		select {
		case p := <-fake.sent:
			return p
		case <-ctx.Done():
			t.Fatal("missing publication")
			return publication{}
		}
	}
	first := recv()
	if first.topic != layout.DiscoveryTopic || !first.retain {
		t.Fatalf("discovery retention %v", first)
	}
	clock <- start
	check := func(want telemetry.State) {
		t.Helper()
		p := recv()
		var s telemetry.Snapshot
		err := json.Unmarshal(p.payload, &s)
		if err != nil || p.retain || p.topic != layout.SnapshotTopic || s.State != want || s.Metrics["cpu_usage"].Available != (want == telemetry.Fresh) {
			t.Fatalf("snapshot state %v, payload %s: %v", want, p.payload, err)
		}
	}
	check(telemetry.Fresh)
	fake.birth <- struct{}{}
	ticks <- start.Add(time.Second)
	clock <- start.Add(time.Second)
	if afterBirth := recv(); !afterBirth.retain || string(first.payload) != string(afterBirth.payload) {
		t.Fatal("birth changed discovery identity or retention")
	}
	clock <- start.Add(time.Second)
	clock <- start.Add(time.Second)
	check(telemetry.Stale)
	fake.birth <- struct{}{}
	ticks <- start.Add(2 * time.Second)
	clock <- start.Add(2 * time.Second)
	clock <- start.Add(2 * time.Second)
	check(telemetry.Stale)
	close(fake.closed)
	if err := <-done; err != errLost {
		t.Fatalf("disconnect: %v", err)
	}
}
