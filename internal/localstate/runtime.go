// Package localstate owns private local files used across pipej commands.
package localstate

import (
	"errors"
	"os"
	"path/filepath"
	"syscall"

	"pipej/internal/pathtrust"
)

func PrivateDir(path string) error {
	if err := pathtrust.EnsureDir(path); err != nil {
		return errors.New("cannot create private pipej directory")
	}
	return verifyPrivateDir(path)
}

func verifyPrivateDir(path string) error {
	if _, _, err := pathtrust.Resolve(path); err != nil {
		return errors.New("pipej directory has an unsafe owner, path or access permissions")
	}
	info, err := os.Lstat(path)
	if err != nil || !info.IsDir() || info.Mode().Perm() != 0700 || !pathtrust.Private(path, info) {
		return errors.New("pipej directory must be owned by this user with mode 0700 and no extra access grants")
	}
	return nil
}

func RuntimeDir() (string, error) {
	base, err := os.UserCacheDir()
	if err != nil {
		return "", errors.New("cannot locate the per-user cache directory")
	}
	path := filepath.Join(base, "pipej", "runtime")
	if err := PrivateDir(filepath.Dir(path)); err != nil {
		return "", err
	}
	return path, PrivateDir(path)
}

func DeviceKey(device string, mock bool) string {
	if mock {
		return "mock_" + device
	}
	return "live_" + device
}

func Lock(dir, key string) (*os.File, error) {
	if err := verifyPrivateDir(dir); err != nil {
		return nil, err
	}
	path := filepath.Join(dir, key+".lock")
	flags := syscall.O_RDWR | syscall.O_CLOEXEC | syscall.O_NOFOLLOW | syscall.O_NONBLOCK
	fd, err := syscall.Open(path, flags|syscall.O_CREAT|syscall.O_EXCL, 0600)
	created := err == nil
	if errors.Is(err, os.ErrExist) {
		fd, err = syscall.Open(path, flags, 0)
	}
	if err != nil {
		return nil, errors.New("cannot open pipej lock")
	}
	file := os.NewFile(uintptr(fd), "pipej lock")
	if created {
		if err := file.Chmod(0600); err != nil {
			file.Close()
			return nil, errors.New("cannot set private pipej lock permissions")
		}
	}
	info, err := file.Stat()
	if err != nil || !info.Mode().IsRegular() || info.Mode().Perm() != 0600 || !pathtrust.Private(path, info) {
		file.Close()
		return nil, errors.New("pipej lock must be a private regular file")
	}
	if err := syscall.Flock(fd, syscall.LOCK_EX|syscall.LOCK_NB); err != nil {
		file.Close()
		return nil, errors.New("pipej lock unavailable (another instance may own it)")
	}
	// Keep the lock file in place. Unlinking could let another process lock a different inode.
	return file, nil
}
