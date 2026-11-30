package terminallog

import (
	"context"
	"errors"
	"io/fs"
	"os"
	"strings"
	"time"

	"github.com/ybz21/Roami/internal/filelock"
	"github.com/ybz21/Roami/internal/id"
)

type Lifetime struct {
	Created time.Time
	Ended   time.Time
}

// LookupLifetime returns a zero Lifetime when the log's session is protected or uncertain.
type LookupLifetime func(context.Context, string) (Lifetime, error)

// Run scans immediately and then on each tick until ctx is canceled.
func Run(ctx context.Context, ticks <-chan time.Time, sweep func(context.Context)) {
	if ctx.Err() != nil {
		return
	}
	sweep(ctx)
	for {
		select {
		case <-ctx.Done():
			return
		case _, ok := <-ticks:
			if !ok || ctx.Err() != nil {
				return
			}
			sweep(ctx)
		}
	}
}

// Prune removes expired logs only when both the metadata and the file agree.
func Prune(ctx context.Context, dir string, cutoff time.Time, lookup LookupLifetime) (int, error) {
	root, err := openLogDir(dir)
	if os.IsNotExist(err) {
		return 0, nil
	}
	if err != nil {
		return 0, err
	}
	defer root.Close()
	entries, err := fs.ReadDir(root.FS(), ".")
	if err != nil {
		return 0, err
	}
	known := make(map[string]os.FileInfo)
	var candidates []string
	for _, entry := range entries {
		session := logSession(entry.Name())
		if session == "" || !entry.Type().IsRegular() {
			continue
		}
		st, err := entry.Info()
		if err != nil || !st.Mode().IsRegular() {
			continue
		}
		known[entry.Name()] = st
		if !st.ModTime().After(cutoff) {
			candidates = append(candidates, entry.Name())
		}
	}
	if len(candidates) == 0 {
		return 0, nil
	}

	// Before advisory locks existed, tmux used a detached cat and native panes held separate fds.
	inUse, err := openLogSessions(ctx, dir, known)
	if err != nil {
		return 0, err
	}

	var removed int
	var firstErr error
	for _, name := range candidates {
		if err := ctx.Err(); err != nil {
			return removed, err
		}
		session := logSession(name)
		if inUse[session] {
			continue
		}
		ok, err := pruneFile(ctx, root, name, known[name], cutoff, lookup)
		if ok {
			removed++
		}
		if err != nil && !os.IsNotExist(err) && firstErr == nil {
			firstErr = err
		}
	}
	return removed, firstErr
}

func logSession(name string) string {
	session, ok := strings.CutSuffix(strings.TrimSuffix(name, ".1"), ".log")
	if ok && id.Valid(session) {
		return session
	}
	return ""
}

func pruneFile(ctx context.Context, root *os.Root, name string, scanned os.FileInfo, cutoff time.Time, lookup LookupLifetime) (bool, error) {
	entry, err := root.Lstat(name)
	if err != nil || !entry.Mode().IsRegular() || !os.SameFile(scanned, entry) {
		return false, err
	}
	f, err := root.Open(name)
	if err != nil {
		return false, err
	}
	defer f.Close()
	if _, err = filelock.Lock(f, false, true); errors.Is(err, filelock.ErrWouldBlock) {
		return false, nil
	} else if err != nil {
		return false, err
	}
	if base, rotated := strings.CutSuffix(name, ".1"); rotated {
		primaryInfo, err := root.Lstat(base)
		if err != nil && !os.IsNotExist(err) {
			return false, err
		}
		if err == nil && !primaryInfo.Mode().IsRegular() {
			return false, nil
		}
		if err == nil && !os.SameFile(primaryInfo, entry) {
			primary, err := root.Open(base)
			if err != nil {
				return false, err
			}
			defer primary.Close()
			if _, err = filelock.Lock(primary, false, true); errors.Is(err, filelock.ErrWouldBlock) {
				return false, nil
			} else if err != nil {
				return false, err
			}
			if _, err := currentFile(root, base, primary); err != nil {
				return false, err
			}
		}
	}
	life, err := lookup(ctx, logSession(name))
	if err != nil || life.Ended.IsZero() || life.Ended.After(cutoff) {
		return false, err
	}
	st, err := currentFile(root, name, f)
	if err != nil {
		return false, err
	}
	// The ledger stores whole seconds; reject bytes that could belong to another run.
	mod := st.ModTime()
	if !os.SameFile(scanned, st) || mod.After(cutoff) || mod.Before(life.Created) || !mod.Before(life.Ended.Add(time.Second)) {
		return false, nil
	}
	if err := ctx.Err(); err != nil {
		return false, err
	}
	err = root.Remove(name)
	return err == nil, err
}
