package source

import (
	"context"
	"errors"
	"strings"
	"testing"
	"time"

	"pipej/internal/config"
)

const generatedCapabilities = `{
  "type":"asmond_stream_capabilities","schema":1,"version":"test",
  "formats":["recording_snapshot-v1"],"recording_schema":1,"envelope_schema":1,
  "groups":["cpu","memory","temperatures"],"default_groups":["cpu","memory"],
  "default_interval_s":2.0,"min_interval_s":1.0,"max_interval_s":3600.0,
  "mock":true,"native_platforms":["Darwin"],"max_line_bytes":2105344,
  "file_output":false,"network":false,"power_authorization":"cached_noninteractive_sudo_only",
  "sigkill_cleanup_guaranteed":false,"states":["waiting","fresh","stale","ended","stopped","error"]
}`

func TestAsmondCapabilities(t *testing.T) {
	launch := config.Launch{Groups: []string{"cpu", "memory"}, IntervalSeconds: 10}
	if size, err := validateCapabilities([]byte(generatedCapabilities), launch, true); size != maxStreamLine || err != nil {
		t.Fatalf("valid capabilities: size=%d, err=%v", size, err)
	}
	for name, replace := range map[string][2]string{
		"wrong schema":   {`"schema":1`, `"schema":"1"`},
		"duplicate key":  {`"schema":1`, `"schema":1,"schema":1`},
		"wrong group":    {`"groups":["cpu","memory","temperatures"]`, `"groups":["cpu","batteries"]`},
		"invalid type":   {`"formats":["recording_snapshot-v1"]`, `"formats":["recording_snapshot-v1",42]`},
		"unknown format": {"recording_snapshot-v1", "recording_snapshot-v2"},
		"file output":    {`"file_output":false`, `"file_output":true`},
		"network":        {`"network":false`, `"network":true`},
		"missing flag":   {`"file_output":false,`, ""},
		"line length":    {"2105344", "2105345"},
		"cadence":        {`"max_interval_s":3600.0`, `"max_interval_s":3.0`},
		"mock":           {`"mock":true`, `"mock":false`},
		"sudo":           {"cached_noninteractive_sudo_only", "interactive"},
		"second object":  {`}`, `}{ }`},
	} {
		t.Run(name, func(t *testing.T) {
			raw := strings.Replace(generatedCapabilities, replace[0], replace[1], 1)
			if size, err := validateCapabilities([]byte(raw), launch, true); size != 0 || !errors.Is(err, errCapabilities) {
				t.Fatalf("unsupported capabilities: size=%d, err=%v", size, err)
			}
		})
	}
}

func TestAsmondLegacyHelp(t *testing.T) {
	for names, want := range map[string]bool{
		"probe,doctor,report,record,follow":        true,
		"probe,doctor,report,record,follow,stream": false,
		"probe,doctor,report,record":               false,
	} {
		raw := []byte("usage: asmond ...\n\npositional arguments:\n  {" + names + "}\n    ...\n")
		if got := legacyAsmondHelp(raw); got != want {
			t.Errorf("%s: got %t, want %t", names, got, want)
		}
	}
}

func TestAsmondStreamTerminalOutcomes(t *testing.T) {
	for _, test := range []struct {
		name, fixture           string
		state                   FrameState
		finite, retry, rejected bool
		message                 string
	}{
		{name: "finite", fixture: "clean", state: Completed, finite: true},
		{name: "continuous unexpected end", fixture: "clean", state: Completed, retry: true, message: "stopped unexpectedly"},
		{name: "unexpected EOF", fixture: "clean", state: Observation, retry: true, message: "without a complete terminal"},
		{name: "truncated frame", fixture: "partial", state: Observation, retry: true, message: "without a complete terminal"},
		{name: "invalid input", fixture: "clean", state: Observation, message: "invalid generated observation"},
		{name: "permanent refusal", fixture: "reject", state: Failed, rejected: true, message: "exit 2"},
		{name: "transient acquisition failure", fixture: "fail", state: Failed, retry: true, message: "stopped unexpectedly"},
	} {
		t.Run(test.name, func(t *testing.T) {
			proc, err := startChild(fixtureExecutable(t), fixtureArgs(test.fixture), true)
			if err != nil {
				t.Fatal(err)
			}
			got := readOutput(t.Context(), proc, nil, outputPolicy{startup: 3 * time.Second, streamLineBytes: 512, finiteStream: test.finite},
				func([]byte, time.Time) (FrameState, error) {
					if test.name == "invalid input" {
						return Observation, errors.New(test.message)
					}
					return test.state, nil
				}, func() {}, func() {})
			if test.message == "" {
				if got.err != nil {
					t.Fatal(got.err)
				}
			} else if got.err == nil || !strings.Contains(got.err.Error(), test.message) {
				t.Fatalf("outcome: %+v", got)
			}
			if got.retryable != test.retry || errors.Is(got.err, ErrAsmondRejected) != test.rejected {
				t.Fatalf("outcome: %+v", got)
			}
		})
	}
}

func TestAsmondStreamAllowsCaptureCleanup(t *testing.T) {
	proc, err := startChild(fixtureExecutable(t), fixtureArgs("slow-stop"), true)
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(t.Context(), 6*time.Second)
	defer cancel()
	got := readOutput(ctx, proc, nil, outputPolicy{startup: time.Second, streamLineBytes: 512},
		func([]byte, time.Time) (FrameState, error) {
			cancel()
			return Observation, nil
		}, func() {}, func() {})
	if code := childExitCode(proc.err); got.err != nil || code != 0 {
		t.Fatalf("source should finish its cleanup after SIGTERM: exit=%d, %v", code, got.err)
	}
}

func TestAsmondDefaultDurationKeepsExistingProfilesBounded(t *testing.T) {
	for _, tc := range []struct {
		mode             string
		configured, want int
	}{
		{"", 0, 3600}, {config.AsmondAuto, 42, 42}, {config.AsmondRecordFollow, 0, 3600},
		{config.AsmondDirect, 0, 0}, {config.AsmondDirect, 42, 42},
	} {
		p, err := Prepare(config.Config{Profile: "asmond", Launch: &config.Launch{
			Kind: "asmond", Executable: fixtureExecutable(t), Mode: tc.mode, DurationSeconds: tc.configured,
		}}, t.TempDir())
		if err != nil || p.launch.DurationSeconds != tc.want {
			t.Errorf("mode %q duration %d: want %d, err=%v", tc.mode, p.launch.DurationSeconds, tc.want, err)
		}
	}
}
