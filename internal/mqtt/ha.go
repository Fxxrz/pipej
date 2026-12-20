package mqtt

import "pipej/internal/telemetry"

const haExpireSeconds = 5

func discovery(topic, device, name, version, profile string, defs []telemetry.Definition) []byte {
	components := make(map[string]any, len(defs))
	for _, def := range defs {
		prefix := "{% set entries = value_json.get('metrics') if value_json is mapping else none %}" +
			"{% set metric = entries.get('" + def.ID + "') if entries is mapping else none %}"
		valid := "metric is mapping and metric.get('available') is sameas true and metric.get('value') is not none and " +
			"metric.get('valid_until') is string and as_timestamp(metric.get('valid_until'), 0) > as_timestamp(now())"
		value := "metric.get('value')"
		unit := def.Unit
		asmondRAM := profile == "asmond" && def.ID == "ram_used" && unit == "B"
		asmondPercent := profile == "asmond" && unit == "%" &&
			(def.ID == "cpu_usage" || def.ID == "ram_used_pct" || def.ID == "ram_pressure")
		asmondPower := profile == "asmond" && unit == "W" &&
			(def.ID == "cpu_power" || def.ID == "gpu_power" || def.ID == "package_power")
		if asmondRAM || asmondPercent || asmondPower {
			valid += " and metric.get('value') is number and metric.get('value') is not boolean"
		}
		if asmondRAM {
			// 1 GiB is 2^30 bytes. Leave the MQTT snapshot in bytes.
			value = "(" + value + " / 1073741824)"
			unit = "GiB"
		}
		if def.Kind == telemetry.Boolean {
			value = "('true' if " + value + " else 'false')"
		}
		c := map[string]any{
			"p": "sensor", "name": def.Name, "unique_id": entityID(device, def.ID),
			"state_topic": topic, "expire_after": haExpireSeconds,
			"value_template": prefix + "{{ " + value + " if " + valid + " else none }}",
			"availability": []map[string]string{{
				"topic": topic, "value_template": prefix + "{{ 'online' if " + valid + " else 'offline' }}",
			}},
		}
		if unit != "" {
			c["unit_of_measurement"] = unit
		}
		if asmondRAM || asmondPercent || asmondPower {
			c["state_class"] = "measurement"
			c["suggested_display_precision"] = 1
		}
		switch unit {
		case "GiB":
			c["device_class"] = "data_size"
		case "°C":
			c["device_class"] = "temperature"
		case "W", "mW":
			c["device_class"] = "power"
		}
		components[def.ID] = c
	}
	return encode(map[string]any{
		"dev":  map[string]any{"identifiers": []string{device}, "name": name},
		"o":    map[string]string{"name": "pipej", "sw_version": version},
		"cmps": components,
	})
}
