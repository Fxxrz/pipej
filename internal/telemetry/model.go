// Package telemetry owns source-independent measurements and freshness.
package telemetry

import (
	"slices"
	"strings"
	"sync"
	"time"
)

const MaxMetrics = 32

// Keep a bounded record of UTC timestamps for sources with an ordered sequence.
const recentTimesLimit = 128

type Kind string

const (
	Number  Kind = "number"
	Integer Kind = "integer"
	Boolean Kind = "boolean"
)

type Definition struct {
	ID   string
	Name string
	Kind Kind
	Unit string
}

func ValidID(id string) bool {
	if len(id) == 0 || len(id) > 40 {
		return false
	}
	for i, c := range id {
		if !(c >= 'a' && c <= 'z' || c >= '0' && c <= '9' || (i > 0 && (c == '_' || c == '-'))) {
			return false
		}
	}
	return true
}

func ValidUnit(kind Kind, unit string) bool {
	if kind == Boolean {
		return unit == ""
	}
	return (kind == Number || kind == Integer) && slices.Contains(
		[]string{"", "%", "W", "mW", "V", "A", "°C", "B", "s", "Hz", "rpm", "Pa", "hPa", "ppm", "mm", "m", "lx"}, unit)
}

type Basis string

const (
	SourceTime Basis = "source_timestamp"
	SourceAge  Basis = "source_age"
	Receive    Basis = "receive_time"
)

type State string

const (
	Waiting      State = "waiting"
	Fresh        State = "fresh"
	Stale        State = "stale"
	Ended        State = "ended"
	Stopped      State = "stopped"
	Failed       State = "error"
	EOF          State = "eof"
	Disconnected State = "disconnected"
)

func (s State) Terminal() bool {
	return s == Ended || s == Stopped || s == Failed || s == EOF || s == Disconnected
}

type Reading struct {
	// Value is a finite float64, a safe int64, a bool, or nil.
	Value      any
	Status     string
	Provenance string
	Deadline   time.Time
	expired    bool
}

type Observation struct {
	State      State
	Status     string
	Basis      Basis
	ObservedAt time.Time
	ReceivedAt time.Time
	Deadline   time.Time
	Sequence   *float64
	Readings   map[string]Reading
}

type Metric struct {
	Type       Kind       `json:"type"`
	Unit       string     `json:"unit,omitempty"`
	Value      any        `json:"value"`
	Available  bool       `json:"available"`
	Status     string     `json:"status"`
	Provenance string     `json:"provenance,omitempty"`
	ValidUntil *time.Time `json:"valid_until,omitempty"`
}

type Snapshot struct {
	Schema     int               `json:"schema"`
	State      State             `json:"state"`
	Status     string            `json:"source_status,omitempty"`
	TimeBasis  Basis             `json:"time_basis"`
	Mock       bool              `json:"mock"`
	ObservedAt *time.Time        `json:"observed_at,omitempty"`
	ReceivedAt *time.Time        `json:"received_at,omitempty"`
	ValidUntil *time.Time        `json:"valid_until,omitempty"`
	Metrics    map[string]Metric `json:"metrics"`
}

type Store struct {
	mu           sync.Mutex
	definitions  []Definition
	mock         bool
	latest       Observation
	highTime     time.Time
	prunedTime   time.Time
	recentTimes  [recentTimesLimit]time.Time
	nextTime     int
	highSequence float64
	hasSequence  bool
}

func NewStore(definitions []Definition, basis Basis, mock bool) *Store {
	return &Store{
		definitions: slices.Clone(definitions), mock: mock,
		latest: Observation{State: Waiting, Basis: basis},
	}
}

// BeginSourceGeneration discards the previous readings and its source-local
// sequence while retaining the greatest trusted UTC observation as the cross-run watermark.
func (s *Store) BeginSourceGeneration() {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.latest = Observation{State: Waiting, Basis: s.latest.Basis}
	s.hasSequence = false
}

// Apply takes ownership of the observation. Older observations cannot reinstate
// availability, including after an explicit unavailable transition.
func (s *Store) Apply(next Observation) bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.latest.State.Terminal() {
		return false
	}
	if !next.State.Terminal() {
		if s.isReplay(next) {
			return false
		}
		// A stale source timestamp with known age is still a seen
		// observation. An unknown clock cannot advance a watermark.
		if !next.Deadline.IsZero() {
			if next.Sequence != nil && (s.hasSequence || next.ObservedAt.After(s.highTime)) {
				s.highSequence, s.hasSequence = *next.Sequence, true
			}
			s.rememberTime(next.ObservedAt, next.Sequence != nil)
		}
	}
	s.latest = next
	return true
}

func (s *Store) isReplay(next Observation) bool {
	stamp := next.ObservedAt
	if next.Sequence != nil && s.hasSequence {
		// The sequence orders new observations through a wall-clock rollback.
		// Previously seen UTC times and times outside retained history cannot renew a lease.
		return *next.Sequence < s.highSequence ||
			next.State == Fresh && (*next.Sequence == s.highSequence || s.seenTime(stamp))
	}
	return !stamp.IsZero() && (stamp.Before(s.highTime) || next.State == Fresh && stamp.Equal(s.highTime))
}

func (s *Store) seenTime(stamp time.Time) bool {
	if stamp.IsZero() || stamp.After(s.highTime) {
		return false
	}
	if stamp.Equal(s.highTime) || !stamp.After(s.prunedTime) {
		return true
	}
	for _, seen := range &s.recentTimes {
		if stamp.Equal(seen) {
			return true
		}
	}
	return false
}

func (s *Store) rememberTime(stamp time.Time, ordered bool) {
	if stamp.IsZero() || s.seenTime(stamp) {
		return
	}
	if stamp.After(s.highTime) {
		s.highTime = stamp
	}
	if ordered {
		// Preserve a conservative floor when dropping entries to bound memory.
		if previous := s.recentTimes[s.nextTime]; previous.After(s.prunedTime) {
			s.prunedTime = previous
		}
		s.recentTimes[s.nextTime] = stamp
		s.nextTime = (s.nextTime + 1) % recentTimesLimit
	}
}

func (s *Store) End(state State) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if !s.latest.State.Terminal() {
		s.latest.State, s.latest.Status = state, ""
	}
}

func (s *Store) Snapshot(now time.Time) Snapshot {
	s.mu.Lock()
	defer s.mu.Unlock()
	o := s.latest
	if o.State == Fresh && !beforeDeadline(now, o.Deadline) {
		o.State, o.Status = Stale, "expired"
		s.latest = o
	}
	snapshot := Snapshot{
		Schema: 1, State: o.State, Status: o.Status, TimeBasis: o.Basis, Mock: s.mock,
		ObservedAt: utc(o.ObservedAt), ReceivedAt: utc(o.ReceivedAt),
		ValidUntil: utc(o.Deadline), Metrics: make(map[string]Metric, len(s.definitions)),
	}
	for _, def := range s.definitions {
		reading := o.Readings[def.ID]
		deadline := o.Deadline
		if !reading.Deadline.IsZero() && reading.Deadline.Before(deadline) {
			deadline = reading.Deadline
		}
		metric := Metric{Type: def.Kind, Unit: def.Unit, Status: reading.Status, Provenance: reading.Provenance}
		if metric.Status == "" {
			metric.Status = "missing"
		}
		if o.State == Fresh && reading.Value != nil {
			metric.Available = !reading.expired && beforeDeadline(now, deadline)
			if metric.Available {
				metric.Value, metric.ValidUntil = reading.Value, utc(deadline)
			} else {
				metric.Status = "expired"
				reading.expired = true
				o.Readings[def.ID] = reading
			}
		} else if reading.Value != nil {
			metric.Status = "source_" + string(o.State)
		}
		snapshot.Metrics[def.ID] = metric
	}
	return snapshot
}

// Use the original local monotonic budget and also expire after observable
// wall time advances past it (including sleep on hosts that pause the clock).
func beforeDeadline(now, deadline time.Time) bool {
	return now.Before(deadline) && now.UTC().Before(deadline.UTC())
}

func utc(t time.Time) *time.Time {
	if t.IsZero() {
		return nil
	}
	value := t.UTC()
	return &value
}

func ValidName(name string) bool {
	return len(name) > 0 && len(name) <= 80 && strings.TrimSpace(name) == name &&
		!strings.ContainsFunc(name, func(r rune) bool { return r < ' ' || r == 127 })
}
