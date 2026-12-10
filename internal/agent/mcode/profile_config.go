package mcode

import (
	"errors"
	"os"

	"golang.org/x/sys/unix"
)

// OpenScopedConfig accepts legacy profile modes so configuration can be viewed before applying a preset.
func OpenScopedConfig(dataDir string) (*os.File, error) {
	data, privateParent, err := openAncestorsWithPrivacy(dataDir)
	if err != nil {
		return nil, err
	}
	defer data.Close()
	agents, info, err := openProfileDirectory(data, "agents", privateParent)
	if err != nil {
		return nil, err
	}
	defer agents.Close()
	privateParent = privateParent || privateParentDirectory(agents, info)
	profile, _, err := openProfileDirectory(agents, "mcode", privateParent)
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
	fd, err := unix.Openat(int(dir.Fd()), "config.yaml", unix.O_RDONLY|unix.O_NOFOLLOW|unix.O_CLOEXEC|unix.O_NONBLOCK, 0)
	if err != nil {
		return nil, err
	}
	return os.NewFile(uintptr(fd), "config.yaml"), nil
}

// WriteScopedConfig replaces the configuration or removes it during rollback.
func WriteScopedConfig(dataDir string, contents []byte, exists bool) error {
	profile, err := prepareScopedProfile(dataDir)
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
