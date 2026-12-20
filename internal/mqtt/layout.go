package mqtt

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"time"

	"pipej/internal/config"
	"pipej/internal/telemetry"
)

type Layout struct {
	ClientID       string
	SnapshotTopic  string
	DiscoveryTopic string
	StatusTopic    string
	discovery      []byte
	will           []byte
}

func NewLayout(c config.Config, version string) Layout {
	mode, name := "live", ""
	if c.Mock {
		mode = "mock"
		name = " [mock]"
	}
	device := "pipej_" + mode + "_" + c.Device
	store := telemetry.NewStore(c.Source.Definitions(), c.Source.Basis(), c.Mock)
	store.End(telemetry.Disconnected)
	layout := Layout{
		ClientID: device, SnapshotTopic: config.SnapshotTopicRoot + "/v1/" + mode + "/" + c.Device + "/snapshot",
		will: encode(store.Snapshot(time.Time{})),
	}
	if c.HA != nil {
		layout.DiscoveryTopic = c.HA.Prefix + "/device/" + device + "/config"
		layout.StatusTopic = c.HA.Prefix + "/status"
		layout.discovery = discovery(layout.SnapshotTopic, device, c.HA.Name+name, version, c.Profile, c.Source.Definitions())
	}
	return layout
}

func encode(value any) []byte {
	payload, err := json.Marshal(value)
	if err != nil {
		// All wire values come from bounded, typed profiles or validated config.
		panic("internal MQTT payload is not JSON encodable")
	}
	return payload
}

func entityID(device, metric string) string {
	sum := sha256.Sum256([]byte(device + "/" + metric))
	return "pipej_" + hex.EncodeToString(sum[:16])
}
