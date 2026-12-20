package config

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

const good = `{
  "schema":1,"profile":"asmond","mock":true,"device_id":"07ca2b00517f4ea779533e26",
  "metric_allowlist":["cpu_usage"],"mqtt":{"address":"127.0.0.1:39188","local_plaintext":true},
  "home_assistant":{"prefix":"ha_test","device_name":"Generated fixture"}
}`

func loadText(t *testing.T, raw string) (Config, error) {
	t.Helper()
	path := filepath.Join(t.TempDir(), "config.json")
	if err := os.WriteFile(path, []byte(raw), 0600); err != nil {
		t.Fatal(err)
	}
	return Load(path)
}

func TestLocalConfigIsExplicitAndOffline(t *testing.T) {
	cfg, err := loadText(t, good)
	if err != nil || !cfg.Mock || cfg.Broker.TLS != nil || cfg.HA.Prefix != "ha_test" {
		t.Fatalf("config rejected: %v", err)
	}
	for _, pair := range [][2]string{
		{"127.0.0.1", "localhost"}, {"127.0.0.1", "192.0.2.1"},
		{"127.0.0.1", "user:secret@host"}, {"39188", "+39188"},
		{`"mock":true`, `"mock":false`}, {`"mock":true`, `"Mock":true`},
		{`"mock":true`, `"mock":true,"mock":false`},
		{`"mock":true`, `"mock":true,"unknown":"PRIVATE_FIXTURE_ONLY"`},
		{"ha_test", "#"}, {"ha_test", "pipej"}, {"ha_test", "pipej/subprefix"},
	} {
		if _, err := loadText(t, strings.Replace(good, pair[0], pair[1], 1)); err == nil || strings.Contains(err.Error(), "PRIVATE_FIXTURE_ONLY") {
			t.Fatalf("invalid or unredacted config %v", err)
		}
	}
}

func TestCommandArgumentsRejectNullMembers(t *testing.T) {
	raw := strings.Replace(good, `"mock":true`, `"mock":true,"launch":{"kind":"command","executable":"/usr/bin/true","args":[null]}`, 1)
	if _, err := loadText(t, raw); err == nil || !strings.Contains(err.Error(), "launch.args[0]") {
		t.Fatalf("null command argument: %v", err)
	}
	cfg, err := loadText(t, strings.Replace(raw, "[null]", `[""]`, 1))
	if err != nil || len(cfg.Launch.Args) != 1 || cfg.Launch.Args[0] != "" {
		t.Fatalf("explicit empty argument was changed: %v", err)
	}
}

func TestPrivateCredentialFiles(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "fixture")
	if err := os.WriteFile(path, []byte("generated\r\n"), 0600); err != nil {
		t.Fatal(err)
	}
	value, err := secret(path)
	if err != nil || string(value) != "generated" {
		t.Fatalf("secret read failed: %v", err)
	}
	link := filepath.Join(dir, "link")
	if err := os.Symlink(path, link); err != nil {
		t.Fatal(err)
	}
	if _, err := secret(link); err == nil {
		t.Fatal("symlink accepted")
	}
	if err := os.Chmod(path, 0640); err != nil {
		t.Fatal(err)
	}
	if _, err := secret(path); err == nil {
		t.Fatal("group-readable credential accepted")
	}
}

func TestActionableRedactedDiagnostics(t *testing.T) {
	const private = "private_fixture_only"
	for _, tc := range []struct {
		name, raw, want string
	}{
		{"syntax", "{\n  \"schema\": @" + private + "\n}", "line 2, column 13: invalid JSON syntax"},
		{"duplicate", "{\n \"" + private + "\": 1,\n \"" + private + "\": 2\n}", "line 3, column 23: duplicate JSON key"},
		{"type", strings.Replace(good, `"127.0.0.1:39188"`, `["`+private+`"]`, 1), "mqtt.address: invalid type"},
		{"unknown field", strings.Replace(good, `"mock":true`, `"mock":true,"`+private+`":false`, 1), "unknown configuration field"},
		{"profile", strings.Replace(good, `"asmond"`, `"`+private+`"`, 1), "profile: choose asmond or generic"},
		{"mapping", strings.Replace(good, `"profile":"asmond"`, `"profile":"generic",
			"generic":{"time_basis":"receive_time","stale_after_ms":1000,
			"metrics":[{"id":"cpu_usage","name":"CPU","type":"number","path":"/`+private+`~2"}]}`, 1), "generic.metrics[0].path: invalid JSON Pointer escape"},
		{"allowlist", strings.Replace(good, `"cpu_usage"`, `"`+private+`"`, 1), "metric_allowlist[0]: unknown metric"},
		{"broker", strings.Replace(good, "127.0.0.1:39188", private, 1), "mqtt.address: expected host and numeric port"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			_, err := loadText(t, tc.raw)
			if err == nil || !strings.Contains(err.Error(), tc.want) || strings.Contains(err.Error(), private) {
				t.Fatalf("unexpected diagnostic %q, want %q without input", err, tc.want)
			}
		})
	}
}

func TestCAPathRequiresIntegrityAndAllowsPublicRead(t *testing.T) {
	root := t.TempDir()
	path := filepath.Join(root, "ca.pem")
	if err := os.WriteFile(path, []byte("generated test data"), 0644); err != nil {
		t.Fatal(err)
	}
	if _, err := readRegular(path, 256<<10, protectedCA); err != nil {
		t.Fatalf("protected public CA: %v", err)
	}
	if err := os.Chmod(path, 0666); err != nil {
		t.Fatal(err)
	}
	if _, err := readRegular(path, 256<<10, protectedCA); err != errUntrustedCA {
		t.Fatalf("writable CA was accepted: %v", err)
	}
	if err := os.Chmod(path, 0644); err != nil {
		t.Fatal(err)
	}
	link := filepath.Join(root, "link.pem")
	if err := os.Symlink(path, link); err != nil {
		t.Fatal(err)
	}
	if _, err := readRegular(link, 256<<10, protectedCA); err != errUntrustedCA {
		t.Fatalf("CA leaf link was accepted: %v", err)
	}
	if err := os.Chmod(root, 0777); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.Chmod(root, 0700) })
	if _, err := readRegular(path, 256<<10, protectedCA); err != errUntrustedCA {
		t.Fatalf("writable CA directory was accepted: %v", err)
	}
}
