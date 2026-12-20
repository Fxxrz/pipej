package mqtt

import (
	"encoding/json"
	"strings"
	"testing"

	"pipej/internal/telemetry"
)

func TestAsmondHomeAssistantUnits(t *testing.T) {
	defs := []telemetry.Definition{
		{ID: "cpu_usage", Kind: telemetry.Number, Unit: "%"},
		{ID: "ram_used", Kind: telemetry.Integer, Unit: "B"},
		{ID: "ram_used_pct", Kind: telemetry.Number, Unit: "%"},
		{ID: "ram_pressure", Kind: telemetry.Number, Unit: "%"},
		{ID: "package_power", Kind: telemetry.Number, Unit: "W"},
	}
	for _, source := range []string{"asmond", "generic"} {
		t.Run(source, func(t *testing.T) {
			var payload struct {
				Components map[string]struct {
					ID           string `json:"unique_id"`
					Unit         string `json:"unit_of_measurement"`
					StateClass   string `json:"state_class"`
					DeviceClass  string `json:"device_class"`
					Precision    *int   `json:"suggested_display_precision"`
					Template     string `json:"value_template"`
					Availability []struct {
						Template string `json:"value_template"`
					} `json:"availability"`
				} `json:"cmps"`
			}
			if err := json.Unmarshal(discovery("test/snapshot", "test-device", "Fixture", "test", source, defs), &payload); err != nil {
				t.Fatal(err)
			}
			for _, def := range defs {
				m := payload.Components[def.ID]
				if m.ID != entityID("test-device", def.ID) {
					t.Errorf("unexpected identity for %s: %s", def.ID, m.ID)
				}
				if source == "generic" {
					if m.Unit != def.Unit || m.Precision != nil || m.StateClass != "" || strings.Contains(m.Template, "1073741824") {
						t.Errorf("changed generic sensor %s: %+v", def.ID, m)
					}
					continue
				}
				if m.Precision == nil || *m.Precision != 1 || m.StateClass != "measurement" || len(m.Availability) != 1 ||
					!strings.Contains(m.Availability[0].Template, "is number and metric.get('value') is not boolean") {
					t.Errorf("invalid display metadata or availability for %s: %+v", def.ID, m)
				}
				if def.ID == "ram_used" {
					if m.Unit != "GiB" || m.DeviceClass != "data_size" || !strings.Contains(m.Template, "metric.get('value') / 1073741824") {
						t.Errorf("missing GiB conversion: %+v", m)
					}
				} else if m.Unit != def.Unit || strings.Contains(m.Template, "1073741824") {
					t.Errorf("unexpected unit conversion for %s: %+v", def.ID, m)
				}
			}
		})
	}
}
