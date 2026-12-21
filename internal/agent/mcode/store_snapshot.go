package mcode

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"net/url"
	"os"
	"path/filepath"
	"time"
)

// ErrStoreChanged signals that a concurrent MCode WAL write modified the store while snapshotting.
var ErrStoreChanged = fmt.Errorf("MCode store changed during snapshot: %w", os.ErrPermission)

const snapshotCopyRetries = 3

var storeSuffixes = [...]string{"", "-wal", "-shm", "-journal"}

type storeFile struct {
	file *os.File
	info os.FileInfo
}

type storeFiles map[string]storeFile

func (files storeFiles) close() {
	for _, file := range files {
		file.file.Close()
	}
}

func openStoreFiles(root *os.Root) (storeFiles, error) {
	files := storeFiles{}
	var bytes int64
	for _, suffix := range storeSuffixes {
		f, err := openPrivate(root, filepath.Base(databasePath)+suffix)
		if suffix != "" && errors.Is(err, os.ErrNotExist) {
			continue
		}
		if err != nil {
			files.close()
			return nil, err
		}
		info, err := f.Stat()
		if err != nil || !privateFile(info) || info.Size() > maxStoreSize-bytes || suffix == "-journal" && info.Size() != 0 {
			f.Close()
			files.close()
			return nil, os.ErrInvalid
		}
		files[suffix] = storeFile{f, info}
		bytes += info.Size()
	}
	return files, nil
}

func (files storeFiles) unchanged(root *os.Root) bool {
	for _, suffix := range storeSuffixes {
		original, found := files[suffix]
		info, err := root.Lstat(filepath.Base(databasePath) + suffix)
		if !found && errors.Is(err, os.ErrNotExist) {
			continue
		}
		if !found || err != nil || !privateFile(info) || !os.SameFile(original.info, info) ||
			suffix != "-shm" && (info.Size() != original.info.Size() || !info.ModTime().Equal(original.info.ModTime())) {
			return false
		}
	}
	return true
}

func (files storeFiles) copy(ctx context.Context, dest string) error {
	buffer := make([]byte, 128<<10)
	for _, suffix := range []string{"", "-wal"} {
		source, found := files[suffix]
		if !found {
			continue
		}
		out, err := os.OpenFile(dest+suffix, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0600)
		if err != nil {
			return err
		}
		for offset := int64(0); offset < source.info.Size() && err == nil; {
			err = ctx.Err()
			if err != nil {
				break
			}
			var n int
			n, err = source.file.ReadAt(buffer[:min(int64(len(buffer)), source.info.Size()-offset)], offset)
			if err == nil {
				_, err = out.Write(buffer[:n])
				offset += int64(n)
			}
		}
		if err = errors.Join(err, out.Close()); err != nil {
			return err
		}
	}
	return nil
}

// StoreSnapshot holds a verified private read-only copy of an MCode SQLite store
// so multi-query callers (e.g. SessionAgents, MCodeTranscript) copy the store once.
type StoreSnapshot struct {
	home   string
	ctx    context.Context
	cancel context.CancelFunc
	root   *os.Root
	source *os.Root
	files  storeFiles
	temp   string
	db     *sql.DB
}

func (s *StoreSnapshot) Close() error {
	if s == nil {
		return nil
	}
	var err error
	if s.db != nil {
		err = errors.Join(err, s.db.Close())
	}
	if s.files != nil {
		s.files.close()
	}
	if s.source != nil {
		err = errors.Join(err, s.source.Close())
	}
	if s.root != nil {
		err = errors.Join(err, s.root.Close())
	}
	if s.temp != "" {
		err = errors.Join(err, os.RemoveAll(s.temp))
	}
	if s.cancel != nil {
		s.cancel()
	}
	return err
}

func (s *StoreSnapshot) Verify() error {
	latest, err := openHome(s.home)
	if err != nil {
		return err
	}
	defer latest.Close()
	directory, err := storeDirectory(latest, filepath.Dir(databasePath))
	if err != nil {
		return err
	}
	defer directory.Close()
	original, err := s.source.Stat(".")
	current, latestErr := directory.Stat(".")
	if err != nil || latestErr != nil || !os.SameFile(original, current) {
		return fmt.Errorf("MCode store changed during query: %w", os.ErrPermission)
	}
	if !s.files.unchanged(directory) {
		return ErrStoreChanged
	}
	return s.ctx.Err()
}

func (s *StoreSnapshot) Lookup(id string) (Session, error) {
	if !ValidConversationID(id) {
		return Session{}, os.ErrInvalid
	}
	return lookup(s.ctx, s.db, id)
}

func (s *StoreSnapshot) Display(id string, offset, before int64, limit int) ([]DisplayMessage, bool, error) {
	return displayRows(s.ctx, s.db, id, offset, before, limit)
}

func (s *StoreSnapshot) DiscoverID(pid int, directory string, started time.Time) (string, error) {
	return discoverIDInDB(s.ctx, s.db, pid, directory, started)
}

func (files storeFiles) sameBaseFile(root *os.Root) bool {
	original, found := files[""]
	if !found {
		return false
	}
	info, err := root.Lstat(filepath.Base(databasePath))
	return err == nil && privateFile(info) && os.SameFile(original.info, info)
}

func OpenSnapshot(home string) (*StoreSnapshot, error) {
	ctx, cancel := context.WithTimeout(context.Background(), readTimeout)
	for attempt := 0; attempt < snapshotCopyRetries; attempt++ {
		snap, retryable, err := openSnapshotOnce(ctx, cancel, home)
		if err == nil {
			return snap, nil
		}
		if !retryable || attempt == snapshotCopyRetries-1 || ctx.Err() != nil {
			cancel()
			return nil, err
		}
		select {
		case <-ctx.Done():
			cancel()
			return nil, ctx.Err()
		case <-time.After(25 * time.Millisecond):
		}
	}
	cancel()
	return nil, ErrStoreChanged
}

func openSnapshotOnce(ctx context.Context, cancel context.CancelFunc, home string) (*StoreSnapshot, bool, error) {
	root, err := openHome(home)
	if err != nil {
		return nil, false, err
	}
	source, err := storeDirectory(root, filepath.Dir(databasePath))
	if err != nil {
		root.Close()
		return nil, false, err
	}
	files, err := openStoreFiles(source)
	if err != nil {
		source.Close()
		root.Close()
		return nil, false, err
	}
	temp, err := os.MkdirTemp("", "roami-mcode-store-")
	if err != nil {
		files.close()
		source.Close()
		root.Close()
		return nil, false, err
	}
	path := filepath.Join(temp, filepath.Base(databasePath))
	if err := files.copy(ctx, path); err != nil {
		os.RemoveAll(temp)
		files.close()
		source.Close()
		root.Close()
		return nil, false, err
	}
	if !files.unchanged(source) {
		retryable := files.sameBaseFile(source)
		os.RemoveAll(temp)
		files.close()
		source.Close()
		root.Close()
		return nil, retryable, ErrStoreChanged
	}
	// Rebuild the WAL index locally. SQLite only opens paths inside the private snapshot.
	u := url.URL{Scheme: "file", Path: path, RawQuery: "mode=ro&_pragma=query_only(ON)&_pragma=trusted_schema(OFF)&_pragma=busy_timeout(150)"}
	db, err := sql.Open("sqlite", u.String())
	if err != nil {
		os.RemoveAll(temp)
		files.close()
		source.Close()
		root.Close()
		return nil, false, err
	}
	db.SetMaxOpenConns(1)
	return &StoreSnapshot{
		home:   home,
		ctx:    ctx,
		cancel: cancel,
		root:   root,
		source: source,
		files:  files,
		temp:   temp,
		db:     db,
	}, false, nil
}

func withDB(home string, read func(context.Context, *sql.DB) error) error {
	return withStore(home, func(ctx context.Context, db *sql.DB, _ *os.Root) error { return read(ctx, db) })
}

func withStore(home string, read func(context.Context, *sql.DB, *os.Root) error) error {
	snap, err := OpenSnapshot(home)
	if err != nil {
		return err
	}
	defer snap.Close()
	if err := read(snap.ctx, snap.db, snap.root); err != nil {
		return err
	}
	return snap.Verify()
}
