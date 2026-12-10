package mcode

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"net/url"
	"os"
	"path/filepath"
)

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

func withDB(home string, read func(context.Context, *sql.DB) error) error {
	return withStore(home, func(ctx context.Context, db *sql.DB, _ *os.Root) error { return read(ctx, db) })
}

func withStore(home string, read func(context.Context, *sql.DB, *os.Root) error) error {
	ctx, cancel := context.WithTimeout(context.Background(), readTimeout)
	defer cancel()
	root, err := openHome(home)
	if err != nil {
		return err
	}
	defer root.Close()
	source, err := storeDirectory(root, filepath.Dir(databasePath))
	if err != nil {
		return err
	}
	defer source.Close()
	files, err := openStoreFiles(source)
	if err != nil {
		return err
	}
	defer files.close()
	temp, err := os.MkdirTemp("", "roami-mcode-store-")
	if err != nil {
		return err
	}
	defer os.RemoveAll(temp)
	path := filepath.Join(temp, filepath.Base(databasePath))
	if err := files.copy(ctx, path); err != nil {
		return err
	}
	if !files.unchanged(source) {
		return fmt.Errorf("MCode store changed during snapshot: %w", os.ErrPermission)
	}
	// Rebuild the WAL index locally. SQLite only opens paths inside the private snapshot.
	u := url.URL{Scheme: "file", Path: path, RawQuery: "mode=ro&_pragma=query_only(ON)&_pragma=trusted_schema(OFF)&_pragma=busy_timeout(150)"}
	db, err := sql.Open("sqlite", u.String())
	if err != nil {
		return err
	}
	defer db.Close()
	db.SetMaxOpenConns(1)
	if err := read(ctx, db, root); err != nil {
		return err
	}
	latest, err := openHome(home)
	if err != nil {
		return err
	}
	defer latest.Close()
	directory, err := storeDirectory(latest, filepath.Dir(databasePath))
	if err != nil {
		return err
	}
	defer directory.Close()
	original, err := source.Stat(".")
	current, latestErr := directory.Stat(".")
	if err != nil || latestErr != nil || !os.SameFile(original, current) || !files.unchanged(directory) {
		return fmt.Errorf("MCode store changed during query: %w", os.ErrPermission)
	}
	return ctx.Err()
}
