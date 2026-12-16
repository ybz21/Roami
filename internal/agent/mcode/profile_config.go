//go:build !windows

package mcode

import (
	"errors"
	"os"
	"path/filepath"

	"golang.org/x/sys/unix"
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
	if !filepath.IsAbs(profileDir) || filepath.Clean(profileDir) != profileDir || profileDir == "/" {
		return nil, os.ErrInvalid
	}
	parent, privateParent, err := openAncestorsWithPrivacy(filepath.Dir(profileDir))
	if err != nil {
		return nil, err
	}
	defer parent.Close()
	profile, _, err := openProfileDirectory(parent, filepath.Base(profileDir), privateParent)
	if err != nil {
		return nil, err
	}
	defer profile.Close()
	dir, err := profile.Open(".")
	if err != nil {
		return nil, err
	}
	defer dir.Close()
	// os.Root.OpenFile can resolve links within the root even with O_NOFOLLOW.
	fd, err := unix.Openat(int(dir.Fd()), name, unix.O_RDONLY|unix.O_NOFOLLOW|unix.O_CLOEXEC|unix.O_NONBLOCK, 0)
	if err != nil {
		return nil, err
	}
	return os.NewFile(uintptr(fd), name), nil
}

// WriteProfileConfig replaces the configuration or removes it during rollback.
func WriteProfileConfig(profileDir string, contents []byte, exists bool) error {
	profile, err := prepareProfile(profileDir)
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
	return writeProfileFile(profile, "config.yaml", contents)
}
