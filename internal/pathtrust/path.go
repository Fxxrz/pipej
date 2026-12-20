// Package pathtrust verifies local paths against modification by other accounts.
package pathtrust

import (
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"syscall"
)

var errUnsafe = errors.New("path ownership or permissions are unsafe")

// Resolve checks every component, including symlink targets, before returning
// its canonical path. root, the current user, and system administration groups
// are trusted. A sticky shared directory can contain a separately owned entry.
func Resolve(path string) (string, os.FileInfo, error) {
	if !filepath.IsAbs(path) {
		return "", nil, errUnsafe
	}
	current := "/"
	left := strings.Split(path, "/")
	info, err := os.Lstat(current)
	if err != nil {
		return "", nil, err
	}
	if !trusted(current, info) {
		return "", nil, errUnsafe
	}
	links := 0
	for len(left) > 0 {
		part := left[0]
		left = left[1:]
		if part == "" {
			continue
		}
		if !info.IsDir() {
			return "", nil, errUnsafe
		}
		next := filepath.Join(current, part)
		info, err = os.Lstat(next)
		if err != nil {
			return "", nil, err
		}
		if !trusted(next, info) {
			return "", nil, errUnsafe
		}
		if info.Mode()&os.ModeSymlink == 0 {
			current = next
			continue
		}
		links++
		if links > 40 {
			return "", nil, errUnsafe
		}
		target, err := os.Readlink(next)
		if err != nil {
			return "", nil, err
		}
		if filepath.IsAbs(target) {
			current = "/"
		}
		info, err = os.Lstat(current)
		if err != nil {
			return "", nil, err
		}
		left = append(strings.Split(target, "/"), left...)
	}
	return current, info, nil
}

func trusted(path string, info os.FileInfo) bool {
	stat, ok := info.Sys().(*syscall.Stat_t)
	if !ok || stat.Uid != 0 && stat.Uid != uint32(os.Geteuid()) {
		return false
	}
	mode := info.Mode()
	if mode&os.ModeSymlink != 0 {
		// POSIX mode bits do not control modification of symlinks.
		return true
	}
	if !info.IsDir() || mode&os.ModeSticky == 0 {
		if mode.Perm()&0002 != 0 || mode.Perm()&0020 != 0 && !trustedGroup(stat.Gid) {
			return false
		}
	}
	return allowedACL(path, false)
}

// TrustedFile checks an opened regular file after Resolve verified its parent path.
func TrustedFile(path string, info os.FileInfo) bool {
	return info.Mode().IsRegular() && trusted(path, info)
}

// Private checks a leaf whose parent was already verified with Resolve.
func Private(path string, info os.FileInfo) bool {
	stat, ok := info.Sys().(*syscall.Stat_t)
	return ok && stat.Uid == uint32(os.Geteuid()) && info.Mode().Perm()&0077 == 0 &&
		info.Mode()&os.ModeSymlink == 0 && allowedACL(path, true)
}

// EnsureDir creates missing directories only beneath an already verified parent.
func EnsureDir(path string) error {
	_, info, err := Resolve(path)
	if err == nil {
		if !info.IsDir() {
			return errUnsafe
		}
		return nil
	}
	if !errors.Is(err, fs.ErrNotExist) {
		return err
	}
	if err := EnsureDir(filepath.Dir(path)); err != nil {
		return err
	}
	err = os.Mkdir(path, 0700)
	if err == nil {
		// Restore owner access when the caller's umask removed it.
		if err := os.Chmod(path, 0700); err != nil {
			return err
		}
	} else if !errors.Is(err, fs.ErrExist) {
		return err
	}
	_, info, err = Resolve(path)
	if err != nil {
		return err
	}
	if !info.IsDir() {
		return errUnsafe
	}
	return nil
}
