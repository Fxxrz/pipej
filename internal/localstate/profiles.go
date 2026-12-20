package localstate

import (
	"bytes"
	"encoding/json"
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"syscall"

	"pipej/internal/config"
	"pipej/internal/pathtrust"
	"pipej/internal/profile"
)

type Profiles struct{ Dir string }

func UserProfiles() (Profiles, error) {
	root, err := os.UserConfigDir()
	if err != nil {
		return Profiles{}, errors.New("cannot locate the per-user configuration directory")
	}
	return Profiles{Dir: filepath.Join(root, "pipej", "profiles")}, nil
}

func validProfileName(name string) bool {
	if len(name) == 0 || len(name) > 40 {
		return false
	}
	for i, c := range name {
		if !(c >= 'a' && c <= 'z' || c >= '0' && c <= '9' || i > 0 && (c == '-' || c == '_')) {
			return false
		}
	}
	return true
}

func (p Profiles) Path(name string) (string, error) {
	if !validProfileName(name) {
		return "", errors.New("profile name must use lowercase letters, digits, hyphens or underscores")
	}
	return filepath.Join(p.Dir, name+".json"), nil
}

func (p Profiles) Names() ([]string, error) {
	_, err := os.Lstat(p.Dir)
	if errors.Is(err, fs.ErrNotExist) {
		return nil, nil
	}
	if err != nil || verifyPrivateDir(filepath.Dir(p.Dir)) != nil || verifyPrivateDir(p.Dir) != nil {
		return nil, errors.New("cannot use the private profiles directory")
	}
	entries, err := os.ReadDir(p.Dir)
	if err != nil {
		return nil, errors.New("cannot list saved profiles")
	}
	var names []string
	for _, entry := range entries {
		name, found := strings.CutSuffix(entry.Name(), ".json")
		if found && validProfileName(name) && entry.Type().IsRegular() {
			names = append(names, name)
		}
	}
	return names, nil
}

func (p Profiles) Read(name string) (config.Document, error) {
	path, err := p.Path(name)
	if err != nil {
		return config.Document{}, err
	}
	if err := p.verify(path); err != nil {
		return config.Document{}, err
	}
	return config.Read(path)
}

func (p Profiles) verify(path string) error {
	if verifyPrivateDir(filepath.Dir(p.Dir)) != nil || verifyPrivateDir(p.Dir) != nil {
		return errors.New("saved profile directory is missing or not private")
	}
	info, err := os.Lstat(path)
	if err != nil || !info.Mode().IsRegular() || info.Mode().Perm() != 0600 || !pathtrust.Private(path, info) {
		return errors.New("saved profile must be an owner-only regular file (mode 0600) with no extra access grants")
	}
	return nil
}

func (p Profiles) Lookup(name string) (string, error) {
	if name == "" {
		names, err := p.Names()
		if err != nil {
			return "", err
		}
		if len(names) != 1 {
			return "", errors.New("select a saved profile by name, or run pipej setup to create one")
		}
		name = names[0]
	}
	path, err := p.Path(name)
	if err != nil {
		return "", err
	}
	return path, p.verify(path)
}

// Save validates, serializes writers and replaces the profile in a single rename.
// A non-nil previous document is a compare-and-swap token for an interactive edit.
func (p Profiles) Save(name string, doc config.Document, previous *config.Document) error {
	path, err := p.Path(name)
	if err != nil {
		return err
	}
	if _, err := doc.Validate(); err != nil {
		return err
	}
	var payload bytes.Buffer
	encoder := json.NewEncoder(&payload)
	encoder.SetEscapeHTML(false)
	encoder.SetIndent("", "  ")
	if err := encoder.Encode(doc); err != nil {
		return errors.New("cannot serialize the saved profile")
	}
	if payload.Len() > config.MaxDocumentBytes {
		return errors.New("saved profile exceeds the 64 KiB configuration limit; shorten its fields")
	}
	if err := PrivateDir(filepath.Dir(p.Dir)); err != nil {
		return err
	}
	if err := PrivateDir(p.Dir); err != nil {
		return err
	}
	lock, err := Lock(p.Dir, "profiles")
	if err != nil {
		return err
	}
	defer lock.Close()
	if previous == nil {
		if _, err := os.Lstat(path); !errors.Is(err, fs.ErrNotExist) {
			return errors.New("profile name is already in use")
		}
	} else {
		old, err := p.Read(name)
		if err != nil {
			return err
		}
		before, _ := json.Marshal(previous)
		current, _ := json.Marshal(old)
		if string(before) != string(current) {
			return errors.New("profile changed during editing; reopen it and retry")
		}
		if err := allowEdit(old, doc); err != nil {
			return err
		}
	}
	tmp, err := os.CreateTemp(p.Dir, ".profile-*")
	if err != nil {
		return errors.New("cannot create profile staging file")
	}
	defer os.Remove(tmp.Name())
	defer tmp.Close()
	if err := tmp.Chmod(0600); err != nil {
		return errors.New("cannot set private profile permissions")
	}
	if info, statErr := tmp.Stat(); statErr != nil || info.Mode().Perm() != 0600 || !pathtrust.Private(tmp.Name(), info) {
		return errors.New("profile staging file has unsafe access permissions")
	}
	if _, err = payload.WriteTo(tmp); err == nil {
		err = tmp.Sync()
	}
	if closeErr := tmp.Close(); err == nil {
		err = closeErr
	}
	if err != nil || os.Rename(tmp.Name(), path) != nil {
		return errors.New("could not write the saved profile")
	}
	dir, err := os.Open(p.Dir)
	if err != nil {
		return errors.New("profile saved but directory durability could not be confirmed")
	}
	defer dir.Close()
	if err := dir.Sync(); err != nil && !errors.Is(err, syscall.EINVAL) && !errors.Is(err, syscall.ENOTSUP) {
		return errors.New("profile saved but directory durability could not be confirmed")
	}
	return nil
}

func allowEdit(old, next config.Document) error {
	if old.Mock == nil || next.Mock == nil || old.DeviceID != next.DeviceID || *old.Mock != *next.Mock || old.Profile != next.Profile {
		return errors.New("save as a new profile to change device identity, source profile or mock mode")
	}
	if old.HA == nil {
		return nil
	}
	if next.HA == nil || old.HA.Prefix != next.HA.Prefix || old.Broker.Address != next.Broker.Address {
		return errors.New("this change needs scoped cleanup of the existing Home Assistant discovery")
	}
	for _, id := range old.Allow {
		if !slices.Contains(next.Allow, id) {
			return errors.New("removing this metric needs scoped Home Assistant discovery cleanup")
		}
		if old.Generic != nil && next.Generic != nil {
			before := mappingFor(old.Generic.Metrics, id)
			after := mappingFor(next.Generic.Metrics, id)
			if before.Type != after.Type || before.Unit != after.Unit || before.Path != after.Path {
				return errors.New("changing the meaning of this metric needs scoped Home Assistant discovery cleanup")
			}
		}
	}
	return nil
}

func mappingFor(maps []profile.Mapping, id string) profile.Mapping {
	for _, mapping := range maps {
		if mapping.ID == id {
			return mapping
		}
	}
	return profile.Mapping{}
}

// ResolveImportPaths preserves the original working-directory interpretation of
// legacy configuration file references when saving into the profile store.
func ResolveImportPaths(doc *config.Document) error {
	for _, path := range []*string{&doc.Broker.CAFile, &doc.Broker.UsernameFile, &doc.Broker.PasswordFile} {
		if *path != "" && !filepath.IsAbs(*path) {
			base, err := os.Getwd()
			if err != nil {
				return errors.New("cannot resolve imported local path")
			}
			// The filesystem resolves a symlink before interpreting the next .. component.
			*path = base + "/" + *path
		}
	}
	return nil
}
