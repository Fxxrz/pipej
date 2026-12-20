// Package profile converts explicitly selected JSON source contracts.
package profile

import (
	"encoding/json"
	"errors"
	"fmt"
	"regexp"
	"slices"
	"time"

	"pipej/internal/jsonl"
	"pipej/internal/telemetry"
)

type Source interface {
	Basis() telemetry.Basis
	Definitions() []telemetry.Definition
	Read(map[string]any, time.Time) (telemetry.Observation, error)
}

var (
	errField = errors.New("invalid or missing source field")
	errMock  = errors.New("source mock flag conflicts with configured identity or is unknown")
	stamp    = regexp.MustCompile(`^[0-9]{4}-[0-9]{2}-[0-9]{2}T[0-9]{2}:[0-9]{2}:[0-9]{2}(\.[0-9]{1,9})?(Z|[+-](0[0-9]|1[0-9]|2[0-3]):[0-5][0-9])$`)
)

func timestamp(value any) (time.Time, bool) {
	text, ok := value.(string)
	if !ok || !stamp.MatchString(text) {
		return time.Time{}, false
	}
	t, err := time.Parse(time.RFC3339Nano, text)
	return t, err == nil && t.UTC().Year() >= 1 && t.UTC().Year() <= 9999
}

func number(value any) (float64, bool) {
	n, ok := value.(json.Number)
	if !ok {
		return 0, false
	}
	return jsonl.Float(n)
}

func checkedValue(value any, kind telemetry.Kind) (any, bool) {
	switch kind {
	case telemetry.Number:
		return number(value)
	case telemetry.Integer:
		n, ok := value.(json.Number)
		if !ok {
			return nil, false
		}
		i, err := n.Int64()
		const safe = 1<<53 - 1
		return i, err == nil && i >= -safe && i <= safe
	case telemetry.Boolean:
		b, ok := value.(bool)
		return b, ok
	}
	return nil, false
}

func Select(defs []telemetry.Definition, allow []string) ([]telemetry.Definition, error) {
	if len(allow) == 0 || len(allow) > telemetry.MaxMetrics {
		return nil, errors.New("metric_allowlist must contain 1–32 IDs")
	}
	chosen := make([]telemetry.Definition, 0, len(allow))
	for i, id := range allow {
		index := slices.IndexFunc(defs, func(def telemetry.Definition) bool { return def.ID == id })
		if index < 0 {
			return nil, fmt.Errorf("metric_allowlist[%d]: unknown metric for the selected profile", i)
		}
		if slices.ContainsFunc(chosen, func(def telemetry.Definition) bool { return def.ID == id }) {
			return nil, fmt.Errorf("metric_allowlist[%d]: duplicate metric", i)
		}
		chosen = append(chosen, defs[index])
	}
	return chosen, nil
}
