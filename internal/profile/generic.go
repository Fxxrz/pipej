package profile

import (
	"errors"
	"fmt"
	"strconv"
	"strings"
	"time"

	"pipej/internal/telemetry"
)

type pointer []string

func parsePointer(raw string) (pointer, error) {
	if len(raw) > 1024 || !strings.HasPrefix(raw, "/") {
		return nil, errors.New("path must be a non-root JSON Pointer")
	}
	parts := strings.Split(raw[1:], "/")
	if len(parts) > 24 {
		return nil, errors.New("JSON Pointer exceeds depth limit")
	}
	for i, part := range parts {
		for j := 0; j < len(part); j++ {
			if part[j] != '~' {
				continue
			}
			j++
			if j == len(part) || (part[j] != '0' && part[j] != '1') {
				return nil, errors.New("invalid JSON Pointer escape")
			}
		}
		parts[i] = strings.ReplaceAll(strings.ReplaceAll(part, "~1", "/"), "~0", "~")
	}
	return pointer(parts), nil
}

func (p pointer) get(root any) (any, string) {
	for _, token := range p {
		switch v := root.(type) {
		case map[string]any:
			var ok bool
			root, ok = v[token]
			if !ok {
				return nil, "missing_path"
			}
		case []any:
			if token == "" || (len(token) > 1 && token[0] == '0') ||
				strings.ContainsFunc(token, func(r rune) bool { return r < '0' || r > '9' }) {
				return nil, "invalid_index"
			}
			i, err := strconv.ParseUint(token, 10, 31)
			if err != nil || i >= uint64(len(v)) {
				return nil, "invalid_index"
			}
			root = v[i]
		case nil:
			return nil, "null"
		default:
			return nil, "invalid_path_type"
		}
	}
	if root == nil {
		return nil, "null"
	}
	return root, ""
}

type Mapping struct {
	ID            string         `json:"id"`
	Name          string         `json:"name"`
	Path          string         `json:"path"`
	Type          telemetry.Kind `json:"type"`
	Unit          string         `json:"unit"`
	AvailablePath *string        `json:"available_path"`
}

type GenericConfig struct {
	TimeBasis     telemetry.Basis `json:"time_basis"`
	TimestampPath *string         `json:"timestamp_path"`
	StaleAfterMS  int             `json:"stale_after_ms"`
	AvailablePath *string         `json:"available_path"`
	MockPath      *string         `json:"mock_path"`
	Metrics       []Mapping       `json:"metrics"`
}

type mapping struct {
	def       telemetry.Definition
	path      pointer
	available pointer
}

type Generic struct {
	basis      telemetry.Basis
	maxAge     time.Duration
	timestamp  pointer
	available  pointer
	mock       pointer
	expectMock bool
	metrics    []mapping
	defs       []telemetry.Definition
}

func optionalPointer(raw *string) (pointer, error) {
	if raw == nil {
		return nil, nil
	}
	return parsePointer(*raw)
}

func NewGeneric(config GenericConfig, allow []string, expectMock bool) (*Generic, error) {
	if config.TimeBasis != telemetry.SourceTime && config.TimeBasis != telemetry.Receive {
		return nil, errors.New("generic.time_basis: expected source_timestamp or receive_time")
	}
	if (config.TimeBasis == telemetry.SourceTime) != (config.TimestampPath != nil) {
		return nil, errors.New("generic.timestamp_path: required with source_timestamp and omitted with receive_time")
	}
	if config.StaleAfterMS < 1 || config.StaleAfterMS > 7*24*60*60*1000 {
		return nil, errors.New("generic.stale_after_ms: expected 1–604800000 milliseconds")
	}
	if len(config.Metrics) == 0 || len(config.Metrics) > telemetry.MaxMetrics {
		return nil, errors.New("generic.metrics must contain 1–32 mappings")
	}
	stamp, err := optionalPointer(config.TimestampPath)
	if err != nil {
		return nil, fmt.Errorf("generic.timestamp_path: %w", err)
	}
	g := &Generic{basis: config.TimeBasis, maxAge: time.Duration(config.StaleAfterMS) * time.Millisecond, timestamp: stamp, expectMock: expectMock}
	g.available, err = optionalPointer(config.AvailablePath)
	if err != nil {
		return nil, fmt.Errorf("generic.available_path: %w", err)
	}
	g.mock, err = optionalPointer(config.MockPath)
	if err != nil {
		return nil, fmt.Errorf("generic.mock_path: %w", err)
	}
	byID := make(map[string]mapping)
	var defs []telemetry.Definition
	for i, spec := range config.Metrics {
		switch {
		case !telemetry.ValidID(spec.ID):
			return nil, fmt.Errorf("generic.metrics[%d].id: invalid metric ID", i)
		case !telemetry.ValidName(spec.Name):
			return nil, fmt.Errorf("generic.metrics[%d].name: invalid or missing name", i)
		case !telemetry.ValidUnit(spec.Type, spec.Unit):
			return nil, fmt.Errorf("generic.metrics[%d]: invalid type or unit for the selected type", i)
		}
		if _, exists := byID[spec.ID]; exists {
			return nil, fmt.Errorf("generic.metrics[%d].id: duplicate metric ID", i)
		}
		path, err := parsePointer(spec.Path)
		if err != nil {
			return nil, fmt.Errorf("generic.metrics[%d].path: %w", i, err)
		}
		available, err := optionalPointer(spec.AvailablePath)
		if err != nil {
			return nil, fmt.Errorf("generic.metrics[%d].available_path: %w", i, err)
		}
		def := telemetry.Definition{ID: spec.ID, Name: spec.Name, Kind: spec.Type, Unit: spec.Unit}
		defs = append(defs, def)
		byID[spec.ID] = mapping{def, path, available}
	}
	g.defs, err = Select(defs, allow)
	if err != nil {
		return nil, err
	}
	for _, def := range g.defs {
		g.metrics = append(g.metrics, byID[def.ID])
	}
	return g, nil
}

func (g *Generic) Definitions() []telemetry.Definition { return g.defs }
func (g *Generic) Basis() telemetry.Basis              { return g.basis }

func (g *Generic) Read(root map[string]any, received time.Time) (telemetry.Observation, error) {
	o := telemetry.Observation{State: telemetry.Fresh, Basis: g.basis, ReceivedAt: received, Deadline: received.Add(g.maxAge)}
	if g.mock != nil {
		v, _ := g.mock.get(root)
		if actual, ok := v.(bool); !ok || actual != g.expectMock {
			return o, errMock
		}
	}
	if g.timestamp != nil {
		value, _ := g.timestamp.get(root)
		t, ok := timestamp(value)
		if !ok {
			return o, errors.New("generic timestamp_path requires an RFC3339 timestamp")
		}
		o.ObservedAt = t
		age := received.Sub(t)
		if age < 0 {
			return o, errors.New("generic source timestamp is in the future")
		}
		o.Deadline = received.Add(g.maxAge - min(age, g.maxAge))
	}
	if status := availability(g.available, root); status != "" {
		o.State, o.Status = telemetry.Stale, status
		o.Deadline = received
	}
	o.Readings = make(map[string]telemetry.Reading, len(g.metrics))
	for _, m := range g.metrics {
		o.Readings[m.def.ID] = m.read(root)
	}
	return o, nil
}

func availability(p pointer, root map[string]any) string {
	if p == nil {
		return ""
	}
	value, status := p.get(root)
	if status != "" {
		return status
	}
	flag, ok := value.(bool)
	if !ok {
		return "invalid_availability_type"
	}
	if !flag {
		return "source_unavailable"
	}
	return ""
}

func (m mapping) read(root map[string]any) telemetry.Reading {
	if status := availability(m.available, root); status != "" {
		return telemetry.Reading{Status: status}
	}
	raw, status := m.path.get(root)
	if status != "" {
		return telemetry.Reading{Status: status}
	}
	value, ok := checkedValue(raw, m.def.Kind)
	if !ok {
		return telemetry.Reading{Status: "invalid_type_or_range"}
	}
	return telemetry.Reading{Value: value, Status: "ok", Provenance: "configured_path"}
}
