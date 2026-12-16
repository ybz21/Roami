//go:build windows

package mcode

import (
	"crypto/rand"
	"errors"
	"os"
	"path/filepath"
)

// OpenProfileConfig opens config.yaml inside profileDir without following symlinks.
func OpenProfileConfig(profileDir string) (*os.File, error) {
	return openProfileFile(profileDir, "config.yaml")
}

// OpenProfileHooks opens hooks.json inside profileDir without following symlinks.
func OpenProfileHooks(profileDir string) (*os.File, error) {
	return openProfileFile(profileDir, "hooks.json")
}

func openProfileFile(profileDir, name string) (*os.File, error) {
	profile, err := openSafeRoot(profileDir)
	if err != nil {
		return nil, err
	}
	defer profile.Close()
	info, err := profile.Lstat(name)
	if err != nil {
		return nil, err
	}
	if !info.Mode().IsRegular() || info.Mode()&os.ModeSymlink != 0 {
		return nil, os.ErrPermission
	}
	return profile.Open(name)
}

// EnsureProfile prepares the profile directories on Windows.
func EnsureProfile(profileDir string) error {
	if !filepath.IsAbs(profileDir) || filepath.Clean(profileDir) != profileDir {
		return os.ErrInvalid
	}
	if err := os.MkdirAll(filepath.Join(profileDir, "v2"), 0700); err != nil {
		return err
	}
	root, err := openSafeRoot(profileDir)
	if err != nil {
		return err
	}
	return root.Close()
}

// WriteProfileConfig replaces the configuration or removes it during rollback.
func WriteProfileConfig(profileDir string, contents []byte, exists bool) error {
	if err := EnsureProfile(profileDir); err != nil {
		return err
	}
	profile, err := openSafeRoot(profileDir)
	if err != nil {
		return err
	}
	defer profile.Close()
	info, err := profile.Lstat("config.yaml")
	if err == nil && !info.Mode().IsRegular() {
		return os.ErrPermission
	}
	if err != nil && !errors.Is(err, os.ErrNotExist) {
		return err
	}
	if !exists {
		if err == nil {
			return profile.Remove("config.yaml")
		}
		return nil
	}
	return writeProfileFile(profileDir, profile, "config.yaml", contents)
}

// WriteProfileHooks prepares the profile directory and replaces its hook file atomically.
func WriteProfileHooks(profileDir string, contents []byte) error {
	if err := EnsureProfile(profileDir); err != nil {
		return err
	}
	profile, err := openSafeRoot(profileDir)
	if err != nil {
		return err
	}
	defer profile.Close()
	if info, err := profile.Lstat("hooks.json"); err == nil && !info.Mode().IsRegular() {
		return os.ErrPermission
	} else if err != nil && !errors.Is(err, os.ErrNotExist) {
		return err
	}
	return writeProfileFile(profileDir, profile, "hooks.json", contents)
}

func writeProfileFile(profileDir string, profile *os.Root, target string, contents []byte) error {
	name := ".roami-" + rand.Text()
	file, err := profile.OpenFile(name, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0600)
	if err != nil {
		return err
	}
	tmpPath := filepath.Join(profileDir, name)
	defer os.Remove(tmpPath)
	_, writeErr := file.Write(contents)
	if writeErr == nil {
		writeErr = file.Sync()
	}
	if err := errors.Join(writeErr, file.Close()); err != nil {
		return err
	}
	return os.Rename(tmpPath, filepath.Join(profileDir, target))
}
