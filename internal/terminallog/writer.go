package terminallog

import (
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"github.com/ybz21/Roami/internal/filelock"
)

// Writers shares one bounded append stream among all panes of a session.
type Writers struct {
	Dir string

	mu    sync.Mutex
	files map[string]*appendLog
}

type appendLog struct {
	mu   sync.Mutex
	root *os.Root
	name string
	file *os.File
	size int64
	max  int64
	refs int
}

type writer struct {
	log     *appendLog
	release func()
	once    sync.Once
}

var errLogReplaced = errors.New("terminal log changed")

func (s *Writers) Open(session string, maxBytes int64) (io.WriteCloser, error) {
	if session == "" || strings.ContainsAny(session, "/\\:\x00") || maxBytes <= 0 {
		return nil, fmt.Errorf("invalid terminal log name or size")
	}
	// A cleaner may have locked or unlinked the previous generation during open.
	deadline := time.Now().Add(250 * time.Millisecond)
	for {
		w, err := s.open(session, maxBytes)
		if time.Now().After(deadline) || !(errors.Is(err, filelock.ErrWouldBlock) || errors.Is(err, errLogReplaced)) {
			return w, err
		}
		time.Sleep(10 * time.Millisecond)
	}
}

func (s *Writers) open(session string, maxBytes int64) (io.WriteCloser, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if log := s.files[session]; log != nil {
		log.refs++
		return &writer{log: log, release: func() { s.release(session, log) }}, nil
	}
	if err := os.MkdirAll(s.Dir, 0700); err != nil {
		return nil, err
	}
	root, err := openLogDir(s.Dir)
	if err != nil {
		return nil, err
	}
	keepRoot := false
	defer func() {
		if !keepRoot {
			_ = root.Close()
		}
	}()
	name := session + ".log"
	if st, err := root.Lstat(name); err == nil && !st.Mode().IsRegular() {
		return nil, fmt.Errorf("terminal log is not a regular file: %s", name)
	} else if err != nil && !os.IsNotExist(err) {
		return nil, err
	}
	f, err := root.OpenFile(name, os.O_CREATE|os.O_RDWR|os.O_APPEND, 0600)
	if err != nil {
		return nil, err
	}
	// Keep the inode leased until the last pane has drained its output.
	if _, err := filelock.Lock(f, false, true); err != nil {
		f.Close()
		return nil, err
	}
	st, err := currentFile(root, name, f)
	if err != nil {
		f.Close()
		if os.IsNotExist(err) {
			err = errLogReplaced
		}
		return nil, err
	}
	log := &appendLog{root: root, name: name, file: f, size: st.Size(), max: maxBytes, refs: 1}
	keepRoot = true
	if s.files == nil {
		s.files = make(map[string]*appendLog)
	}
	s.files[session] = log
	return &writer{log: log, release: func() { s.release(session, log) }}, nil
}

func (s *Writers) release(session string, log *appendLog) {
	s.mu.Lock()
	defer s.mu.Unlock()
	log.refs--
	if log.refs == 0 {
		delete(s.files, session)
		_ = log.file.Close()
		_ = log.root.Close()
	}
}

func (w *writer) Close() error {
	w.once.Do(w.release)
	return nil
}

func (w *writer) Write(p []byte) (int, error) {
	log := w.log
	log.mu.Lock()
	defer log.mu.Unlock()
	written := 0
	for len(p) > 0 {
		chunkSize := min(int64(len(p)), max(0, log.max-log.size))
		write := log.file.Write
		if chunkSize == 0 {
			chunkSize = min(int64(len(p)), log.max)
			write = log.rotate
		}
		n, err := write(p[:chunkSize])
		written += n
		log.size += int64(n)
		if err != nil {
			return written, err
		}
		p = p[n:]
	}
	return written, nil
}

func (log *appendLog) rotate(data []byte) (int, error) {
	if _, err := currentFile(log.root, log.name, log.file); err != nil {
		return 0, err
	}
	dir := log.root.Name()
	dirInfo, err := log.root.Stat(".")
	if err != nil {
		return 0, err
	}
	if current, err := os.Lstat(dir); err != nil || !os.SameFile(current, dirInfo) {
		return 0, errLogReplaced
	}
	previous := log.name + ".1"
	if st, err := log.root.Lstat(previous); err == nil && !st.Mode().IsRegular() {
		return 0, fmt.Errorf("terminal log is not a regular file: %s", previous)
	} else if err != nil && !os.IsNotExist(err) {
		return 0, err
	}
	fresh, err := os.CreateTemp(dir, ".terminal-log-*")
	if err != nil {
		return 0, err
	}
	keep := false
	defer func() {
		if !keep {
			_ = fresh.Close()
			_ = os.Remove(fresh.Name())
		}
	}()
	// Hold both file leases during atomic replacement so a writer or cleaner cannot slip in.
	if _, err = filelock.Lock(fresh, false, true); err != nil {
		return 0, err
	}
	if _, err := fresh.Write(data); err != nil {
		return 0, err
	}
	path := filepath.Join(dir, log.name)
	archive := fresh.Name() + ".previous"
	defer os.Remove(archive)
	if err := log.stagePrevious(path, archive); err != nil {
		return 0, err
	}
	if err := os.Rename(archive, filepath.Join(dir, previous)); err != nil {
		return 0, err
	}
	if err := os.Rename(fresh.Name(), path); err != nil {
		return 0, err
	}
	_ = log.file.Close()
	log.file, log.size = fresh, 0
	keep = true
	return len(data), nil
}

func (log *appendLog) stagePrevious(path, archive string) error {
	if log.size <= log.max {
		if err := os.Link(path, archive); err == nil {
			return nil
		}
	}
	// When reopening an older oversized file, the rolling segment keeps its latest bytes.
	f, err := os.OpenFile(archive, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0600)
	if err != nil {
		return err
	}
	st, statErr := log.file.Stat()
	if statErr != nil {
		return errors.Join(statErr, f.Close())
	}
	length := min(log.max, log.size)
	_, err = io.CopyN(f, io.NewSectionReader(log.file, log.size-length, length), length)
	if err := errors.Join(err, f.Close()); err != nil {
		return err
	}
	return os.Chtimes(archive, st.ModTime(), st.ModTime())
}

func openLogDir(dir string) (*os.Root, error) {
	st, err := os.Lstat(dir)
	if err != nil {
		return nil, err
	}
	if !st.IsDir() {
		return nil, fmt.Errorf("terminal log directory is not a directory: %s", dir)
	}
	root, err := os.OpenRoot(dir)
	if err != nil {
		return nil, err
	}
	current, err := root.Stat(".")
	if err != nil || !os.SameFile(st, current) {
		root.Close()
		return nil, fmt.Errorf("terminal log directory changed: %s", filepath.Base(dir))
	}
	return root, nil
}

func currentFile(root *os.Root, name string, f *os.File) (os.FileInfo, error) {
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
