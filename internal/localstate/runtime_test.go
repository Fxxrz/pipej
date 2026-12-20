package localstate

import (
	"path/filepath"
	"testing"
)

func TestInstanceLockCanBeReacquired(t *testing.T) {
	root := filepath.Join(t.TempDir(), "runtime")
	if err := PrivateDir(root); err != nil {
		t.Fatal(err)
	}
	first, err := Lock(root, "mock_device")
	if err != nil {
		t.Fatal(err)
	}
	if second, err := Lock(root, "mock_device"); err == nil {
		second.Close()
		t.Fatal("same device acquired a second lock")
	}
	if err := first.Close(); err != nil {
		t.Fatal(err)
	}
	next, err := Lock(root, "mock_device")
	if err != nil {
		t.Fatal(err)
	}
	next.Close()
}
