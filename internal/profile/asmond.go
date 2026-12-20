package profile

import (
	"encoding/json"
	"errors"
	"slices"
	"strings"
	"time"

	"pipej/internal/telemetry"
)

type asmondMetric struct {
	telemetry.Definition
	group string
	field string
}

func asmondDef(id, name, unit, group, field string, kind telemetry.Kind) asmondMetric {
	return asmondMetric{telemetry.Definition{ID: id, Name: name, Kind: kind, Unit: unit}, group, field}
}

var asmondMetrics = []asmondMetric{
	asmondDef("cpu_usage", "Host CPU utilization", "%", "cpu", "host_usage_pct", telemetry.Number),
	asmondDef("cpu_power", "CPU power", "W", "power", "cpu_power_mw", telemetry.Number),
	asmondDef("gpu_power", "GPU power", "W", "power", "gpu_power_mw", telemetry.Number),
	asmondDef("soc_power", "SoC power", "W", "power", "soc_power_mw", telemetry.Number),
	asmondDef("package_power", "Package power", "W", "power", "soc_power_mw", telemetry.Number),
	asmondDef("ram_used", "Used RAM", "B", "memory", "used_bytes", telemetry.Integer),
	asmondDef("ram_used_pct", "Used RAM percent", "%", "memory", "used_pct", telemetry.Number),
	asmondDef("ram_pressure", "Memory pressure estimate", "%", "memory", "pressure_pct", telemetry.Number),
	asmondDef("cpu_temp", "Mean CPU temperature", "°C", "temperatures", "cpu_temp_avg_c", telemetry.Number),
	asmondDef("gpu_temp", "Mean GPU temperature", "°C", "temperatures", "gpu_temp_avg_c", telemetry.Number),
	asmondDef("max_temp", "Highest recorded temperature", "°C", "temperatures", "temp_max_c", telemetry.Number),
	asmondDef("battery_charge", "Battery charge", "%", "battery", "charge_pct", telemetry.Number),
	asmondDef("battery_charging", "Battery charging", "", "battery", "charging", telemetry.Boolean),
	asmondDef("battery_power", "Battery power", "W", "battery", "power_mw", telemetry.Number),
	asmondDef("battery_temp", "Battery temperature", "°C", "battery", "temperature_c", telemetry.Number),
}

func AsmondMetricIDs(groups ...string) []string {
	ids := make([]string, 0, len(asmondMetrics))
	for _, metric := range asmondMetrics {
		if len(groups) == 0 || slices.Contains(groups, metric.group) {
			ids = append(ids, metric.ID)
		}
	}
	return ids
}

type Asmond struct {
	mock    bool
	defs    []telemetry.Definition
	metrics []asmondMetric
}

func NewAsmond(allow []string, mock bool) (*Asmond, error) {
	defs := make([]telemetry.Definition, 0, len(asmondMetrics))
	for _, metric := range asmondMetrics {
		defs = append(defs, metric.Definition)
	}
	chosen, err := Select(defs, allow)
	if err != nil {
		return nil, err
	}
	profile := &Asmond{mock: mock, defs: chosen}
	for _, m := range asmondMetrics {
		for _, d := range chosen {
			if m.ID == d.ID {
				profile.metrics = append(profile.metrics, m)
			}
		}
	}
	return profile, nil
}

func (a *Asmond) Definitions() []telemetry.Definition { return a.defs }
func (*Asmond) Basis() telemetry.Basis                { return telemetry.SourceAge }

func asmondStamp(value any) (time.Time, bool) {
	text, isText := value.(string)
	if !isText || len(text) > 27 || !strings.HasSuffix(text, "Z") {
		return time.Time{}, false
	}
	return timestamp(value)
}

func (a *Asmond) Read(root map[string]any, received time.Time) (telemetry.Observation, error) {
	o := telemetry.Observation{Basis: a.Basis(), ReceivedAt: received}
	if root["schema"] != json.Number("1") || root["recording_schema"] != json.Number("1") || root["type"] != "recording_snapshot" {
		return o, errors.New("unsupported Asmond follow schema")
	}
	emitted, validStamp := asmondStamp(root["timestamp"])
	available, validAvailability := root["available"].(bool)
	limit, validLimit := number(root["stale_after_s"])
	state, validState := asmondState(root["state"])
	if !validStamp || !validState || !validAvailability || available != (state == telemetry.Fresh) ||
		!validLimit || limit <= 0 || limit > 7*24*3600 {
		return o, errField
	}
	o.State = state
	for _, key := range []string{"mock", "reason", "interval_s", "sample_age_s", "sample"} {
		if _, present := root[key]; !present {
			return o, errField
		}
	}
	if root["reason"] != nil {
		if _, ok := root["reason"].(string); !ok {
			return o, errField
		}
	}
	if actual, ok := root["mock"].(bool); (!ok && (root["mock"] != nil || available)) || (ok && actual != a.mock) {
		return o, errMock
	}
	interval, ok := number(root["interval_s"])
	if root["interval_s"] != nil && (!ok || interval < 1 || interval > 3600) {
		return o, errField
	}
	age, ok := number(root["sample_age_s"])
	if (root["sample_age_s"] != nil || available) && (!ok || age < 0) {
		return o, errField
	}
	if root["sample"] == nil {
		if available || state == telemetry.Stale || root["sample_age_s"] != nil {
			return o, errField
		}
		return o, nil
	}
	sample, ok := root["sample"].(map[string]any)
	if !ok || state == telemetry.Waiting || state == telemetry.Failed || sample["schema"] != json.Number("1") || sample["type"] != "sample" {
		return o, errField
	}
	stamp, validTime := asmondStamp(sample["timestamp"])
	sequence, validSequence := number(sample["monotonic_s"])
	groups, validGroups := sample["groups"].(map[string]any)
	sources, validSources := sample["sources"].(map[string]any)
	if !validTime || !validSequence || sequence < 0 || !validGroups || !validSources {
		return o, errField
	}
	if emitted.After(received) || stamp.After(received) {
		if state == telemetry.Fresh || state == telemetry.Stale {
			o.State, o.Status = telemetry.Stale, "source_clock_ahead"
		}
		return o, nil
	}
	o.ObservedAt, o.Sequence = stamp, &sequence
	if !available {
		if root["sample_age_s"] != nil {
			o.Deadline = received
		}
		return o, nil
	}
	// Account for transit and the follower's millisecond rounding. UTC age
	// can only shorten this budget, including when a saved envelope is replayed.
	recordAge := max(age+received.Sub(emitted).Seconds()+0.0005, received.Sub(stamp).Seconds())
	remaining := max(0, limit-recordAge)
	o.Deadline = received.Add(time.Duration(remaining * float64(time.Second)))
	o.Readings = make(map[string]telemetry.Reading, len(a.metrics))
	for _, spec := range a.metrics {
		o.Readings[spec.ID] = spec.read(groups, sources, interval, recordAge, received)
	}
	return o, nil
}

func asmondState(value any) (telemetry.State, bool) {
	text, ok := value.(string)
	state := telemetry.State(text)
	switch state {
	case telemetry.Waiting, telemetry.Fresh, telemetry.Stale, telemetry.Ended, telemetry.Stopped, telemetry.Failed:
		return state, ok
	}
	return "", false
}

func sourceStatus(source any) (map[string]any, bool) {
	obj, _ := source.(map[string]any)
	status, _ := obj["status"].(string)
	return obj, status == "ok" || status == "partial"
}

func (m asmondMetric) read(groups, sources map[string]any, interval, recordAge float64, received time.Time) telemetry.Reading {
	source, usable := sourceStatus(sources[m.group])
	group, ok := groups[m.group].(map[string]any)
	if !usable || !ok {
		return telemetry.Reading{Status: "source_unavailable"}
	}
	provenance := m.provenance(group)
	if provenance == "" {
		return telemetry.Reading{Status: "unsupported_provenance"}
	}
	if m.group == "memory" {
		if !memoryAvailable(m.field, sources, group) {
			return telemetry.Reading{Status: "source_unavailable"}
		}
	}
	raw := group[m.field]
	if raw == nil {
		return telemetry.Reading{Status: "null"}
	}
	value, ok := checkedValue(raw, m.Kind)
	if !ok {
		return telemetry.Reading{Status: "invalid_type_or_range"}
	}
	if strings.HasSuffix(m.field, "_mw") {
		mw := value.(float64)
		value = mw / 1000
		if mw != 0 && value == 0.0 {
			return telemetry.Reading{Status: "invalid_type_or_range"}
		}
	}
	r := telemetry.Reading{Value: value, Status: source["status"].(string), Provenance: provenance}
	var stream map[string]any
	switch m.group {
	case "power":
		stream = source
	case "temperatures":
		// When the recorder has a stream sample it takes temperatures from
		// that snapshot, including temperatures read by its SMC/HID workers.
		// Without a usable stream it may instead take supplementary readings.
		if nested, usable := sourceStatus(source["powermetrics"]); usable {
			stream = nested
		} else if strings.Contains(provenance, "powermetrics") {
			return telemetry.Reading{Status: "source_unavailable"}
		}
	}
	if rawAge := stream["received_age_s"]; rawAge != nil {
		age, valid := number(rawAge)
		if !valid || age < 0 || interval == 0 {
			return telemetry.Reading{Status: "invalid_source_age"}
		}
		r.Deadline = received.Add(time.Duration(max(0, max(5, 3*interval)-age-recordAge) * float64(time.Second)))
	}
	return r
}

func memoryAvailable(field string, sources, group map[string]any) bool {
	statuses, _ := group["read_status"].(map[string]any)
	check := func(id string) bool {
		obj, exists := sources["memory."+id]
		if !exists {
			return statuses[id] == "ok"
		}
		_, usable := sourceStatus(obj)
		return usable && (statuses == nil || statuses[id] == "ok")
	}
	if field == "pressure_pct" {
		return check("pressure")
	}
	return check("total") && check("vm_stat")
}

func (m asmondMetric) provenance(group map[string]any) string {
	switch m.group {
	case "cpu":
		return "host_cpu_time_deltas"
	case "power":
		label, _ := group["total_label"].(string)
		switch m.ID {
		case "package_power":
			if label != "Package" {
				return ""
			}
		case "soc_power":
			if label != "SoC" {
				return ""
			}
		}
		return "powermetrics_stream"
	case "memory":
		if m.field == "pressure_pct" {
			return "memory_pressure_system_free_inverse"
		}
		if group["used_source"] == "sysctl hw.memsize - vm_stat free - file-backed pages" {
			return "installed_minus_free_and_file_backed"
		}
		return "recorded_used_memory_definition"
	case "temperatures":
		for _, known := range []string{"AppleSMC", "IOHID", "powermetrics", "AppleSMC + IOHID", "AppleSMC + powermetrics"} {
			if group["source"] == known {
				return known
			}
		}
		return "recorded_temperature_group"
	default:
		return "recorded_battery"
	}
}
