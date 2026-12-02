package terminallog

import (
	"crypto/rand"
	"encoding/hex"
	"errors"
	"fmt"
	"log"
	"os"

	"github.com/ybz21/Roami/internal/filelock"
)

type logDirectory struct {
	*os.Root
	handle *os.File
}

func openLogDir(path string) (*logDirectory, error) {
	root, err := os.OpenRoot(path)
	if err != nil {
		return nil, err
	}
	return directoryFromRoot(root)
}

func directoryFromRoot(root *os.Root) (*logDirectory, error) {
	handle, err := root.Open(".")
	if err != nil {
		_ = root.Close()
		return nil, err
	}
	return &logDirectory{root, handle}, nil
}

func (d *logDirectory) Close() error {
	return errors.Join(d.handle.Close(), d.Root.Close())
}

// A stable guard serializes namespace changes across Roami writers and readers.
const logGuardName = ".terminal-log.lock"

func (d *logDirectory) guard(shared bool) (func(), error) {
	name := logGuardName
	flag := os.O_RDWR | os.O_CREATE
	if shared {
		flag = os.O_RDONLY
	}
	if st, err := d.Lstat(name); err == nil && !st.Mode().IsRegular() {
		return nil, errLogReplaced
	} else if err != nil && !os.IsNotExist(err) {
		return nil, err
	}
	f, err := d.OpenFile(name, flag, 0600)
	if err != nil {
		return nil, err
	}
	unlock, err := filelock.Lock(f, shared, false)
	if err != nil {
		_ = f.Close()
		return nil, err
	}
	release := func() { _ = unlock(); _ = f.Close() }
	if _, err := currentFile(d, name, f); err != nil {
		release()
		return nil, err
	}
	return release, nil
}

type stagedLogs struct {
	*logDirectory
	parent *logDirectory
	name   string
}

func (d *logDirectory) stage() (*stagedLogs, error) {
	var random [12]byte
	if _, err := rand.Read(random[:]); err != nil {
		return nil, err
	}
	name := ".terminal-log-" + hex.EncodeToString(random[:])
	if err := d.Mkdir(name, 0700); err != nil {
		return nil, err
	}
	root, err := d.OpenRoot(name)
	if err != nil {
		return nil, err
	}
	dir, err := directoryFromRoot(root)
	if err != nil {
		return nil, err
	}
	return &stagedLogs{dir, d, name}, nil
}

func (s *stagedLogs) take(name string, expected os.FileInfo) error {
	if err := moveLog(s.parent, name, s.logDirectory, name); err != nil {
		return err
	}
	actual, err := s.Lstat(name)
	if err != nil || !actual.Mode().IsRegular() || !os.SameFile(expected, actual) {
		return fmt.Errorf("%w: %s", errLogReplaced, name)
	}
	return nil
}

func (s *stagedLogs) restore(name string) error {
	if err := moveLog(s.logDirectory, name, s.parent, name); err != nil && !os.IsNotExist(err) {
		return fmt.Errorf("terminal log preserved in %s/%s: %w", s.name, name, err)
	}
	return nil
}

func (s *stagedLogs) publish(from, to string) error {
	return moveLog(s.logDirectory, from, s.parent, to)
}

func (s *stagedLogs) discard(name string) {
	if err := discardRotatedLog(s, name); err != nil && !os.IsNotExist(err) {
		log.Printf("terminal log preserved in %s/%s: %v", s.name, name, err)
	}
}

func (s *stagedLogs) close() {
	_ = s.logDirectory.Close()
	// A replacement that could not be restored must remain available for recovery.
	_ = s.parent.Remove(s.name)
}

func sameLogContents(before, after os.FileInfo) bool {
	return os.SameFile(before, after) && before.Size() == after.Size() && before.ModTime().Equal(after.ModTime())
}

func currentFile(root *logDirectory, name string, f *os.File) (os.FileInfo, error) {
	st, err := f.Stat()
	if err != nil {
		return nil, err
	}
	entry, err := root.Lstat(name)
	if err != nil {
		return nil, err
	}
	if !entry.Mode().IsRegular() || !os.SameFile(st, entry) {
		return nil, fmt.Errorf("%w: %s", errLogReplaced, name)
	}
	return st, nil
}
