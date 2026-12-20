package main

import (
	"bytes"
	"context"
	"errors"
	"io"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"testing"

	"pipej/internal/config"
	"pipej/internal/localstate"
	"pipej/internal/profile"
	"pipej/internal/telemetry"
)

func TestSetupSavesAReadyMockProfile(t *testing.T) {
	profiles := localstate.Profiles{Dir: filepath.Join(t.TempDir(), "pipej", "profiles")}
	input := strings.Join([]string{
		"asmond", "y", "stdin", "cpu_usage,ram_used", "127.0.0.1:39188", "y", "y", "homeassistant", "Fixture Mac", "n", "y", "",
	}, "\n")
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	var output bytes.Buffer
	if err := setupProfile(newPrompts(ctx, strings.NewReader(input), &output), profiles, "fixture", nil); err != nil {
		t.Fatalf("setup: %v\n%s", err, output.String())
	}
	doc, err := profiles.Read("fixture")
	if err != nil || len(doc.DeviceID) != 24 || doc.HA == nil || doc.HA.Name != "Fixture Mac" || doc.Launch != nil {
		t.Fatalf("setup did not persist the profile: %v", err)
	}
	if !strings.Contains(output.String(), "Configuration OK (offline)") || !strings.Contains(output.String(), "Saved profile fixture") {
		t.Fatalf("missing setup confirmation: %s", output.String())
	}
}

func TestNoArgumentsInHeadlessModeReturnsUsage(t *testing.T) {
	var out, stderr bytes.Buffer
	if code := run(nil, strings.NewReader(""), &out, &stderr); code != 2 || !strings.Contains(stderr.String(), "Usage:") || strings.Contains(stderr.String(), "Start setup") {
		t.Fatalf("headless behavior: %d / %q", code, stderr.String())
	}
}

func TestSetupCanReviseBrokerWithoutStartingOver(t *testing.T) {
	profiles := localstate.Profiles{Dir: filepath.Join(t.TempDir(), "pipej", "profiles")}
	input := strings.Join([]string{
		"asmond", "y", "stdin", "cpu_usage", "127.0.0.1:39188", "y", "n",
		":back", "127.0.0.1:39189", "", "", "n", "y", "",
	}, "\n")
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	var output bytes.Buffer
	if err := setupProfile(newPrompts(ctx, strings.NewReader(input), &output), profiles, "fixture", nil); err != nil {
		t.Fatalf("setup: %v\n%s", err, output.String())
	}
	doc, err := profiles.Read("fixture")
	if err != nil || doc.Broker.Address != "127.0.0.1:39189" || len(doc.Allow) != 1 || doc.Allow[0] != "cpu_usage" {
		t.Fatalf("saved unexpected setup: %+v / %v", doc, err)
	}
}

func TestSetupCancelLeavesOriginalProfile(t *testing.T) {
	profiles := localstate.Profiles{Dir: filepath.Join(t.TempDir(), "pipej", "profiles")}
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	input := strings.NewReader("asmond\ny\nstdin\ncpu_usage\n127.0.0.1:39188\ny\nn\nn\ny\n")
	if err := setupProfile(newPrompts(ctx, input, io.Discard), profiles, "fixture", nil); err != nil {
		t.Fatal(err)
	}
	previous, err := profiles.Read("fixture")
	if err != nil {
		t.Fatal(err)
	}
	input = strings.NewReader("\n\n127.0.0.1:39189\n:cancel\n")
	var output bytes.Buffer
	if err := setupProfile(newPrompts(ctx, input, &output), profiles, "fixture", &previous); !errors.Is(err, errSetupCancelled) {
		t.Fatalf("expected cancellation: %v\n%s", err, output.String())
	}
	if !strings.Contains(output.String(), "Input (stdin/command/asmond) [stdin]") {
		t.Fatal("editing stdin profile changed the source default")
	}
	current, err := profiles.Read("fixture")
	if err != nil || current.DeviceID != previous.DeviceID || current.Broker.Address != previous.Broker.Address {
		t.Fatalf("cancel changed the profile: %+v / %v", current, err)
	}
}

func TestGenericReviewKeepsSavedMappingsAndMasksArguments(t *testing.T) {
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	var output bytes.Buffer
	launch := &config.Launch{Kind: "command", Executable: "/usr/bin/true", Args: []string{"private-fixture"}}
	input := strings.NewReader("\n\n\n\n")
	got := setupLaunch(newPrompts(ctx, input, &output), "generic", launch, false)
	if got == nil || len(got.Args) != 1 || got.Args[0] != "private-fixture" || strings.Contains(output.String(), "private-fixture") {
		t.Fatalf("existing command argument was lost or echoed")
	}

	stamp, mock, avail := "/clock", "/generated", "/available"
	mapping := profile.Mapping{ID: "sample", Name: "Sample", Path: "/stream/data", Type: telemetry.Number, Unit: "Hz", AvailablePath: &avail}
	previous := &profile.GenericConfig{TimeBasis: telemetry.SourceTime, StaleAfterMS: 3333, TimestampPath: &stamp,
		MockPath: &mock, Metrics: []profile.Mapping{mapping, {ID: "disabled", Name: "Disabled", Path: "/disabled", Type: telemetry.Integer}}}
	p := newPrompts(ctx, strings.NewReader(strings.Repeat("\n", 18)), io.Discard)
	gotMapping, allow := setupGeneric(p, previous, []string{"sample"})
	if p.err != nil || !reflect.DeepEqual(gotMapping, previous) || !slices.Equal(allow, []string{"sample"}) {
		t.Fatalf("generic draft lost its existing values: %+v / %v / %v", gotMapping, allow, p.err)
	}
}

func TestAsmondReviewShowsProgramBeforePermissionPrompt(t *testing.T) {
	mock := true
	doc := config.Document{Schema: 1, DeviceID: "123456789012345678901234", Profile: "asmond", Mock: &mock,
		Allow: []string{"cpu_usage"}, Broker: config.BrokerSettings{Address: "127.0.0.1:39188", LocalPlaintext: true},
		Launch: &config.Launch{Kind: "asmond", Executable: "/usr/bin/true", Mode: config.AsmondDirect}}
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	var output bytes.Buffer
	_, err := reviewProfile(newPrompts(ctx, strings.NewReader("\n\n\n"), &output), localstate.Profiles{}, "fixture", doc, nil)
	if !errors.Is(err, errSetupCancelled) {
		t.Fatalf("review: %v", err)
	}
	text := output.String()
	show, ask := strings.Index(text, "Programm /usr/bin/true"), strings.Index(text, "Run the shown Asmond program")
	if show < 0 || ask <= show || !strings.Contains(text, "Test MQTT connection now (y/n) [n]") || strings.Contains(text, "Teste MQTT-Anmeldung") {
		t.Fatalf("expected local summary before an opt-in probe: %s", text)
	}
}

func TestSetupPreservesLiteralArguments(t *testing.T) {
	for _, tc := range []struct {
		input, want string
		err         error
	}{
		{"  with spaces  ", "  with spaces  ", nil},
		{"   ", "   ", nil},
		{"", "existing", nil},
		{":empty", "", nil},
		{"::cancel", ":cancel", nil},
		{":cancel", "existing", errSetupCancelled},
		{":back", "existing", errSetupBack},
	} {
		p := newPrompts(t.Context(), strings.NewReader(tc.input+"\n"), io.Discard)
		p.wizard = true
		if got := p.field("Argument", "existing", "", true); got != tc.want || p.err != tc.err {
			t.Errorf("input %q = %q, %v; want %q, %v", tc.input, got, p.err, tc.want, tc.err)
		}
	}
}
