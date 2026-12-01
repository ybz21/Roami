//go:build linux

package agentstartup

import (
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"strconv"
	"testing"
	"time"

	"github.com/ybz21/Roami/internal/terminal"
)

func TestAntigravityObserverFollowsActualParent(t *testing.T) {
	want, err := (terminal.UnixBackend{}).ProcessIdentity(os.Getppid())
	if err != nil {
		t.Fatal(err)
	}
	procDir := filepath.Join("/proc", strconv.Itoa(os.Getpid()))
	if got := antigravityObserver(procDir); got != want {
		t.Fatalf("observer %q, want %q", got, want)
	}
	detached := t.TempDir()
	if err := os.WriteFile(filepath.Join(detached, "stat"), []byte("99 (agy) S 1"), 0600); err != nil {
		t.Fatal(err)
	}
	if got := antigravityObserver(detached); got != "" {
		t.Fatalf("detached child still has observer %q", got)
	}
}

func TestOpenAntigravityTranscriptRejectsUnsafePaths(t *testing.T) {
	binding := AntigravityConversation{Home: t.TempDir(), ID: "88a9e8ea-c52c-4a89-82c2-66ab5c93acdb"}
	if err := os.Chmod(binding.Home, 0700); err != nil {
		t.Fatal(err)
	}
	dir := filepath.Join(binding.Home, ".gemini", "antigravity-cli", "brain", binding.ID, ".system_generated")
	logs := filepath.Join(dir, "logs")
	if err := os.MkdirAll(logs, 0700); err != nil {
		t.Fatal(err)
	}
	transcript := filepath.Join(logs, "transcript.jsonl")
	if err := os.WriteFile(transcript, []byte("{}\n"), 0644); err != nil {
		t.Fatal(err)
	}
	gemini := filepath.Join(binding.Home, ".gemini")
	if err := os.Chmod(gemini, 0775); err != nil {
		t.Fatal(err)
	}
	if file, err := OpenAntigravityTranscript(binding); !errors.Is(err, fs.ErrPermission) {
		if file != nil {
			_ = file.Close()
		}
		t.Fatalf("group-writable .gemini: got %v, want permission error", err)
	}
	if err := os.Chmod(gemini, 0755); err != nil {
		t.Fatal(err)
	}
	file, err := OpenAntigravityTranscript(binding)
	if err != nil {
		t.Fatal(err)
	}
	_ = file.Close()
	const replacement = "replacement.jsonl"
	before, err := os.Stat(transcript)
	if err != nil {
		t.Fatal(err)
	}
	newPath := filepath.Join(logs, replacement)
	if err := os.WriteFile(newPath, []byte("[]\n"), 0644); err != nil {
		t.Fatal(err)
	}
	if err := os.Chtimes(newPath, time.Now(), before.ModTime()); err != nil {
		t.Fatal(err)
	}
	if err := os.Rename(newPath, transcript); err != nil {
		t.Fatal(err)
	}
	newFile, err := OpenAntigravityTranscript(binding)
	if err != nil {
		t.Fatal(err)
	}
	_ = newFile.Close()
	if newFile.Inode == file.Inode && newFile.Device == file.Device {
		t.Fatal("atomic replacement reused old file identity")
	}
	reject := func() {
		t.Helper()
		if file, err := OpenAntigravityTranscript(binding); err == nil {
			_ = file.Close()
			t.Fatal("opened an unsafe transcript")
		}
	}
	if err := os.Chmod(transcript, 0664); err != nil {
		t.Fatal(err)
	}
	reject()
	if err := os.Chmod(transcript, 0644); err != nil {
		t.Fatal(err)
	}
	if err := os.Link(transcript, newPath); err != nil {
		t.Fatal(err)
	}
	reject()
	if err := os.Remove(newPath); err != nil {
		t.Fatal(err)
	}
	if err := os.Chmod(logs, 0770); err != nil {
		t.Fatal(err)
	}
	reject()
	if err := os.Chmod(logs, 0700); err != nil {
		t.Fatal(err)
	}
	other := filepath.Join(dir, "other")
	if err := os.Rename(logs, other); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(other, logs); err != nil {
		t.Fatal(err)
	}
	reject()
	if err := os.Remove(logs); err != nil {
		t.Fatal(err)
	}
	if err := os.Mkdir(logs, 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(filepath.Join(other, "transcript.jsonl"), transcript); err != nil {
		t.Fatal(err)
	}
	reject()
}
