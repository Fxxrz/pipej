package tests

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"syscall"
	"testing"
	"time"

	"pipej/internal/telemetry"
)

const genericMapping = `{
  "time_basis":"source_timestamp","timestamp_path":"/when","stale_after_ms":3000,"mock_path":"/mock",
  "metrics":[{"id":"temperature","name":"Chamber air","path":"/air~1sensors/0/temp~0c","type":"number","unit":"°C"},
             {"id":"humidity","name":"Humidity","path":"/air~1sensors/0/rh","type":"number","unit":"%","available_path":"/air~1sensors/0/rh_ok"}]
}`

func (f brokerFixture) bridgeConfig(t *testing.T, id, source, address, ca, pass, prefix string) string {
	t.Helper()
	raw := map[string]any{
		"schema": 1, "profile": source, "mock": true, "device_id": id,
		"mqtt": map[string]string{"address": address, "ca_file": ca, "username_file": f.username, "password_file": pass},
	}
	if source == "generic" {
		raw["metric_allowlist"] = []string{"temperature", "humidity"}
		raw["generic"] = json.RawMessage(genericMapping)
	} else {
		raw["metric_allowlist"] = []string{"cpu_usage", "cpu_power"}
	}
	if prefix != "" {
		raw["home_assistant"] = map[string]string{"prefix": prefix, "device_name": "Generated chamber"}
	}
	data, err := json.Marshal(raw)
	if err != nil {
		t.Fatal(err)
	}
	return put(t, t.TempDir(), "bridge.json", data)
}

func (f brokerFixture) genericBridge(t *testing.T, prefix string) *child {
	t.Helper()
	return startChild(t, f.tools.bridge, "-config", f.bridgeConfig(t, genericID, "generic", f.address, f.ca, f.pass, prefix))
}

func genericLine(stamp time.Time, humidityOK bool) string {
	return fmt.Sprintf(`{"when":%q,"mock":true,"air/sensors":[{"temp~c":23.25,"rh":48.5,"rh_ok":%t}],"private":"FIXTURE_PRIVATE_DROP"}`+"\n",
		stamp.UTC().Format(time.RFC3339Nano), humidityOK)
}

func (c *child) write(t *testing.T, p string) {
	t.Helper()
	if _, err := c.input.Write([]byte(p)); err != nil {
		t.Fatalf("generated pipe write: %v", err)
	}
}

func waitSnapshot(t *testing.T, o *observer, id, description string, accepts func(telemetry.Snapshot) bool) telemetry.Snapshot {
	t.Helper()
	var got telemetry.Snapshot
	o.want(t, description, func(e event) bool {
		if e.topic != snapshotTopic(id) {
			return false
		}
		if e.retained || bytes.Contains(e.payload, []byte("FIXTURE_PRIVATE_DROP")) {
			t.Fatalf("retained or private state on %s", e.topic)
		}
		got = telemetry.Snapshot{}
		if err := json.Unmarshal(e.payload, &got); err != nil || got.Schema != 1 || !got.Mock {
			t.Fatalf("unexpected snapshot: %s (%v)", e.payload, err)
		}
		return accepts(got)
	})
	return got
}

func TestMQTTEndToEnd(t *testing.T) {
	f := fixture(t, testTools(t), false)
	broker := f.startBroker(t)
	topic, discovery := snapshotTopic(genericID), discoveryTopic(genericID)
	o := f.watch(t, topic, discovery)
	bridge := f.genericBridge(t, "ha_fixture")
	d := o.want(t, "device discovery", func(e event) bool { return e.topic == discovery })
	var metadata struct {
		Dev struct {
			Identifiers []string `json:"identifiers"`
		} `json:"dev"`
		Origin struct {
			Name string `json:"name"`
		} `json:"o"`
		Cmps map[string]struct {
			ID       string `json:"unique_id"`
			Topic    string `json:"state_topic"`
			Template string `json:"value_template"`
			Expires  int    `json:"expire_after"`
		} `json:"cmps"`
	}
	if err := json.Unmarshal(d.payload, &metadata); err != nil || len(metadata.Dev.Identifiers) != 1 ||
		metadata.Dev.Identifiers[0] != "pipej_mock_"+genericID || metadata.Origin.Name != "pipej" || len(metadata.Cmps) != 2 {
		t.Fatalf("invalid device discovery: %s", d.payload)
	}
	temp, humidity := metadata.Cmps["temperature"], metadata.Cmps["humidity"]
	if !strings.HasPrefix(temp.ID, "pipej_") || !strings.HasPrefix(humidity.ID, "pipej_") || temp.ID == humidity.ID || temp.Topic != topic || temp.Expires != 5 || !strings.Contains(temp.Template, "valid_until") {
		t.Fatalf("invalid HA metric setup: %s", d.payload)
	}
	fresh := func(s telemetry.Snapshot) bool {
		return s.State == telemetry.Fresh && s.Metrics["temperature"].Value == 23.25
	}
	bridge.write(t, genericLine(time.Now(), true))
	first := waitSnapshot(t, o, genericID, "fresh frame", func(s telemetry.Snapshot) bool {
		return fresh(s) && s.Metrics["humidity"].Value == 48.5
	})
	bridge.write(t, genericLine(time.Now(), true))
	second := waitSnapshot(t, o, genericID, "new unchanged observation", func(s telemetry.Snapshot) bool {
		return fresh(s) && s.ObservedAt.After(*first.ObservedAt) && s.Metrics["humidity"].Value == 48.5
	})
	if !second.ValidUntil.After(*first.ValidUntil) || second.TimeBasis != telemetry.SourceTime {
		t.Fatalf("new observation did not advance the appropriate lease: %#v", second)
	}
	latest := time.Now()
	bridge.write(t, genericLine(latest, false))
	waitSnapshot(t, o, genericID, "partial availability", func(s telemetry.Snapshot) bool {
		return fresh(s) && !s.Metrics["humidity"].Available && s.Metrics["humidity"].Value == nil &&
			s.Metrics["humidity"].Status == "source_unavailable"
	})

	o.close()
	o = f.watch(t, topic, discovery)
	o.want(t, "retained discovery after HA restart", func(e event) bool {
		if e.topic == topic && e.retained {
			t.Fatal("late consumer received retained measurements")
		}
		return e.topic == discovery && e.retained && bytes.Equal(e.payload, d.payload)
	})
	if _, err := o.send(haStatus, []byte("online"), true); err != nil {
		t.Fatal("test HA birth publish rejected")
	}
	o.want(t, "discovery after HA birth", func(e event) bool {
		return e.topic == discovery && !e.retained && bytes.Equal(e.payload, d.payload)
	})
	waitSnapshot(t, o, genericID, "age expiry while stdin and broker remain connected", func(s telemetry.Snapshot) bool {
		return s.State == telemetry.Stale && s.Metrics["temperature"].Value == nil
	})
	bridge.write(t, genericLine(latest, true))
	waitSnapshot(t, o, genericID, "duplicate did not revive state", func(s telemetry.Snapshot) bool {
		if s.State == telemetry.Fresh {
			t.Fatal("duplicate revived expired timestamp")
		}
		return s.State == telemetry.Stale
	})

	broker.stop(t, syscall.SIGTERM)
	if broker.err != nil {
		t.Fatal("isolated broker did not shut down cleanly")
	}
	if _, err := os.Stat(filepath.Join(f.root, "mosquitto.db")); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("disposable broker left a persistence database: %v", err)
	}
	f.startBroker(t)
	o = f.watch(t, topic, discovery)
	o.want(t, "discovery republished after a fresh broker start", func(e event) bool {
		if e.topic == topic && e.retained {
			t.Fatal("old state replayed after broker restart")
		}
		return e.topic == discovery && bytes.Equal(e.payload, d.payload)
	})
	waitSnapshot(t, o, genericID, "reconnect preserved expiry", func(s telemetry.Snapshot) bool {
		return s.State == telemetry.Stale && !s.Metrics["temperature"].Available
	})
	bridge.write(t, genericLine(time.Now(), true))
	waitSnapshot(t, o, genericID, "fresh data after reconnect", fresh)

	bridge.stop(t, syscall.SIGKILL)
	waitSnapshot(t, o, genericID, "non-retained offline Will", func(s telemetry.Snapshot) bool {
		return s.State == telemetry.Disconnected && !s.Metrics["temperature"].Available
	})
	bridge = f.genericBridge(t, "")
	bridge.write(t, genericLine(time.Now(), true))
	waitSnapshot(t, o, genericID, "generic MQTT without HA", fresh)
	bridge.input.Close()
	waitSnapshot(t, o, genericID, "unavailable on EOF", func(s telemetry.Snapshot) bool {
		return (s.State == telemetry.EOF || s.State == telemetry.Disconnected) && !s.Metrics["temperature"].Available
	})
	bridge.wait(t)
	if bridge.err != nil {
		t.Fatal("EOF shutdown failed")
	}
}

func TestTLSCredentialsACLAndLogs(t *testing.T) {
	f := fixture(t, testTools(t), false)
	f.startBroker(t)
	otherCA, _, _, _ := certs(t, t.TempDir(), false, false)
	wrongPass := put(t, t.TempDir(), "bad-password", []byte("FIXTURE_PRIVATE_DROP"))
	for _, test := range []struct {
		name, addr, root, pass, ha, diagnostic string
	}{
		{"untrusted CA", f.address, otherCA, f.pass, "", "TLS handshake or verification failed"},
		{"bad credentials", f.address, f.ca, wrongPass, "", "CONNECT rejected"},
		{"ungranted discovery", f.address, f.ca, f.pass, "foreign_fixture", "PUBLISH rejected"},
	} {
		t.Run(test.name, func(t *testing.T) {
			bridge := startChild(t, f.tools.bridge, "-config", f.bridgeConfig(t, genericID, "generic", test.addr, test.root, test.pass, test.ha))
			await(t, test.diagnostic, func() bool { return strings.Contains(bridge.log.String(), test.diagnostic) })
			bridge.stop(t, syscall.SIGTERM)
			if log := bridge.log.String(); strings.Contains(log, "FIXTURE_PRIVATE_DROP") ||
				strings.Contains(log, f.password) || strings.Contains(log, f.root) {
				t.Fatal("credential or path appeared in diagnostic")
			}
		})
	}
	for _, kind := range []string{"expired certificate", "wrong hostname"} {
		t.Run(kind, func(t *testing.T) {
			server := fixtureWithCertificate(t, f.tools, kind == "expired certificate", kind == "wrong hostname")
			server.startBroker(t)
			bridge := server.genericBridge(t, "")
			await(t, kind+" rejection", func() bool {
				return strings.Contains(bridge.log.String(), "TLS handshake or verification failed")
			})
			bridge.stop(t, syscall.SIGTERM)
		})
	}
	o := f.watch(t)
	for _, topic := range []string{"foreign_fixture/state", snapshotTopic(genericID)} {
		if ack, err := o.send(topic, []byte("generated"), false); err == nil || ack == nil || ack.ReasonCode != 0x87 {
			t.Fatal("fixture ACL did not reject observer writes to source topics")
		}
	}
}

func TestGuardedAsmondToMQTT(t *testing.T) {
	tools := testTools(t)
	asmond, python := os.Getenv("PIPEJ_TEST_ASMOND"), os.Getenv("PIPEJ_TEST_PYTHON")
	if !filepath.IsAbs(asmond) || !filepath.IsAbs(python) {
		t.Skip("set absolute paths to the Asmond development checkout and Python for source compatibility")
	}
	f := fixture(t, tools, false)
	f.startBroker(t)
	o := f.watch(t, snapshotTopic(asmondID))
	session := t.TempDir()
	stamp := time.Now().UTC().Truncate(time.Microsecond)
	row := func(p string) string { return fmt.Sprintf(p, stamp.Format("2006-01-02T15:04:05.000000Z")) + "\n" }
	generated := row(`{"schema":1,"type":"session_start","timestamp":%q,"monotonic_s":10,"version":"1.3.1-dev.2","groups":["cpu","power","processes"],"interval_s":1,"max_jsonl_bytes":1048576,"mock":true}`) +
		row(`{"schema":1,"type":"sample","timestamp":%q,"monotonic_s":11,"groups":{"cpu":{"host_usage_pct":0},"power":{"cpu_power_mw":1250},"processes":{"top_cpu":[{"pid":5,"name":"FIXTURE_PRIVATE_DROP"}]}},"sources":{"cpu":{"status":"ok"},"power":{"status":"ok"},"processes":{"status":"ok"}}}`)
	record := put(t, session, "records-"+stamp.Format("2006-01-02")+"-000001.jsonl", []byte(generated))
	cmd := exec.Command(python, "-B", "guarded_follow.py", asmond, session)
	cmd.Env = []string{"PATH=/usr/bin:/bin", "HOME=" + t.TempDir(), "TMPDIR=" + t.TempDir(), "PYTHONNOUSERSITE=1"}
	out, err := cmd.Output()
	if err != nil {
		if e, ok := err.(*exec.ExitError); ok {
			t.Fatalf("guarded development follow failed: %s", e.Stderr)
		}
		t.Fatal(err)
	}
	configPath := f.bridgeConfig(t, asmondID, "asmond", f.address, f.ca, f.pass, "")
	ctx, cancel := context.WithTimeout(context.Background(), 4*time.Second)
	defer cancel()
	sample := exec.CommandContext(ctx, tools.bridge, "sample", configPath)
	sample.Stdin = bytes.NewReader(out)
	report, err := sample.CombinedOutput()
	if err != nil || !bytes.Contains(report, []byte("cpu_usage\tnumber\tok\tavailable")) ||
		!bytes.Contains(report, []byte("cpu_power\tnumber\tok\tavailable")) || bytes.Contains(report, []byte("FIXTURE_PRIVATE_DROP")) {
		t.Fatalf("unexpected Asmond dry run: %s (%v)", report, err)
	}
	bridge := startChild(t, tools.bridge, "-config", configPath)
	bridge.write(t, string(out))
	waitSnapshot(t, o, asmondID, "generated Asmond output via the development CLI", func(s telemetry.Snapshot) bool {
		return s.State == telemetry.Fresh && s.TimeBasis == telemetry.SourceAge && s.Metrics["cpu_usage"].Value == 0.0 && s.Metrics["cpu_power"].Value == 1.25
	})
	bridge.stop(t, syscall.SIGTERM)
	waitSnapshot(t, o, asmondID, "signal while source pipe remains open", func(s telemetry.Snapshot) bool {
		return (s.State == telemetry.Stopped || s.State == telemetry.Disconnected) && !s.Metrics["cpu_power"].Available
	})
	after, err := os.ReadFile(record)
	if bridge.err != nil || err != nil || string(after) != generated {
		t.Fatal("bridge shutdown or byte-for-byte fixture check failed")
	}
}

func TestMaximumDiscoveryPacket(t *testing.T) {
	f := fixture(t, testTools(t), false)
	f.startBroker(t)
	topic := discoveryTopic(genericID)
	o := f.watch(t, topic)
	var ids []string
	var metrics []map[string]string
	for i := range telemetry.MaxMetrics {
		id := strings.Repeat("x", 38) + fmt.Sprintf("%02d", i)
		ids = append(ids, id)
		metrics = append(metrics, map[string]string{"id": id, "name": strings.Repeat("&", 80), "path": "/value", "type": "number", "unit": "°C"})
	}
	config := map[string]any{
		"schema": 1, "profile": "generic", "mock": true, "device_id": genericID, "metric_allowlist": ids,
		"home_assistant": map[string]string{"prefix": "ha_fixture", "device_name": strings.Repeat("&", 80)},
		"generic":        map[string]any{"time_basis": "receive_time", "stale_after_ms": 5000, "metrics": metrics},
		"mqtt":           map[string]string{"address": f.address, "ca_file": f.ca, "username_file": f.username, "password_file": f.pass},
	}
	raw, err := json.Marshal(config)
	if err != nil {
		t.Fatal(err)
	}
	bridge := startChild(t, f.tools.bridge, "-config", put(t, t.TempDir(), "bridge.json", raw))
	e := o.want(t, "maximum allowed discovery packet", func(e event) bool { return e.topic == topic })
	var d struct {
		Components map[string]any `json:"cmps"`
	}
	if len(e.payload) <= 16384 || len(e.payload) >= 65000 || json.Unmarshal(e.payload, &d) != nil || len(d.Components) != telemetry.MaxMetrics {
		t.Fatalf("unexpected maximum discovery: %d bytes for %d components", len(e.payload), len(d.Components))
	}
	t.Logf("%d-entity discovery payload: %d bytes", len(d.Components), len(e.payload))
	bridge.stop(t, syscall.SIGTERM)
}

func TestStalledBrokerTimesOut(t *testing.T) {
	f := fixture(t, testTools(t), false)
	broker := f.startBroker(t)
	observer := f.watch(t, snapshotTopic(genericID))
	bridge := f.genericBridge(t, "")
	bridge.write(t, genericLine(time.Now(), true))
	waitSnapshot(t, observer, genericID, "initial confirmed TLS session", func(s telemetry.Snapshot) bool {
		return s.State == telemetry.Fresh
	})
	if err := broker.cmd.Process.Signal(syscall.SIGSTOP); err != nil {
		t.Fatal(err)
	}
	await(t, "bounded PUBACK timeout during broker pause", func() bool {
		return strings.Contains(bridge.log.String(), "publish unacknowledged")
	})
	if err := broker.cmd.Process.Signal(syscall.SIGCONT); err != nil {
		t.Fatal(err)
	}
	// The paused process can deliver packets that were already in its socket
	// buffer. A new clean bridge session must advertise its current age.
	waitSnapshot(t, observer, genericID, "source timeout after broker resumes", func(s telemetry.Snapshot) bool {
		return s.State == telemetry.Stale && s.Metrics["temperature"].Value == nil
	})
	bridge.stop(t, syscall.SIGTERM)
}

func TestBrokerProbeTLSAndAuthentication(t *testing.T) {
	f := fixture(t, testTools(t), false)
	f.startBroker(t)
	wrongPass := put(t, t.TempDir(), "password", []byte("FIXTURE_PRIVATE_DROP\n"))
	otherCA, _, _, _ := certs(t, t.TempDir(), false, false)
	for _, tc := range []struct {
		name, ca, password, want string
		code                     int
	}{
		{"valid", f.ca, f.pass, "MQTT CONNECT accepted (TLS verified)", 0},
		{"wrong trust root", otherCA, f.pass, "TLS handshake or verification failed", 1},
		{"wrong password", f.ca, wrongPass, "MQTT CONNECT rejected", 1},
	} {
		t.Run(tc.name, func(t *testing.T) {
			path := f.bridgeConfig(t, genericID, "generic", f.address, tc.ca, tc.password, "ha_fixture")
			ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
			defer cancel()
			result, err := exec.CommandContext(ctx, f.tools.bridge, "probe", path).CombinedOutput()
			code := 0
			if e, ok := err.(*exec.ExitError); ok {
				code = e.ExitCode()
			} else if err != nil {
				t.Fatal(err)
			}
			if code != tc.code || !bytes.Contains(result, []byte(tc.want)) || bytes.Contains(result, []byte("FIXTURE_PRIVATE_DROP")) {
				t.Fatalf("unexpected probe: exit %d, output %s", code, result)
			}
		})
	}
}

func guardedAsmond(t *testing.T) (string, string) {
	t.Helper()
	asmond, python := os.Getenv("PIPEJ_TEST_ASMOND"), os.Getenv("PIPEJ_TEST_PYTHON")
	if !filepath.IsAbs(asmond) || !filepath.IsAbs(python) {
		t.Skip("set absolute paths to the Asmond development checkout and Python for source compatibility")
	}
	return asmond, python
}

func managedAsmondScript(t *testing.T, asmond, probeOverride string, forbidden ...string) string {
	t.Helper()
	root := t.TempDir()
	marker := filepath.Join(root, "network-attempt")
	t.Cleanup(func() {
		if _, err := os.Stat(marker); !errors.Is(err, os.ErrNotExist) {
			t.Errorf("managed Asmond fixture violated its network guard: %v", err)
		}
	})
	guard := fmt.Sprintf(`import pathlib, socket, sys
from unittest import mock
sys.path.insert(0, %q)
def deny(*args, **kwargs):
    pathlib.Path(%q).touch()
    raise AssertionError('managed fixture attempted network access')
socket.socket = deny
import test_asmond
with test_asmond.guard_test_boundaries():
    if sys.argv[1] in ('record', 'stream') and not any(arg in sys.argv for arg in ('--help', '--capabilities', '--mock')):
        raise SystemExit(2)
%s
    if sys.argv[1] in %q.split(','):
        raise AssertionError('unexpected Asmond transport')
    raise SystemExit(test_asmond.asmond.main(sys.argv[1:]))
`, asmond, marker, probeOverride, strings.Join(forbidden, ","))
	return put(t, root, "managed.py", []byte(guard))
}

func (f brokerFixture) managedAsmondConfig(t *testing.T, id, python, script, mode string, duration int) string {
	t.Helper()
	path := f.bridgeConfig(t, id, "asmond", f.address, f.ca, f.pass, "ha_fixture")
	raw, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	var cfg map[string]any
	if err := json.Unmarshal(raw, &cfg); err != nil {
		t.Fatal(err)
	}
	cfg["metric_allowlist"] = []string{"cpu_usage", "ram_used"}
	cfg["launch"] = map[string]any{"kind": "asmond", "executable": python, "script": script, "mode": mode,
		"duration_seconds": duration, "interval_seconds": 1}
	raw, err = json.Marshal(cfg)
	if err != nil {
		t.Fatal(err)
	}
	return put(t, t.TempDir(), "managed.json", raw)
}

func managedFresh(s telemetry.Snapshot) bool {
	return s.State == telemetry.Fresh && s.Metrics["cpu_usage"].Available && s.Metrics["ram_used"].Available
}

func TestManagedAsmondToMQTT(t *testing.T) {
	asmond, python := guardedAsmond(t)
	tools := testTools(t)
	var firstDiscovery json.RawMessage
	for _, test := range []struct {
		name, mode, override string
		forbidden            []string
		duration             int
	}{
		{name: "auto detects direct stream", forbidden: []string{"record", "follow"}, duration: 4},
		{name: "explicit continuous stream", mode: "direct", forbidden: []string{"record", "follow"}},
		{name: "auto detects legacy Asmond", forbidden: []string{"stream"}, duration: 4, override: `    if sys.argv[1:] == ['stream', '--capabilities']:
        raise SystemExit(2)
    if sys.argv[1:] == ['--help']:
        print('usage: asmond ...\n\npositional arguments:\n  {probe,doctor,report,record,follow}')
        raise SystemExit(0)`},
	} {
		t.Run(test.name, func(t *testing.T) {
			f := fixture(t, tools, false)
			broker := f.startBroker(t)
			o := f.watch(t, snapshotTopic(asmondID), discoveryTopic(asmondID))
			checkout := asmond
			if test.override != "" {
				if path := os.Getenv("PIPEJ_TEST_ASMOND_LEGACY"); filepath.IsAbs(path) {
					checkout, test.override, test.forbidden = path, "", nil
				}
			}
			script := managedAsmondScript(t, checkout, test.override, test.forbidden...)
			path := f.managedAsmondConfig(t, asmondID, python, script, test.mode, test.duration)
			home := t.TempDir()
			bridge := startChildWithHome(t, home, f.tools.bridge, "start", path)
			t.Cleanup(func() {
				if t.Failed() {
					t.Logf("managed bridge diagnostics: %s", bridge.log.String())
				}
			})
			discovery := o.want(t, "Asmond discovery", func(e event) bool { return e.topic == discoveryTopic(asmondID) })
			if firstDiscovery == nil {
				firstDiscovery = discovery.payload
			} else if !bytes.Equal(firstDiscovery, discovery.payload) {
				t.Fatal("launch transport changed Home Assistant discovery")
			}
			first := waitSnapshot(t, o, asmondID, "managed Asmond CPU and memory", managedFresh)
			if test.duration == 0 {
				broker.stop(t, syscall.SIGTERM)
				time.Sleep(3 * time.Second)
				f.startBroker(t)
				o = f.watch(t, snapshotTopic(asmondID))
				waitSnapshot(t, o, asmondID, "fresh direct observations after broker restart", func(s telemetry.Snapshot) bool {
					return managedFresh(s) && s.ObservedAt != nil && first.ObservedAt != nil &&
						s.ObservedAt.After(first.ObservedAt.Add(2*time.Second))
				})
				bridge.stop(t, syscall.SIGTERM)
			} else {
				waitSnapshot(t, o, asmondID, "managed Asmond terminal snapshot", func(s telemetry.Snapshot) bool {
					return s.State == telemetry.Ended && !s.Metrics["ram_used"].Available
				})
				bridge.wait(t)
			}
			if bridge.err != nil {
				t.Fatalf("managed Asmond run: %s (%v)", bridge.log.String(), bridge.err)
			}
			if err := filepath.WalkDir(home, func(path string, entry os.DirEntry, err error) error {
				if err != nil {
					return err
				}
				if strings.HasSuffix(path, ".jsonl") || strings.Contains(entry.Name(), "asmond-record") {
					t.Errorf("unexpected recording residue in private test home: %s", entry.Name())
				}
				return nil
			}); err != nil {
				t.Fatal(err)
			}
		})
	}
}

func TestManagedAsmondBrokenCapabilityDoesNotDowngrade(t *testing.T) {
	asmond, python := guardedAsmond(t)
	f := fixture(t, testTools(t), false)
	for _, probe := range []string{
		`print('{"schema":"1"}'); raise SystemExit(0)`,
		`print('X' * 17000); raise SystemExit(0)`,
		`raise SystemExit(2)`,
	} {
		script := managedAsmondScript(t, asmond, "    if sys.argv[1:] == ['stream', '--capabilities']:\n        "+probe, "record", "follow")
		path := f.managedAsmondConfig(t, asmondID, python, script, "auto", 4)
		bridge := startChild(t, f.tools.bridge, "start", path)
		bridge.wait(t)
		exit, ok := bridge.err.(*exec.ExitError)
		if !ok || exit.ExitCode() != 2 || !strings.Contains(bridge.log.String(), "Asmond stream capabilities") {
			t.Fatalf("malformed capabilities could trigger fallback: %v / %s", bridge.err, bridge.log.String())
		}
	}
}

func TestManagedAsmondFallbackIsolation(t *testing.T) {
	asmond, python := guardedAsmond(t)
	f := fixture(t, testTools(t), false)
	f.startBroker(t)
	script := managedAsmondScript(t, asmond, "", "stream")
	home := t.TempDir()
	runtimeDir := filepath.Join(home, "Library", "Caches", "pipej", "runtime")
	if runtime.GOOS != "darwin" {
		runtimeDir = filepath.Join(home, ".cache", "pipej", "runtime")
	}
	leftover := filepath.Join(runtimeDir, "mock_"+genericID+"-asmond-recording")
	if err := os.MkdirAll(leftover, 0700); err != nil {
		t.Fatal(err)
	}
	marker := put(t, leftover, "unknown", []byte("keep"))
	path1 := f.managedAsmondConfig(t, asmondID, python, script, "record_follow", 30)
	path2 := f.managedAsmondConfig(t, genericID, python, script, "record_follow", 30)
	o1 := f.watch(t, snapshotTopic(asmondID))
	o2 := f.watch(t, snapshotTopic(genericID))
	b1 := startChildWithHome(t, home, f.tools.bridge, "start", path1)
	waitSnapshot(t, o1, asmondID, "first recorder", managedFresh)
	duplicate := startChildWithHome(t, home, f.tools.bridge, "start", path1)
	duplicate.wait(t)
	if duplicate.err == nil || !strings.Contains(duplicate.log.String(), "lock unavailable") {
		t.Fatalf("duplicate identity accepted: %s", duplicate.log.String())
	}
	blocked := startChildWithHome(t, home, f.tools.bridge, "start", path2)
	blocked.wait(t)
	if blocked.err == nil || !strings.Contains(blocked.log.String(), "staging directory is occupied") {
		t.Fatalf("occupied workspace accepted: %s", blocked.log.String())
	}
	if raw, err := os.ReadFile(marker); err != nil || string(raw) != "keep" {
		t.Fatal("an existing recording workspace was modified")
	}
	if err := os.Remove(marker); err != nil {
		t.Fatal(err)
	}
	if err := os.Remove(leftover); err != nil {
		t.Fatal(err)
	}
	b2 := startChildWithHome(t, home, f.tools.bridge, "start", path2)
	waitSnapshot(t, o2, genericID, "second recorder with distinct identity", managedFresh)
	b2.stop(t, syscall.SIGTERM)
	if _, err := os.Stat(filepath.Join(runtimeDir, "mock_"+asmondID+"-asmond-recording")); err != nil {
		t.Fatalf("second recorder removed the first recorder workspace: %v", err)
	}
	stoppedAt := time.Now()
	waitSnapshot(t, o1, asmondID, "first recorder still publishing", func(s telemetry.Snapshot) bool {
		return managedFresh(s) && s.ReceivedAt != nil && s.ReceivedAt.After(stoppedAt)
	})
	b1.stop(t, syscall.SIGTERM)
	for _, id := range []string{asmondID, genericID} {
		if _, err := os.Stat(filepath.Join(runtimeDir, "mock_"+id+"-asmond-recording")); !os.IsNotExist(err) {
			t.Fatalf("workspace remains after shutdown: %v", err)
		}
	}
	if b1.err != nil || b2.err != nil {
		t.Fatalf("recorders did not terminate cleanly: %v, %v", b1.err, b2.err)
	}
}

func TestTerminalWithTLS(t *testing.T) {
	tools := testTools(t)
	python := os.Getenv("PIPEJ_TEST_PYTHON")
	if !filepath.IsAbs(python) {
		t.Skip("set an absolute Python path for the terminal test")
	}
	f := fixtureWithCertificate(t, tools, false, false, fmt.Sprintf("%024d", 1), fmt.Sprintf("%024d", 2))
	f.startBroker(t)
	mqtt, err := json.Marshal(map[string]string{
		"address": f.address, "ca_file": f.ca, "username_file": f.username, "password_file": f.pass,
	})
	if err != nil {
		t.Fatal(err)
	}
	path := put(t, f.root, "terminal-mqtt.json", mqtt)
	ctx, cancel := context.WithTimeout(t.Context(), 45*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, python, "-B", "tui_test.py", tools.bridge, "--tls-fixture", path)
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("TLS terminal test: %v\n%s", err, out)
	}
}

func TestCancelManagedCapabilityCheck(t *testing.T) {
	tools := testTools(t)
	python := os.Getenv("PIPEJ_TEST_PYTHON")
	if !filepath.IsAbs(python) {
		t.Skip("set an absolute Python path for the managed cancellation test")
	}
	f := fixture(t, tools, false)
	for _, sig := range []syscall.Signal{syscall.SIGTERM, syscall.SIGHUP} {
		t.Run(sig.String(), func(t *testing.T) {
			root := t.TempDir()
			pidFile := filepath.Join(root, "probe.pid")
			script := put(t, root, "probe.py", fmt.Appendf(nil, `import os, pathlib, sys, time
assert sys.argv[1:] == ['stream', '--capabilities']
pathlib.Path(%q).write_text(str(os.getpid()))
time.sleep(30)
`, pidFile))
			profile := f.managedAsmondConfig(t, asmondID, python, script, "direct", 0)
			bridge := startChild(t, tools.bridge, "start", profile)
			var pid int
			await(t, "synthetic compatibility check", func() bool {
				raw, err := os.ReadFile(pidFile)
				if err != nil {
					return false
				}
				_, err = fmt.Sscan(string(raw), &pid)
				return err == nil && pid > 1
			})
			bridge.stop(t, sig)
			if bridge.err != nil || syscall.Kill(pid, 0) != syscall.ESRCH {
				t.Fatalf("cancelled compatibility check: %v / %s", bridge.err, bridge.log.String())
			}
		})
	}
}
