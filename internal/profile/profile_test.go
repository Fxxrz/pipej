package profile

import (
	"fmt"
	"strings"
	"testing"
	"time"

	"pipej/internal/jsonl"
	"pipej/internal/telemetry"
)

var testTime = time.Date(2026, 12, 7, 10, 0, 0, 0, time.UTC)

func parse(t *testing.T, raw string) map[string]any {
	t.Helper()
	root, err := jsonl.Object([]byte(raw))
	if err != nil {
		t.Fatal(err)
	}
	return root
}

func TestAsmondCompleteAndPartial(t *testing.T) {
	now := testTime.Add(750 * time.Millisecond)
	a, _ := NewAsmond([]string{"cpu_usage", "cpu_power", "gpu_power", "ram_used", "ram_pressure", "cpu_temp", "soc_power", "package_power", "battery_charging"}, true)
	root := parse(t, `{
	  "schema":1,"type":"recording_snapshot","timestamp":"2026-12-07T10:00:00Z",
	  "recording_schema":1,"mock":true,"state":"fresh","available":true,
	  "sample_age_s":2,"stale_after_s":5,"interval_s":1,"reason":null,
	  "sample":{"schema":1,"type":"sample","timestamp":"2026-12-07T09:59:58Z","monotonic_s":10,
	    "groups":{"cpu":{"host_usage_pct":0},"power":{"cpu_power_mw":1250,"gpu_power_mw":null,"soc_power_mw":6000,"total_label":"Package"},
	      "memory":{"used_bytes":4096,"pressure_pct":88,"read_status":{"total":"ok","vm_stat":"ok","pressure":"unavailable"}},
	      "temperatures":{"cpu_temp_avg_c":39.5,"source":"AppleSMC"},
	      "battery":{"charging":false},"processes":{"top_cpu":[{"pid":5,"name":"PRIVATE_FIXTURE_ONLY"}]},
	      "additive_future":{"nested":{"extra":[]}}},
	    "sources":{"cpu":{"status":"ok"},"power":{"status":"partial","received_age_s":1},
	      "memory":{"status":"partial"},"memory.pressure":{"status":"unavailable"},
	      "temperatures":{"status":"ok","powermetrics":{"status":"stale"}},"battery":{"status":"ok"}}}}`)
	obs, err := a.Read(root, now)
	if err != nil {
		t.Fatal(err)
	}
	if obs.Deadline.Sub(now) != 2249500*time.Microsecond || obs.Basis != telemetry.SourceAge {
		t.Fatalf("source duration or basis %#v", obs)
	}
	store := telemetry.NewStore(a.Definitions(), a.Basis(), true)
	store.Apply(obs)
	first := store.Snapshot(now)
	for id, want := range map[string]any{"cpu_usage": 0.0, "cpu_power": 1.25, "ram_used": int64(4096), "cpu_temp": 39.5, "battery_charging": false, "package_power": 6.0} {
		if r := first.Metrics[id]; !r.Available || r.Value != want {
			t.Fatalf("%s = %v, want %v", id, r, want)
		}
	}
	for _, id := range []string{"gpu_power", "ram_pressure", "soc_power"} {
		if r := first.Metrics[id]; r.Available || r.Value != nil {
			t.Fatalf("unsupported measurement %s = %v", id, r)
		}
	}
	if got := store.Snapshot(now.Add(1300 * time.Millisecond)); got.Metrics["cpu_power"].Available || !got.Metrics["cpu_usage"].Available {
		t.Fatalf("upstream cache expired independently: %#v", got)
	}
}

func TestAsmondEnvelopeStatesAndProvenance(t *testing.T) {
	a, _ := NewAsmond([]string{"cpu_usage"}, false)
	template := `{"schema":%s,"type":"recording_snapshot","timestamp":"2026-12-07T10:00:00Z","recording_schema":1,
	"mock":%s,"state":%q,"available":%t,"sample_age_s":%s,"stale_after_s":5,"interval_s":null,"reason":null,"sample":%s}`
	sample := `{"schema":1,"type":"sample","timestamp":"2026-12-07T10:00:00Z","monotonic_s":5,"sources":{},"groups":{}}`
	for _, row := range []struct {
		schema, mock, state, age, sample string
		available, valid                 bool
	}{
		{"1", "null", "waiting", "null", "null", false, true},
		{"1", "false", "fresh", "0", sample, true, true},
		{"1", "false", "stale", "null", sample, false, true},
		{"1", "false", "ended", "5", sample, false, true},
		{"1", "false", "stopped", "null", "null", false, true},
		{"1", "false", "error", "null", "null", false, true},
		{"1", "true", "fresh", "0", sample, true, false},
		{"1", "null", "fresh", "0", sample, true, false},
		{"1", "false", "fresh", "null", sample, true, false},
		{"1", "false", "fresh", "0", sample, false, false},
		{"2", "false", "fresh", "0", sample, true, false},
		{"1.0", "false", "fresh", "0", sample, true, false},
		{"1", "false", "unknown", "null", "null", false, false},
	} {
		root := parse(t, fmt.Sprintf(template, row.schema, row.mock, row.state, row.available, row.age, row.sample))
		o, err := a.Read(root, testTime)
		if (err == nil) != row.valid || row.valid && o.State != telemetry.State(row.state) {
			t.Fatalf("%+v => %v, %v", row, o, err)
		}
	}
}

func stringPtr(s string) *string { return &s }

func TestGenericMappingAndClocks(t *testing.T) {
	row := parse(t, `{"stamp":"2026-12-07T09:59:59.500Z","active":true,"chambers":[{"temp/air~C":23.25,"ok":true,"enabled":false}]}`)
	config := GenericConfig{TimeBasis: telemetry.SourceTime, TimestampPath: stringPtr("/stamp"), StaleAfterMS: 2000, AvailablePath: stringPtr("/active"),
		Metrics: []Mapping{
			{ID: "temp", Name: "Chamber air", Path: "/chambers/0/temp~1air~0C", Type: telemetry.Number, Unit: "°C", AvailablePath: stringPtr("/chambers/0/ok")},
			{ID: "enabled", Name: "Enabled", Path: "/chambers/0/enabled", Type: telemetry.Boolean},
			{ID: "missing", Name: "Missing", Path: "/chambers/0/missing", Type: telemetry.Integer},
			{ID: "index", Name: "Index", Path: "/chambers/00/enabled", Type: telemetry.Boolean},
			{ID: "type", Name: "Type", Path: "/active/enabled", Type: telemetry.Boolean},
			{ID: "value_type", Name: "Value type", Path: "/chambers/0/enabled", Type: telemetry.Number},
		}}
	ids := []string{"temp", "enabled", "missing", "index", "type", "value_type"}
	g, err := NewGeneric(config, ids, false)
	if err != nil {
		t.Fatal(err)
	}
	o, err := g.Read(row, testTime)
	if err != nil || o.Deadline.Sub(testTime) != 1500*time.Millisecond || o.Readings["temp"].Value != 23.25 || o.Readings["enabled"].Value != false {
		t.Fatalf("mapped source-time output: %#v %v", o, err)
	}
	for id, want := range map[string]string{"missing": "missing_path", "index": "invalid_index", "type": "invalid_path_type", "value_type": "invalid_type_or_range"} {
		if got := o.Readings[id]; got.Status != want || got.Value != nil {
			t.Fatalf("invalid path/type %s = %v", id, got)
		}
	}
	if _, err := g.Read(row, testTime.Add(-time.Second)); err == nil {
		t.Fatal("future stamp accepted as current")
	}
	config.TimeBasis, config.TimestampPath = telemetry.Receive, nil
	g, err = NewGeneric(config, ids, false)
	if err != nil {
		t.Fatal(err)
	}
	o, err = g.Read(row, testTime)
	if err != nil || o.Deadline.Sub(testTime) != 2*time.Second || !o.ObservedAt.IsZero() || o.Basis != telemetry.Receive {
		t.Fatalf("receive-time output %v %v", o, err)
	}
	row["active"] = "sometimes"
	o, _ = g.Read(row, testTime)
	if o.State != telemetry.Stale || o.Status != "invalid_availability_type" {
		t.Fatalf("availability error %v", o)
	}
}

func TestGenericConfigValidation(t *testing.T) {
	valid := Mapping{ID: "sample", Name: "Sample", Path: "/val", Type: telemetry.Integer, Unit: "B"}
	for _, bad := range []struct {
		id, path, unit string
	}{
		{"bad/+", "/val", "B"}, {"sample", "/~3", "B"}, {"sample", "/val", "bananas"},
		{"sample", "#/val", "B"}, {"sample", "", "B"}, {"sample", strings.Repeat("/x", 25), "B"},
	} {
		spec := valid
		spec.ID, spec.Path, spec.Unit = bad.id, bad.path, bad.unit
		if _, err := NewGeneric(GenericConfig{TimeBasis: telemetry.Receive, StaleAfterMS: 10, Metrics: []Mapping{spec}}, []string{bad.id}, true); err == nil {
			t.Fatalf("accepted invalid mapping %#v", spec)
		}
	}
	cfg := GenericConfig{TimeBasis: telemetry.Receive, StaleAfterMS: 10, Metrics: []Mapping{valid, valid}}
	if _, err := NewGeneric(cfg, []string{"sample"}, true); err == nil {
		t.Fatal("duplicate mapping ID allowed")
	}
	cfg.Metrics = cfg.Metrics[:1]
	if _, err := NewGeneric(cfg, []string{"sample", "sample"}, true); err == nil {
		t.Fatal("duplicate allowlist ID allowed")
	}
	g, _ := NewGeneric(cfg, []string{"sample"}, true)
	o, err := g.Read(parse(t, `{"val":9007199254740992}`), testTime)
	if err != nil || o.Readings["sample"].Value != nil {
		t.Fatal("unsafe integer allowed")
	}
}

func FuzzPointer(f *testing.F) {
	for _, seed := range []string{"/a/0/~01", "/a/01", "/", "#/a", "/~", "/~2"} {
		f.Add(seed)
	}
	f.Fuzz(func(t *testing.T, value string) {
		p, err := parsePointer(value)
		if err == nil {
			p.get(map[string]any{"a": []any{map[string]any{"~1": true}}})
		}
	})
}

func TestAsmondUsesWallAgeAndNestedTemperatureAge(t *testing.T) {
	a, err := NewAsmond([]string{"cpu_temp", "cpu_power"}, false)
	if err != nil {
		t.Fatal(err)
	}
	row := `{"schema":1,"type":"recording_snapshot","timestamp":"2026-12-07T10:00:00Z",
	  "recording_schema":1,"mock":false,"state":"fresh","available":true,
	  "sample_age_s":0.1,"stale_after_s":5,"interval_s":1,"reason":null,
	  "sample":{"schema":1,"type":"sample","timestamp":%q,"monotonic_s":10,
	    "groups":{"temperatures":{"cpu_temp_avg_c":39.5,"source":"AppleSMC"},"power":{"cpu_power_mw":5e-324}},
	    "sources":{"temperatures":{"status":"ok","powermetrics":{"status":"ok","received_age_s":4.8}},"power":{"status":"ok"}}}}`
	root := parse(t, fmt.Sprintf(row, "2026-12-07T09:59:59.899Z"))
	obs, err := a.Read(root, testTime)
	if err != nil {
		t.Fatal(err)
	}
	store := telemetry.NewStore(a.Definitions(), a.Basis(), false)
	store.Apply(obs)
	if got := store.Snapshot(testTime); !got.Metrics["cpu_temp"].Available || got.Metrics["cpu_power"].Available {
		t.Fatalf("initial cached temperature or underflowed power: %v", got)
	}
	if got := store.Snapshot(testTime.Add(150 * time.Millisecond)); got.State != telemetry.Fresh || got.Metrics["cpu_temp"].Available {
		t.Fatalf("nested temperature age did not expire: %v", got)
	}
	contradictory := strings.ReplaceAll(strings.ReplaceAll(row, "AppleSMC", "powermetrics"), `"status":"ok","received_age_s"`, `"status":"stale","received_age_s"`)
	bad, err := a.Read(parse(t, fmt.Sprintf(contradictory, "2026-12-07T09:59:59.899Z")), testTime)
	if err != nil || bad.Readings["cpu_temp"].Value != nil {
		t.Fatalf("explicitly unavailable powermetrics temperature emitted: %v, %v", bad, err)
	}
	stale := parse(t, fmt.Sprintf(row, "2026-12-07T09:59:51Z"))
	obs, err = a.Read(stale, testTime)
	if err != nil || !obs.Deadline.Equal(testTime) {
		t.Fatalf("older original sample was renewed: %v, %v", obs, err)
	}
	ahead := parse(t, fmt.Sprintf(row, "2026-12-07T10:00:01Z"))
	if obs, err = a.Read(ahead, testTime); err != nil || obs.State != telemetry.Stale {
		t.Fatalf("clock ahead: %v, %v", obs, err)
	}
}

func TestAsmondFutureStaleFrameDoesNotPoisonNextGeneration(t *testing.T) {
	a, err := NewAsmond([]string{"cpu_usage"}, true)
	if err != nil {
		t.Fatal(err)
	}
	const row = `{"schema":1,"type":"recording_snapshot","timestamp":%q,"recording_schema":1,
	  "mock":true,"state":%q,"available":%t,"sample_age_s":0,"stale_after_s":5,"interval_s":1,"reason":null,
	  "sample":{"schema":1,"type":"sample","timestamp":%q,"monotonic_s":%d,
	    "groups":{"cpu":{"host_usage_pct":17}},"sources":{"cpu":{"status":"ok"}}}}`
	store := telemetry.NewStore(a.Definitions(), a.Basis(), true)
	ahead := testTime.Add(time.Hour).Format(time.RFC3339)
	bad := parse(t, fmt.Sprintf(row, ahead, "stale", false, ahead, 100))
	stale, err := a.Read(bad, testTime)
	if err != nil || stale.Status != "source_clock_ahead" || !stale.ObservedAt.IsZero() || !store.Apply(stale) {
		t.Fatalf("untrusted clock was not marked unavailable: %v, %v", stale, err)
	}
	store.BeginSourceGeneration()
	current := testTime.Format(time.RFC3339)
	fresh, err := a.Read(parse(t, fmt.Sprintf(row, current, "fresh", true, current, 1)), testTime)
	if err != nil || !store.Apply(fresh) || !store.Snapshot(testTime).Metrics["cpu_usage"].Available {
		t.Fatalf("clock correction blocked a fresh measurement: %v", err)
	}
}

func TestAsmondReplayGuardSurvivesClockCorrection(t *testing.T) {
	a, err := NewAsmond([]string{"cpu_usage"}, true)
	if err != nil {
		t.Fatal(err)
	}
	frame := func(stamp, emitted time.Time, seq, value int) map[string]any {
		return parse(t, fmt.Sprintf(`{"schema":1,"type":"recording_snapshot","timestamp":%q,"recording_schema":1,
		  "mock":true,"state":"fresh","available":true,"sample_age_s":0,"stale_after_s":5,"interval_s":1,"reason":null,
		  "sample":{"schema":1,"type":"sample","timestamp":%q,"monotonic_s":%d,
		    "groups":{"cpu":{"host_usage_pct":%d}},"sources":{"cpu":{"status":"ok"}}}}`,
			emitted.Format(time.RFC3339), stamp.Format(time.RFC3339), seq, value))
	}
	store := telemetry.NewStore(a.Definitions(), a.Basis(), true)
	apply := func(root map[string]any, received time.Time) bool {
		obs, err := a.Read(root, received)
		if err != nil {
			t.Fatal(err)
		}
		return store.Apply(obs)
	}
	prior := frame(testTime, testTime, 10, 42)
	if !apply(prior, testTime) || store.Snapshot(testTime.Add(6 * time.Second)).Metrics["cpu_usage"].Available {
		t.Fatal("original measurement should expire before the clock correction")
	}
	newTime := testTime.Add(-2 * time.Second)
	if !apply(frame(newTime, newTime, 11, 19), newTime) {
		t.Fatal("a new ordered measurement should survive the clock correction")
	}
	for _, seen := range []time.Time{testTime, newTime} {
		if apply(frame(seen, testTime, 12, 42), testTime) {
			t.Fatal("an already seen UTC timestamp renewed its lease in the same generation")
		}
	}
	store.End(telemetry.Failed)
	store.BeginSourceGeneration()
	if apply(prior, testTime) || store.Snapshot(testTime).Metrics["cpu_usage"].Available {
		t.Fatal("the expired original observation became available after restart")
	}
	stale := frame(testTime, testTime, 1, 42)
	stale["state"], stale["available"] = "stale", false
	if !apply(stale, testTime) {
		t.Fatal("the stale report should keep values unavailable")
	}
	if apply(frame(testTime.Add(-time.Second), testTime, 2, 20), testTime) {
		t.Fatal("an equal stale timestamp bypassed the cross-generation watermark")
	}
	freshTime := testTime.Add(time.Second)
	if !apply(frame(freshTime, freshTime, 1, 21), freshTime) || !store.Snapshot(freshTime).Metrics["cpu_usage"].Available {
		t.Fatal("the restarted source did not resume with a newer UTC timestamp")
	}
}
