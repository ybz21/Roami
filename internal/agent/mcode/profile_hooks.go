package mcode

import (
	"crypto/rand"
	"errors"
	"os"
	"syscall"

	"github.com/ybz21/Roami/internal/fsguard"
	"golang.org/x/sys/unix"
)

func ownedProfileDirectory(root *os.Root, info os.FileInfo) bool {
	stat, ok := info.Sys().(*syscall.Stat_t)
	return ok && fsguard.OwnedByCurrentUser(info) && info.Mode().Perm()&0002 == 0 &&
		directoryHasNoPOSIXACL(root) && (info.Mode().Perm()&0020 == 0 || soleUserPrivateGroup(stat.Gid))
}

func makeProfileDirectory(parent *os.Root, name string, tighten bool) (*os.Root, error) {
	if err := parent.Mkdir(name, 0700); err != nil && !errors.Is(err, os.ErrExist) {
		return nil, err
	}
	root, info, err := openDirectory(parent, name, ownedProfileDirectory)
	if err != nil {
		return nil, err
	}
	if tighten || info.Mode().Perm()&0020 != 0 {
		if err := tightenProfileDirectory(root, info); err != nil {
			root.Close()
			return nil, err
		}
	}
	return root, nil
}

func tightenProfileDirectory(root *os.Root, info os.FileInfo) error {
	const privateMode = os.ModeDir | 0700
	dir, err := root.Open(".")
	if err != nil {
		return err
	}
	defer dir.Close()
	current, err := dir.Stat()
	if err != nil || !sameDirectory(info, current) || current.Mode() != info.Mode() && current.Mode() != privateMode ||
		!fileHasNoPOSIXACL(dir) {
		return os.ErrPermission
	}
	if current.Mode() == privateMode {
		return nil
	}
	if err := unix.Fchmod(int(dir.Fd()), 0700); err != nil {
		return err
	}
	current, err = dir.Stat()
	if err != nil || !sameDirectory(info, current) || current.Mode() != privateMode || !fileHasNoPOSIXACL(dir) {
		return os.ErrPermission
	}
	return nil
}

// EnsureScopedProfile prepares private directories before MCode can create them with its umask.
func EnsureScopedProfile(dataDir string) error {
	profile, err := prepareScopedProfile(dataDir)
	if err != nil {
		return err
	}
	return profile.Close()
}

func prepareScopedProfile(dataDir string) (*os.Root, error) {
	data, err := openAncestors(dataDir)
	if err != nil {
		return nil, err
	}
	defer data.Close()
	agents, err := makeProfileDirectory(data, "agents", false)
	if err != nil {
		return nil, err
	}
	defer agents.Close()
	profile, err := makeProfileDirectory(agents, "mcode", true)
	if err != nil {
		return nil, err
	}
	store, err := makeProfileDirectory(profile, "v2", true)
	if err != nil {
		profile.Close()
		return nil, err
	}
	store.Close()
	return profile, nil
}

// WriteScopedHooks creates the profile beneath the instance and replaces its hook file atomically.
func WriteScopedHooks(dataDir string, contents []byte) error {
	profile, err := prepareScopedProfile(dataDir)
	if err != nil {
		return err
	}
	defer profile.Close()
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
