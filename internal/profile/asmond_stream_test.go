package profile

import (
	"bytes"
	"os"
	"path/filepath"
	"testing"
	"time"

	"pipej/internal/jsonl"
	"pipej/internal/telemetry"
)

func TestAsmondSharedStreamFixtures(t *testing.T) {
	dir := os.Getenv("PIPEJ_TEST_ASMOND")
	if !filepath.IsAbs(dir) {
		t.Skip("set PIPEJ_TEST_ASMOND to verify Asmond's generated protocol fixtures")
	}
	dir = filepath.Join(dir, "tests", "fixtures", "stream-v1")
	for _, tc := range []struct {
		name, receiver string
		state          telemetry.State
		cpu, pressure  bool
	}{
		{"healthy", "12:00:01", telemetry.Fresh, true, true},
		{"partial", "12:00:01", telemetry.Fresh, true, false},
		{"stale", "12:00:06", telemetry.Stale, false, false},
		{"clock-gap", "12:05:00", telemetry.Stale, false, false},
		{"terminal", "12:00:01", telemetry.Ended, false, false},
		{"stopped", "12:00:01", telemetry.Stopped, false, false},
		{"error", "12:00:01", telemetry.Failed, false, false},
		{"waiting", "12:00:01", telemetry.Waiting, false, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			at, err := time.Parse(time.RFC3339, "2026-12-10T"+tc.receiver+"Z")
			if err != nil {
				t.Fatal(err)
			}
			body, err := os.ReadFile(filepath.Join(dir, tc.name+".jsonl"))
			if err != nil {
				t.Fatal(err)
			}
			line, err := jsonl.NewReader(bytes.NewReader(body)).Read()
			if err != nil {
				t.Fatal(err)
			}
			obj, err := jsonl.Object(line)
			if err != nil {
				t.Fatal(err)
			}
			p, err := NewAsmond([]string{"cpu_usage", "ram_used", "ram_pressure"}, true)
			if err != nil {
				t.Fatal(err)
			}
			obs, err := p.Read(obj, at)
			if err != nil {
				t.Fatal(err)
			}
			store := telemetry.NewStore(p.Definitions(), p.Basis(), true)
			store.Apply(obs)
			s := store.Snapshot(at)
			if s.State != tc.state || s.Metrics["cpu_usage"].Available != tc.cpu ||
				s.Metrics["ram_used"].Available != tc.cpu || s.Metrics["ram_pressure"].Available != tc.pressure {
				t.Fatalf("unexpected snapshot: %+v", s)
			}
			if tc.cpu && s.Metrics["cpu_usage"].Value != float64(0) {
				t.Fatal("numeric zero CPU usage was lost")
			}
		})
	}
}
