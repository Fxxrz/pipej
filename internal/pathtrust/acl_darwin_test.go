package pathtrust

import (
	"os"
	"os/exec"
	"path/filepath"
	"testing"
)

func TestMacACLSeparatesSharedReadFromPrivateAccess(t *testing.T) {
	file := filepath.Join(t.TempDir(), "fixture")
	if err := os.WriteFile(file, []byte("fixture"), 0600); err != nil {
		t.Fatal(err)
	}
	setACL := func(args ...string) {
		t.Helper()
		out, err := exec.Command("/bin/chmod", append(args, file)...).CombinedOutput()
		if err != nil {
			t.Fatalf("configure test ACL: %v: %s", err, out)
		}
	}
	t.Cleanup(func() { setACL("-N") })
	setACL("+a", "everyone deny delete")
	info, err := os.Lstat(file)
	if err != nil || !Private(file, info) {
		t.Fatalf("deny-only ACL was rejected: %v", err)
	}
	setACL("+a", "everyone allow read")
	if _, _, err := Resolve(file); err != nil {
		t.Fatalf("read-only access on public source was rejected: %v", err)
	}
	if Private(file, info) {
		t.Fatal("extra read grant was accepted on a private file")
	}
	setACL("+a", "everyone allow write")
	if _, _, err := Resolve(file); err == nil {
		t.Fatal("extra write grant was accepted")
	}
}
