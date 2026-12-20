package telemetry

import (
	"testing"
	"time"
)

func TestLatestAgeAndReplay(t *testing.T) {
	now := time.Now()
	store := NewStore([]Definition{{ID: "x", Kind: Number}}, SourceAge, true)
	obs := func(seq float64, stamp, deadline time.Time) Observation {
		return Observation{State: Fresh, Basis: SourceAge, ObservedAt: stamp, Deadline: deadline,
			Sequence: &seq, Readings: map[string]Reading{"x": {Value: 0.0, Deadline: now.Add(2 * time.Second)}}}
	}
	first := obs(1, now, now.Add(5*time.Second))
	store.Apply(first)
	if v := store.Snapshot(now).Metrics["x"]; !v.Available || v.Value != 0.0 {
		t.Fatalf("numeric zero %v", v)
	}
	store.Apply(obs(1, now, now.Add(time.Hour)))
	if got := store.Snapshot(now.Add(2 * time.Second)); got.State != Fresh || got.Metrics["x"].Available {
		t.Fatalf("individual timeout %v", got)
	}
	store.Apply(obs(2, now, now.Add(time.Hour)))
	if got := store.Snapshot(now.Add(5 * time.Second)); got.State != Stale || got.Metrics["x"].Available {
		t.Fatalf("duplicate stamp renewed value %v", got)
	}
	store.Apply(obs(1, now.Add(time.Second), now.Add(time.Hour)))
	if store.Snapshot(now).State != Stale {
		t.Fatal("repeat sequence revived source")
	}
	stale := obs(3, now.Add(6*time.Second), now.Add(6*time.Second))
	stale.State = Stale
	store.Apply(stale)
	store.Apply(obs(3, stale.ObservedAt, now.Add(time.Hour)))
	if store.Snapshot(now).State != Stale {
		t.Fatal("already seen stale observation became fresh")
	}
	store.Apply(obs(4, now.Add(7*time.Second), now.Add(time.Hour)))
	if store.Snapshot(now).State != Fresh {
		t.Fatal("new observation discarded")
	}
	store.End(EOF)
	store.Apply(obs(5, now.Add(8*time.Second), now.Add(time.Hour)))
	if got := store.Snapshot(now); got.State != EOF || got.Metrics["x"].Available {
		t.Fatalf("EOF not terminal: %v", got)
	}
}

func TestWallAndMonotonicExpiryNeverRevive(t *testing.T) {
	start := time.Now()
	store := NewStore([]Definition{{ID: "x", Kind: Number}}, Receive, false)
	store.Apply(Observation{State: Fresh, Basis: Receive, ReceivedAt: start, Deadline: start.Add(time.Minute),
		Readings: map[string]Reading{"x": {Value: 10.0, Deadline: start.Add(time.Second)}}})
	if got := store.Snapshot(start.Add(2 * time.Second).UTC()); got.State != Fresh || got.Metrics["x"].Available {
		t.Fatalf("wall jump across metric deadline: %v", got)
	}
	if got := store.Snapshot(start.Add(100 * time.Millisecond)); got.Metrics["x"].Available {
		t.Fatal("clock reversal revived metric")
	}
	if got := store.Snapshot(start.Add(time.Minute).UTC()); got.State != Stale {
		t.Fatal("wall jump across source deadline")
	}
	if got := store.Snapshot(start); got.State != Stale {
		t.Fatal("clock reversal revived source")
	}
}

func TestAuthoritativeSequenceSurvivesWallRollback(t *testing.T) {
	now := time.Now()
	store := NewStore([]Definition{{ID: "x", Kind: Number}}, SourceAge, false)
	obs := func(seq float64, stamp time.Time, value float64) Observation {
		return Observation{State: Fresh, Basis: SourceAge, ObservedAt: stamp, Deadline: now.Add(time.Second),
			Sequence: &seq, Readings: map[string]Reading{"x": {Value: value}}}
	}
	store.Apply(obs(1, now, 1))
	store.Apply(obs(2, now.Add(-time.Hour), 2))
	store.Apply(obs(1, now, 1))
	store.Apply(obs(3, now.Add(-time.Hour), 3))
	if got := store.Snapshot(now); got.Metrics["x"].Value != 2.0 {
		t.Fatalf("UTC rollback, replay, or repeated timestamp handled incorrectly: %v", got)
	}
}

func TestManagedGenerationKeepsUTCReplayGuard(t *testing.T) {
	start := time.Now()
	first, next := 9.0, 1.0
	store := NewStore([]Definition{{ID: "x", Kind: Number}}, SourceAge, true)
	if !store.Apply(Observation{State: Fresh, ObservedAt: start, Deadline: start.Add(time.Minute), Sequence: &first}) {
		t.Fatal("initial observation rejected")
	}
	store.End(Failed)
	store.BeginSourceGeneration()
	if store.Apply(Observation{State: Fresh, ObservedAt: start.Add(-time.Second), Deadline: start.Add(time.Minute), Sequence: &next}) {
		t.Fatal("previous UTC observation replayed across generations")
	}
	if !store.Apply(Observation{State: Fresh, ObservedAt: start.Add(time.Second), Deadline: start.Add(time.Minute), Sequence: &next}) {
		t.Fatal("new observation with a restarted sequence was rejected")
	}
}

func TestReplayGuardRetainsPrunedTimes(t *testing.T) {
	start := time.Now()
	store := NewStore(nil, SourceAge, false)
	for i := 0; i <= recentTimesLimit; i++ {
		stamp := start.Add(time.Duration(i) * time.Second)
		seq := float64(i)
		if !store.Apply(Observation{State: Fresh, ObservedAt: stamp, Deadline: stamp.Add(time.Minute), Sequence: &seq}) {
			t.Fatal("new observation rejected")
		}
	}
	seq := float64(recentTimesLimit + 1)
	if store.Apply(Observation{State: Fresh, ObservedAt: start, Deadline: start.Add(time.Hour), Sequence: &seq}) {
		t.Fatal("an evicted timestamp renewed the lease")
	}
}
