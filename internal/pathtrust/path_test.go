package pathtrust

import (
	"os"
	"path/filepath"
	"testing"
)

func TestResolveChecksBothSidesOfALocalSymlink(t *testing.T) {
	root := t.TempDir()
	data := filepath.Join(root, "safe")
	if err := os.Mkdir(data, 0700); err != nil {
		t.Fatal(err)
	}
	program := filepath.Join(data, "source")
	if err := os.WriteFile(program, nil, 0700); err != nil {
		t.Fatal(err)
	}
	link := filepath.Join(root, "link")
	if err := os.Symlink("safe", link); err != nil {
		t.Fatal(err)
	}
	if path, _, err := Resolve(filepath.Join(link, "source")); err != nil || filepath.Base(path) != "source" {
		t.Fatalf("trusted symlink failed: %v", err)
	}
	if err := os.Chmod(data, 0777); err != nil {
		t.Fatal(err)
	}
	if _, _, err := Resolve(filepath.Join(link, "source")); err == nil {
		t.Fatal("accepted a source beneath a writable path")
	}
	if err := EnsureDir(filepath.Join(link, "new")); err == nil {
		t.Fatal("created a directory beneath a writable path")
	}
	if _, err := os.Stat(filepath.Join(data, "new")); !os.IsNotExist(err) {
		t.Fatalf("unexpected filesystem change: %v", err)
	}
}
