package main

import (
	"bytes"
	"fmt"
	"strings"
	"testing"
	"time"
)

func TestSampleCLI(t *testing.T) {
	const path = "../../examples/chamber.mock.json"
	const correct = `"air/sensors":[{"temp~c":23.25,"rh":48.5,"rh_ok":true}]`
	for _, tc := range []struct {
		name   string
		age    time.Duration
		fields string
		code   int
		want   string
	}{
		{"fresh", time.Millisecond, correct, 0, "temperature\tnumber\tok\tavailable"},
		{"stale", time.Hour, correct, 1, "temperature\tnumber\tok\tsource_stale"},
		{"missing", time.Millisecond, `"x":"PRIVATE_FIXTURE_ONLY"`, 1, "temperature\tnumber\tmissing_path\tmissing_path"},
		{"wrong type", time.Millisecond, `"air/sensors":[{"temp~c":"PRIVATE_FIXTURE_ONLY","rh":48.5,"rh_ok":true}]`, 1, "temperature\tnumber\tinvalid_type_or_range\tinvalid_type_or_range"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			input := fmt.Sprintf(`{"when":%q,"mock":true,%s}`+"\nPRIVATE_FIXTURE_ONLY\n", time.Now().UTC().Add(-tc.age).Format(time.RFC3339Nano), tc.fields)
			var out, diagnostics bytes.Buffer
			code := run([]string{"sample", path}, strings.NewReader(input), &out, &diagnostics)
			if code != tc.code || diagnostics.Len() != 0 || !strings.Contains(out.String(), tc.want) || strings.Contains(out.String(), "PRIVATE_FIXTURE_ONLY") {
				t.Fatalf("sample: exit %d, stdout %q, stderr %q", code, out.String(), diagnostics.String())
			}
		})
	}
	for _, input := range []string{"", `{"incomplete":true}`, `{"broken":PRIVATE_FIXTURE_ONLY}` + "\n"} {
		var out, diagnostics bytes.Buffer
		if code := run([]string{"sample", path}, strings.NewReader(input), &out, &diagnostics); code != 1 || out.Len() != 0 ||
			!strings.Contains(diagnostics.String(), "stdin line 1") || strings.Contains(diagnostics.String(), "PRIVATE_FIXTURE_ONLY") {
			t.Fatalf("bad sample: exit %d, stdout %q, stderr %q", code, out.String(), diagnostics.String())
		}
	}
}

func TestMonitorRequiresTerminal(t *testing.T) {
	var out, diagnostics bytes.Buffer
	if code := run([]string{"-config", "../../examples/chamber.mock.json", "-monitor"}, nil, &out, &diagnostics); code != 2 || out.Len() != 0 ||
		!strings.Contains(diagnostics.String(), "requires an ANSI terminal") || strings.Contains(diagnostics.String(), "\x1b") {
		t.Fatalf("monitor with redirection: exit %d, stdout %q, stderr %q", code, out.String(), diagnostics.String())
	}
}
