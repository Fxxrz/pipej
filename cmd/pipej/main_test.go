package main

import (
	"bytes"
	"context"
	"os"
	"path/filepath"
	"pipej/internal/config"
	"pipej/internal/localstate"
	"strings"
	"testing"
	"time"

	"pipej/internal/profile"
	"pipej/internal/telemetry"
)

func TestTerminalStdin(t *testing.T) {
	p, err := profile.NewGeneric(profile.GenericConfig{TimeBasis: telemetry.Receive, StaleAfterMS: 2000,
		Metrics: []profile.Mapping{{ID: "x", Name: "Value", Path: "/x", Type: telemetry.Number}}}, []string{"x"}, true)
	if err != nil {
		t.Fatal(err)
	}
	for _, test := range []struct {
		input string
		state telemetry.State
	}{
		{"{\"x\":7}\n", telemetry.EOF},
		{"{\"x\":7}\n{\"private\":\"PRIVATE_FIXTURE_ONLY\"", telemetry.Failed},
		{"{\"private\":\"PRIVATE_FIXTURE_ONLY\",x}\n", telemetry.Failed},
	} {
		store := telemetry.NewStore(p.Definitions(), p.Basis(), true)
		err := readSource(context.Background(), strings.NewReader(test.input), p, store, nil)
		if (err != nil) != (test.state == telemetry.Failed) || err != nil && strings.Contains(err.Error(), "PRIVATE_FIXTURE_ONLY") {
			t.Fatalf("read returned %v", err)
		}
		if got := store.Snapshot(time.Now()); got.State != test.state || got.Metrics["x"].Available {
			t.Fatalf("terminal snapshot %v", got)
		}
	}
}

func TestCLIArgumentRedaction(t *testing.T) {
	var out, diagnostics bytes.Buffer
	if code := run([]string{"--PRIVATE_FIXTURE_ONLY"}, nil, &out, &diagnostics); code != 2 || strings.Contains(diagnostics.String(), "PRIVATE_FIXTURE_ONLY") {
		t.Fatalf("redaction failed: exit %d %q", code, diagnostics.String())
	}
}

func TestCLIHelp(t *testing.T) {
	var out, diagnostics bytes.Buffer
	code := run([]string{"--help"}, nil, &out, &diagnostics)
	help := diagnostics.String()
	if code != 0 || out.Len() != 0 || strings.Contains(help, "\x1b") ||
		!strings.Contains(help, `|__/          |__/           \______/`) ||
		!strings.Contains(help, "Usage: pipej -config FILE") {
		t.Fatalf("unexpected plain help: exit %d, stdout %q, stderr %q", code, out.String(), help)
	}
}

func TestCheckConfigCLI(t *testing.T) {
	const path = "../../examples/asmond.mock.json"
	const topics = "publish pipej/v1/mock/07ca2b00517f4ea779533e27/snapshot\n" +
		"publish homeassistant/device/pipej_mock_07ca2b00517f4ea779533e27/config\nsubscribe homeassistant/status\n"
	for _, tc := range []struct {
		args []string
		want string
	}{
		{[]string{"check", path}, "Configuration OK (offline)\nProfile: asmond (mock)\nMetrics: 15\nMQTT: local plaintext\n" + topics},
		{[]string{"-config", path, "-check-config"}, topics},
	} {
		var out, diagnostics bytes.Buffer
		if code := run(tc.args, nil, &out, &diagnostics); code != 0 || diagnostics.Len() != 0 || out.String() != tc.want {
			t.Errorf("unexpected config check: exit %d, stdout %q, stderr %q", code, out.String(), diagnostics.String())
		}
	}

	var out, diagnostics bytes.Buffer
	if code := run([]string{"check", "--PRIVATE_FIXTURE_ONLY"}, nil, &out, &diagnostics); code != 2 || out.Len() != 0 ||
		strings.Contains(diagnostics.String(), "PRIVATE_FIXTURE_ONLY") {
		t.Fatalf("unexpected check error: exit %d, stdout %q, stderr %q", code, out.String(), diagnostics.String())
	}
}

func TestNamedProfileAndExplicitFileResolveIndependently(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("XDG_CONFIG_HOME", filepath.Join(home, "config"))
	t.Chdir(t.TempDir())
	mock := true
	document := config.Document{Schema: 1, Profile: "asmond", DeviceID: "012345678901234567890123", Mock: &mock,
		Allow: []string{"cpu_usage"}, Broker: config.BrokerSettings{Address: "127.0.0.1:39188", LocalPlaintext: true}}
	profiles, err := localstate.UserProfiles()
	if err != nil {
		t.Fatal(err)
	}
	if err := profiles.Save("fixture", document, nil); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile("fixture", []byte("local file"), 0600); err != nil {
		t.Fatal(err)
	}
	path, err := configPath("fixture")
	if err != nil || path != filepath.Join(profiles.Dir, "fixture.json") {
		t.Fatalf("expected named profile: %q, %v", path, err)
	}
	if path, err := configPath("./fixture"); err != nil || path != "./fixture" {
		t.Fatalf("expected explicit file: %q, %v", path, err)
	}
}
