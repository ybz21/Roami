//go:build !windows

package mcode

import (
	"crypto/rand"
	"errors"
	"os"
	"path/filepath"
	"syscall"

	"github.com/ybz21/Roami/internal/fsguard"
	"golang.org/x/sys/unix"
)

func ownedProfileDirectory(root *os.Root, info os.FileInfo, privateParent bool) bool {
	stat, ok := info.Sys().(*syscall.Stat_t)
	perm := info.Mode().Perm()
	return ok && fsguard.OwnedByCurrentUser(info) && perm&0002 == 0 && directoryHasNoPOSIXACL(root) &&
		(perm&0020 == 0 || privateParent || soleUserPrivateGroup(stat.Gid))
}

func openProfileDirectory(parent *os.Root, name string, privateParent bool) (*os.Root, os.FileInfo, error) {
	return openDirectory(parent, name, func(root *os.Root, info os.FileInfo) bool {
		return ownedProfileDirectory(root, info, privateParent)
	})
}

func makeProfileDirectory(parent *os.Root, name string, tighten, privateParent bool) (*os.Root, bool, error) {
	if err := parent.Mkdir(name, 0700); err != nil && !errors.Is(err, os.ErrExist) {
		return nil, false, err
	}
	root, info, err := openProfileDirectory(parent, name, privateParent)
	if err != nil {
		return nil, false, err
	}
	if tighten || info.Mode().Perm()&0020 != 0 {
		info, err = tightenProfileDirectory(root, info)
		if err != nil {
			root.Close()
			return nil, false, err
		}
	}
	return root, privateParent || privateParentDirectory(root, info), nil
}

func tightenProfileDirectory(root *os.Root, info os.FileInfo) (os.FileInfo, error) {
	const privateMode = os.ModeDir | 0700
	dir, err := root.Open(".")
	if err != nil {
		return nil, err
	}
	defer dir.Close()
	current, err := dir.Stat()
	if err != nil || !sameDirectory(info, current) || current.Mode() != info.Mode() && current.Mode() != privateMode ||
		!fileHasNoPOSIXACL(dir) {
		return nil, os.ErrPermission
	}
	if current.Mode() == privateMode {
		return current, nil
	}
	if err := unix.Fchmod(int(dir.Fd()), 0700); err != nil {
		return nil, err
	}
	current, err = dir.Stat()
	if err != nil || !sameDirectory(info, current) || current.Mode() != privateMode || !fileHasNoPOSIXACL(dir) {
		return nil, os.ErrPermission
	}
	return current, nil
}

// EnsureProfile prepares private directories before MCode can create them with its umask.
func EnsureProfile(profileDir string) error {
	profile, err := prepareProfile(profileDir)
	if err != nil {
		return err
	}
	return profile.Close()
}

func prepareProfile(profileDir string) (*os.Root, error) {
	if !filepath.IsAbs(profileDir) || filepath.Clean(profileDir) != profileDir || profileDir == "/" {
		return nil, os.ErrInvalid
	}
	parent, privateParent, err := openAncestorsWithPrivacy(filepath.Dir(profileDir))
	if err != nil {
		return nil, err
	}
	defer parent.Close()
	profile, privateParent, err := makeProfileDirectory(parent, filepath.Base(profileDir), true, privateParent)
	if err != nil {
		return nil, err
	}
	store, _, err := makeProfileDirectory(profile, "v2", true, privateParent)
	if err != nil {
		profile.Close()
		return nil, err
	}
	store.Close()
	return profile, nil
}

// WriteProfileHooks prepares the profile directory and replaces its hook file atomically.
func WriteProfileHooks(profileDir string, contents []byte) error {
	profile, err := prepareProfile(profileDir)
	if err != nil {
		return err
	}
	defer profile.Close()
	if info, err := profile.Lstat("hooks.json"); err == nil && !info.Mode().IsRegular() {
		return os.ErrPermission
	} else if err != nil && !errors.Is(err, os.ErrNotExist) {
		return err
	}
	return writeProfileFile(profile, "hooks.json", contents)
}

func writeProfileFile(profile *os.Root, target string, contents []byte) error {
	dir, err := profile.Open(".")
	if err != nil {
		return err
	}
	defer dir.Close()
	name := ".roami-" + rand.Text()
	file, err := profile.OpenFile(name, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0600)
	if err != nil {
		return err
	}
	defer profile.Remove(name)
	_, writeErr := file.Write(contents)
	if writeErr == nil {
		writeErr = file.Sync()
	}
	if err := errors.Join(writeErr, file.Close()); err != nil {
		return err
	}
	if err := unix.Renameat(int(dir.Fd()), name, int(dir.Fd()), target); err != nil {
		return err
	}
	_ = dir.Sync()
	return nil
}
