package terminallog

import (
	"errors"
	"fmt"
	"io"
	"os"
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
	root *logDirectory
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
	release, err := root.guard(false)
	if err != nil {
		return nil, err
	}
	defer release()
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

func (log *appendLog) rotate(data []byte) (n int, err error) {
	release, err := log.root.guard(false)
	if err != nil {
		return 0, err
	}
	defer release()
	current, err := currentFile(log.root, log.name, log.file)
	if err != nil {
		return 0, err
	}
	previous := log.name + ".1"
	prior, err := log.root.Lstat(previous)
	if err == nil && !prior.Mode().IsRegular() {
		return 0, fmt.Errorf("terminal log is not a regular file: %s", previous)
	} else if err != nil && !os.IsNotExist(err) {
		return 0, err
	}
	stage, err := log.root.stage()
	if err != nil {
		return 0, err
	}
	defer stage.close()

	const next, copied = "next", "previous-tail"
	fresh, err := stage.OpenFile(next, os.O_RDWR|os.O_CREATE|os.O_EXCL, 0600)
	if err != nil {
		return 0, err
	}
	defer func() {
		if n == 0 {
			_ = fresh.Close()
			_ = stage.Remove(next)
		}
	}()
	if _, err = filelock.Lock(fresh, false, true); err != nil {
		return 0, err
	}
	if _, err = fresh.Write(data); err != nil {
		return 0, err
	}

	archive := log.name
	if current.Size() > log.max {
		archive = copied
		defer stage.Remove(copied)
		if err = log.copyTail(stage, archive, current); err != nil {
			return 0, err
		}
	}
	defer func() {
		if err != nil {
			err = errors.Join(err, stage.restore(log.name), stage.restore(previous))
		}
	}()
	if err = stage.take(log.name, current); err != nil {
		return 0, err
	}
	if prior != nil {
		if err = stage.take(previous, prior); err != nil {
			return 0, err
		}
	}
	if err = stage.publish(archive, previous); err != nil {
		return 0, err
	}
	if err = stage.publish(next, log.name); err != nil {
		return 0, err
	}

	_ = log.file.Close()
	log.file, log.size = fresh, 0
	stage.discard(previous)
	if archive == copied {
		stage.discard(log.name)
	}
	return len(data), nil
}

func (log *appendLog) copyTail(stage *stagedLogs, name string, current os.FileInfo) error {
	f, err := stage.OpenFile(name, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0600)
	if err != nil {
		return err
	}
	_, err = io.CopyN(f, io.NewSectionReader(log.file, current.Size()-log.max, log.max), log.max)
	if err == nil {
		err = setFileTimes(f, current.ModTime())
	}
	return errors.Join(err, f.Close())
}
