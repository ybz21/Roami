// Package journal persists execution records and provides file locks.
package journal

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"time"

	"github.com/ybz21/Roami/internal/filelock"
)

func Lock(path string) (func(), error) {
	return LockContext(context.Background(), path)
}

func LockContext(ctx context.Context, path string) (func(), error) {
	f, err := os.OpenFile(path, os.O_CREATE|os.O_RDWR, 0600)
	if err != nil {
		return nil, err
	}
	unlock, err := LockFile(ctx, f, false)
	if err != nil {
		f.Close()
		return nil, err
	}
	return func() { _ = unlock(); _ = f.Close() }, nil
}

func LockFile(ctx context.Context, file *os.File, shared bool) (func() error, error) {
	limit := 5 * time.Second
	if configured, err := time.ParseDuration(os.Getenv("ROAMI_EXECUTION_LOCK_TIMEOUT")); err == nil && configured > 0 && configured <= time.Minute {
		limit = configured
	}
	ctx, cancel := context.WithTimeout(ctx, limit)
	defer cancel()
	return filelock.LockContext(ctx, file, shared)
}

func Write(path string, value any) error {
	data, err := json.Marshal(value)
	if err != nil {
		return err
	}
	f, err := os.CreateTemp(filepath.Dir(path), ".receipt-")
	if err != nil {
		return err
	}
	defer os.Remove(f.Name())
	if err = f.Chmod(0600); err == nil {
		_, err = f.Write(data)
	}
	if err == nil {
		err = f.Sync()
	}
	closeErr := f.Close()
	if err == nil {
		err = closeErr
	}
	if err != nil {
		return err
	}
	if err = os.Rename(f.Name(), path); err != nil {
		return err
	}
	d, err := os.Open(filepath.Dir(path))
	if err != nil {
		return err
	}
	defer d.Close()
	return d.Sync()
}

func Read(path string, value any) error {
	data, err := os.ReadFile(path)
	if err != nil {
		return err
	}
	return json.Unmarshal(data, value)
}
