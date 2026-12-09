package mcode

import (
	"crypto/rand"
	"errors"
	"os"

	"golang.org/x/sys/unix"
)

func makePrivateDirectory(parent *os.Root, name string) (*os.Root, error) {
	if err := parent.Mkdir(name, 0700); err != nil && !errors.Is(err, os.ErrExist) {
		return nil, err
	}
	return openDirectory(parent, name, false)
}

// WriteScopedHooks creates the profile beneath the instance and replaces its hook file atomically.
func WriteScopedHooks(dataDir string, contents []byte) error {
	data, err := openHome(dataDir)
	if err != nil {
		return err
	}
	defer data.Close()
	agents, err := makePrivateDirectory(data, "agents")
	if err != nil {
		return err
	}
	defer agents.Close()
	profile, err := makePrivateDirectory(agents, "mcode")
	if err != nil {
		return err
	}
	defer profile.Close()
	dir, err := profile.Open(".")
	if err != nil {
		return err
	}
	defer dir.Close()
	info, err := dir.Stat()
	if err != nil || info.Mode().Perm()&0077 != 0 {
		return os.ErrPermission
	}
	// The vendor uses the pane's umask if v2 does not exist.
	store, err := makePrivateDirectory(profile, "v2")
	if err != nil {
		return err
	}
	if err := store.Close(); err != nil {
		return err
	}
	name := ".hooks-" + rand.Text()
	file, err := profile.OpenFile(name, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0600)
	if err != nil {
		return err
	}
	defer profile.Remove(name)
	_, writeErr := file.Write(contents)
	if err := errors.Join(writeErr, file.Close()); err != nil {
		return err
	}
	return unix.Renameat(int(dir.Fd()), name, int(dir.Fd()), "hooks.json")
}
