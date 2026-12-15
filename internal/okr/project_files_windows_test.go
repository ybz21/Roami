package okr

import (
	"errors"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"testing"
)

func TestWindowsProjectFileOperationsStayInOpenedDirectory(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	root, err := os.OpenRoot(dir)
	if err != nil {
		t.Fatal(err)
	}
	defer root.Close()
	if err := os.WriteFile(filepath.Join(dir, "first"), []byte("project text"), 0600); err != nil {
		t.Fatal(err)
	}
	if err := linkInDir(root, "first", "linked"); err != nil {
		t.Fatal(err)
	}
	if err := linkInDir(root, "first", "linked"); !errors.Is(err, fs.ErrExist) {
		t.Fatal(err)
	}
	if err := renameInDir(root, "linked", "renamed"); err != nil {
		t.Fatal(err)
	}
	f, err := openNoFollowRead(root, "renamed")
	if err != nil {
		t.Fatal(err)
	}
	got, err := io.ReadAll(f)
	f.Close()
	if err != nil || string(got) != "project text" {
		t.Fatal(string(got), err)
	}
	if err := renameInDir(root, "renamed", "../outside"); !errors.Is(err, ErrInvalid) {
		t.Fatal(err)
	}
	if err := linkInDir(root, "first", "renamed:stream"); !errors.Is(err, ErrInvalid) {
		t.Fatal(err)
	}
	if err := os.Symlink("first", filepath.Join(dir, "alias")); err == nil {
		if f, err := openNoFollowRead(root, "alias"); err == nil {
			f.Close()
			t.Fatal("opened a reparse point")
		}
	}
}
