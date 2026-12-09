package mcode

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"syscall"

	"github.com/ybz21/Roami/internal/fsguard"
)

func openDirectory(parent *os.Root, part string, ancestor bool) (*os.Root, error) {
	info, err := parent.Lstat(part)
	if err != nil {
		return nil, err
	}
	stat, ok := info.Sys().(*syscall.Stat_t)
	// System sticky directories can contain a private profile without letting another user replace it.
	systemSticky := ancestor && ok && stat.Uid == 0 && info.Mode()&os.ModeSticky != 0
	if !info.IsDir() || !ok || (!ancestor || stat.Uid != 0) && !fsguard.OwnedByCurrentUser(info) ||
		info.Mode().Perm()&0022 != 0 && !systemSticky {
		return nil, fmt.Errorf("unsafe MCode directory %q: %w", part, os.ErrPermission)
	}
	next, err := parent.OpenRoot(part)
	if err != nil {
		return nil, err
	}
	opened, err := next.Stat(".")
	if err != nil || !os.SameFile(info, opened) || opened.Mode() != info.Mode() {
		next.Close()
		return nil, fmt.Errorf("MCode directory changed opening %q: %w", part, os.ErrPermission)
	}
	return next, nil
}

func openHome(home string) (*os.Root, error) {
	if !filepath.IsAbs(home) || filepath.Clean(home) != home || home == "/" {
		return nil, os.ErrInvalid
	}
	root, err := os.OpenRoot("/")
	if err != nil {
		return nil, err
	}
	parts := strings.Split(strings.TrimPrefix(home, "/"), "/")
	for i, part := range parts {
		next, err := openDirectory(root, part, i < len(parts)-1)
		root.Close()
		if err != nil {
			return nil, err
		}
		root = next
	}
	return root, nil
}

func storeDirectory(root *os.Root, name string) (*os.Root, error) {
	base, err := root.OpenRoot(".")
	if err != nil {
		return nil, err
	}
	for _, component := range strings.Split(name, string(filepath.Separator)) {
		next, err := openDirectory(base, component, false)
		base.Close()
		if err != nil {
			return nil, err
		}
		base = next
	}
	return base, nil
}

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
