package localstate

import (
	"bytes"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"syscall"
	"testing"

	"pipej/internal/config"
)

func TestProfileSaveAndProtectedDiscovery(t *testing.T) {
	profiles := Profiles{Dir: filepath.Join(t.TempDir(), "pipej", "profiles")}
	mock := true
	doc := config.Document{
		Schema: 1, Profile: "asmond", Mock: &mock, DeviceID: "07ca2b00517f4ea779533e26",
		Allow:  []string{"cpu_usage", "ram_used"},
		Broker: config.BrokerSettings{Address: "127.0.0.1:39188", LocalPlaintext: true},
		HA:     &config.HomeAssistant{Prefix: "homeassistant", Name: "Generated"},
	}
	if err := profiles.Save("example", doc, nil); err != nil {
		t.Fatal(err)
	}
	defer func() {
		names, err := profiles.Names()
		if err != nil || !slices.Equal(names, []string{"example"}) {
			t.Errorf("unexpected profiles %v (%v)", names, err)
		}
	}()
	path, err := profiles.Lookup("")
	if err != nil {
		t.Fatal(err)
	}
	info, err := os.Stat(path)
	if err != nil || info.Mode().Perm() != 0600 {
		t.Fatalf("unsafe profile mode: %v", err)
	}
	if err := profiles.Save("example", doc, nil); err == nil {
		t.Fatal("import silently overwrote an existing profile")
	}
	changed := doc
	changed.Allow = []string{"cpu_usage"}
	if err := profiles.Save("example", changed, &doc); err == nil {
		t.Fatal("removing a retained HA metric was accepted")
	}
	changed.Allow = []string{"cpu_usage", "ram_used", "ram_used_pct"}
	if err := profiles.Save("example", changed, &doc); err != nil {
		t.Fatal(err)
	}
	if err := profiles.Save("example", doc, &doc); err == nil {
		t.Fatal("stale profile edit was accepted")
	}
	final, err := profiles.Read("example")
	if err != nil || final.DeviceID != doc.DeviceID || !slices.Equal(final.Allow, changed.Allow) {
		t.Fatalf("unexpected saved profile: %v / %v", final.Allow, err)
	}
}

func TestOversizedEditPreservesSavedProfile(t *testing.T) {
	profiles := Profiles{Dir: filepath.Join(t.TempDir(), "pipej", "profiles")}
	mock := true
	doc := config.Document{
		Schema: 1, Profile: "asmond", DeviceID: "123456789012345678901234", Mock: &mock,
		Allow: []string{"cpu_usage"}, Broker: config.BrokerSettings{Address: "127.0.0.1:39188", LocalPlaintext: true},
		Launch: &config.Launch{Kind: "command", Executable: "/usr/bin/true",
			Args: []string{strings.Repeat("&", 4096), strings.Repeat("<", 4096), strings.Repeat(">", 4096)}},
	}
	if err := profiles.Save("fixture", doc, nil); err != nil {
		t.Fatal(err)
	}
	previous, err := profiles.Read("fixture")
	if err != nil || !slices.Equal(previous.Launch.Args, doc.Launch.Args) {
		t.Fatalf("serialized arguments failed to round-trip: %v", err)
	}
	path, err := profiles.Lookup("fixture")
	if err != nil {
		t.Fatal(err)
	}
	before, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	large := *doc.Launch
	large.Args = make([]string, 20)
	for i := range large.Args {
		large.Args[i] = strings.Repeat("x", 4096)
	}
	doc.Launch = &large
	if err := profiles.Save("fixture", doc, &previous); err == nil || !strings.Contains(err.Error(), "64 KiB") {
		t.Fatalf("expected a size error: %v", err)
	}
	after, err := os.ReadFile(path)
	if err != nil || !bytes.Equal(before, after) {
		t.Fatalf("saved profile changed: %v", err)
	}
	if err := profiles.Save("too-large", doc, nil); err == nil {
		t.Fatal("saved an unreadable new profile")
	}
}

func TestProfileSaveWithRestrictiveUmask(t *testing.T) {
	profiles := Profiles{Dir: filepath.Join(t.TempDir(), "pipej", "profiles")}
	mock := true
	doc := config.Document{
		Schema: 1, Profile: "asmond", Mock: &mock, DeviceID: "07ca2b00517f4ea779533e26",
		Allow:  []string{"cpu_usage"},
		Broker: config.BrokerSettings{Address: "127.0.0.1:39188", LocalPlaintext: true},
	}
	defer syscall.Umask(syscall.Umask(0377))
	if err := profiles.Save("fixture", doc, nil); err != nil {
		t.Fatal(err)
	}
	old, err := profiles.Read("fixture")
	if err != nil {
		t.Fatal(err)
	}
	doc.Allow = []string{"cpu_usage", "ram_used"}
	if err := profiles.Save("fixture", doc, &old); err != nil {
		t.Fatal(err)
	}
	saved, err := profiles.Read("fixture")
	if err != nil || !slices.Equal(saved.Allow, doc.Allow) {
		t.Fatalf("saved profile was not readable: %v", err)
	}
}

func TestResolveImportPathsPreservesFilesystemResolution(t *testing.T) {
	root := t.TempDir()
	for _, dir := range []string{"target/child", "work"} {
		if err := os.MkdirAll(filepath.Join(root, dir), 0700); err != nil {
			t.Fatal(err)
		}
	}
	for _, part := range []string{"target", "work"} {
		if err := os.WriteFile(filepath.Join(root, part, "credential"), []byte(part), 0600); err != nil {
			t.Fatal(err)
		}
	}
	work := filepath.Join(root, "work")
	if err := os.Symlink("../target/child", filepath.Join(work, "linked")); err != nil {
		t.Fatal(err)
	}
	t.Chdir(work)
	doc := config.Document{Broker: config.BrokerSettings{PasswordFile: "linked/../credential"}}
	if err := ResolveImportPaths(&doc); err != nil {
		t.Fatal(err)
	}
	got, err := os.ReadFile(doc.Broker.PasswordFile)
	if err != nil || string(got) != "target" {
		t.Fatalf("import changed the referenced file: %q, %v", got, err)
	}
}
