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
	if !pruneSupported {
		return 0, nil
	}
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

	var removed int
	var firstErr error
	for _, name := range candidates {
		if err := ctx.Err(); err != nil {
			return removed, err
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

func pruneFile(ctx context.Context, root *logDirectory, name string, scanned os.FileInfo, cutoff time.Time, lookup LookupLifetime) (removed bool, err error) {
	life, err := lookup(ctx, logSession(name))
	if err != nil || life.Ended.IsZero() || life.Ended.After(cutoff) {
		return false, err
	}
	release, err := root.guard(false)
	if err != nil {
		return false, err
	}
	defer release()
	entry, err := root.Lstat(name)
	if err != nil || !entry.Mode().IsRegular() || !sameLogContents(scanned, entry) {
		return false, err
	}
	f, err := openForPrune(root, name)
	if err != nil {
		return false, err
	}
	defer f.Close()
	if available, err := lockPruneFile(f); err != nil || !available {
		return false, err
	}
	otherName, archived := strings.CutSuffix(name, ".1")
	if !archived {
		otherName = name + ".1"
	}
	other, err := root.Lstat(otherName)
	if err != nil && !os.IsNotExist(err) {
		return false, err
	}
	if other != nil && !other.Mode().IsRegular() {
		return false, nil
	}
	var companion *os.File
	if other != nil && !os.SameFile(other, entry) {
		companion, err = openForPrune(root, otherName)
		if err != nil {
			return false, err
		}
		defer companion.Close()
		if available, err := lockPruneFile(companion); err != nil || !available {
			return false, err
		}
		if st, err := currentFile(root, otherName, companion); err != nil || !os.SameFile(other, st) {
			return false, err
		}
	}
	st, err := currentFile(root, name, f)
	if err != nil {
		return false, err
	}
	// The ledger stores whole seconds; reject bytes that could belong to another run.
	mod := st.ModTime()
	if !sameLogContents(scanned, st) || mod.After(cutoff) || mod.Before(life.Created) || !mod.Before(life.Ended.Add(time.Second)) {
		return false, nil
	}
	return removePrunedLog(ctx, root, name, st, f, otherName, other, companion)
}

func removePrunedLog(ctx context.Context, root *logDirectory, name string, expected os.FileInfo, f *os.File, otherName string, other os.FileInfo, companion *os.File) (removed bool, err error) {
	stage, err := root.stage()
	if err != nil {
		return false, err
	}
	defer stage.close()
	defer func() {
		if !removed {
			err = errors.Join(err, stage.restore(name))
		}
		if other != nil {
			err = errors.Join(err, stage.restore(otherName))
		}
	}()
	if err := stage.take(name, expected); err != nil {
		return false, err
	}
	links := 1
	if other != nil {
		if err := stage.take(otherName, other); err != nil {
			return false, err
		}
		if companion == nil {
			links++
		}
	}
	actual, err := f.Stat()
	if err != nil || !sameLogContents(expected, actual) || !pruneLinksMatch(actual, links) {
		return false, err
	}
	if companion != nil {
		actual, err := companion.Stat()
		if err != nil || !sameLogContents(other, actual) || !pruneLinksMatch(actual, 1) {
			return false, err
		}
		if available, err := acquirePruneLease(companion); err != nil || !available {
			return false, err
		}
		defer releasePruneLease(companion)
	}
	if available, err := acquirePruneLease(f); err != nil || !available {
		return false, err
	}
	defer releasePruneLease(f)
	if ctx.Err() != nil || !pruneLeaseIntact(f) || (companion != nil && !pruneLeaseIntact(companion)) {
		return false, ctx.Err()
	}
	err = stage.Remove(name)
	return err == nil, err
}

func lockPruneFile(f *os.File) (bool, error) {
	_, err := filelock.Lock(f, false, true)
	if errors.Is(err, filelock.ErrWouldBlock) {
		return false, nil
	}
	return err == nil, err
}
