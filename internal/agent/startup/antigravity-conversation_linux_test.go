//go:build linux

package agentstartup

import (
	"context"
	"encoding/json"
	"errors"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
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

func TestOpenAntigravityTranscriptInProviderHomeEnforcesStrictWalk(t *testing.T) {
	const convID = "88a9e8ea-c52c-4a89-82c2-66ab5c93acdb"
	userHome := t.TempDir()
	if err := os.Chmod(userHome, 0700); err != nil {
		t.Fatal(err)
	}
	providerHome := filepath.Join(userHome, ".gemini", "antigravity-cli")
	logs := filepath.Join(providerHome, "brain", convID, ".system_generated", "logs")
	if err := os.MkdirAll(logs, 0700); err != nil {
		t.Fatal(err)
	}
	transcript := filepath.Join(logs, "transcript.jsonl")
	if err := os.WriteFile(transcript, []byte("{}\n"), 0600); err != nil {
		t.Fatal(err)
	}

	f, err := OpenAntigravityTranscriptInProviderHome(providerHome, convID)
	if err != nil {
		t.Fatalf("valid ProviderHome rejected: %v", err)
	}
	_ = f.Close()

	// Symlinked ProviderHome must be rejected.
	linkHome := filepath.Join(t.TempDir(), "linked-provider")
	if err := os.Symlink(providerHome, linkHome); err != nil {
		t.Fatal(err)
	}
	if bad, err := OpenAntigravityTranscriptInProviderHome(linkHome, convID); err == nil {
		_ = bad.Close()
		t.Fatal("symlinked ProviderHome accepted")
	}

	// Group-writable transcript (0664, 0620) must be rejected.
	for _, perm := range []os.FileMode{0664, 0620} {
		if err := os.Chmod(transcript, perm); err != nil {
			t.Fatal(err)
		}
		if bad, err := OpenAntigravityTranscriptInProviderHome(providerHome, convID); err == nil {
			_ = bad.Close()
			t.Fatalf("group-writable transcript (%#o) accepted", perm)
		}
	}
	if err := os.Chmod(transcript, 0600); err != nil {
		t.Fatal(err)
	}

	// Group-writable parent directory (.gemini) must be rejected.
	geminiDir := filepath.Join(userHome, ".gemini")
	if err := os.Chmod(geminiDir, 0775); err != nil {
		t.Fatal(err)
	}
	if bad, err := OpenAntigravityTranscriptInProviderHome(providerHome, convID); err == nil {
		_ = bad.Close()
		t.Fatal("group-writable .gemini dir accepted")
	}
	if err := os.Chmod(geminiDir, 0700); err != nil {
		t.Fatal(err)
	}

	// Hardlink (Nlink > 1) must be rejected.
	hardlink := filepath.Join(logs, "hardlink.jsonl")
	if err := os.Link(transcript, hardlink); err != nil {
		t.Fatal(err)
	}
	if bad, err := OpenAntigravityTranscriptInProviderHome(providerHome, convID); err == nil {
		_ = bad.Close()
		t.Fatal("hardlinked transcript accepted")
	}
}

func TestOpenAntigravityConversationLogRealFIFOContract(t *testing.T) {
	const (
		convID    = "88a9e8ea-c52c-4a89-82c2-66ab5c93acdb"
		attemptID = "0123456789abcdef0123456789abcdef"
	)
	binDir := t.TempDir()
	srcPath := filepath.Join(binDir, "main.go")
	src := `package main

import (
	"fmt"
	"io"
	"os"
)

func main() {
	args := os.Args[1:]
	if len(args) == 1 && args[0] == "--version" {
		fmt.Fprintln(os.Stdout, "1.5.27")
		return
	}
	if len(args) == 1 && args[0] == "--help" {
		fmt.Fprintln(os.Stderr, "Usage: agy [--log-file <path>]")
		return
	}
	if len(args) >= 2 && args[0] == "--log-file" {
		f, err := os.OpenFile(args[1], os.O_WRONLY, 0)
		if err != nil {
			fmt.Fprintln(os.Stderr, err)
			os.Exit(2)
		}
		convID := os.Getenv("ROAMI_TEST_AGY_CONV_ID")
		fmt.Fprintf(f, "I1209 10:00:00.000000 12345 conversation_manager.go:100] Streaming conversation %s\n", convID)
		fmt.Fprintf(f, "I1209 10:00:00.001000 12345 server.go:200] Starting conversation update stream for %s\n", convID)
		_, _ = io.Copy(io.Discard, os.Stdin)
		_ = f.Close()
		return
	}
	os.Exit(2)
}
`
	if err := os.WriteFile(srcPath, []byte(src), 0600); err != nil {
		t.Fatal(err)
	}
	agyBin := filepath.Join(binDir, "agy")
	build := exec.Command("go", "build", "-o", agyBin, srcPath)
	if out, err := build.CombinedOutput(); err != nil {
		t.Fatalf("build helper agy ELF binary: %v\n%s", err, out)
	}

	userHome := t.TempDir()
	if err := os.Chmod(userHome, 0700); err != nil {
		t.Fatal(err)
	}
	t.Setenv("HOME", userHome)
	t.Setenv("ROAMI_TEST_AGY_CONV_ID", convID)

	lockDir := t.TempDir()
	agyDir := filepath.Join(lockDir, "antigravity")
	if err := os.MkdirAll(agyDir, 0700); err != nil {
		t.Fatal(err)
	}
	stem := filepath.Join(agyDir, attemptID)
	wantFIFO := stem + antigravityLogSuffix
	wantBinding := stem + antigravityBindingSuffix

	log := openAntigravityConversationLog(context.Background(), stem, agyBin, []string{"--yolo"})
	if log == nil {
		t.Fatal("openAntigravityConversationLog returned nil for valid ELF binary")
	}
	started := false
	defer func() {
		log.close(started)
	}()

	// Verify real FIFO creation, ModeNamedPipe file type, and strict 0600 permissions.
	fifoInfo, err := os.Lstat(wantFIFO)
	if err != nil {
		t.Fatalf("FIFO missing at %s: %v", wantFIFO, err)
	}
	if fifoInfo.Mode()&os.ModeNamedPipe == 0 {
		t.Fatalf("expected ModeNamedPipe at %s, got mode %v", wantFIFO, fifoInfo.Mode())
	}
	if fifoInfo.Mode().Perm() != 0600 {
		t.Fatalf("expected 0600 FIFO permissions, got %#o", fifoInfo.Mode().Perm())
	}

	// Verify --log-file wiring points directly to the created FIFO.
	gotArgs := log.args([]string{"--yolo"})
	wantArgs := []string{"--log-file", wantFIFO, "--yolo"}
	if !slices.Equal(gotArgs, wantArgs) {
		t.Fatalf("log.args=%q, want %q", gotArgs, wantArgs)
	}

	// Launch real ELF helper as child process, monitor FIFO, and verify binding file & reader.
	cmd := exec.Command(agyBin, gotArgs...)
	stdin, err := cmd.StdinPipe()
	if err != nil {
		t.Fatal(err)
	}
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	defer func() {
		_ = stdin.Close()
		_ = cmd.Wait()
	}()

	started = true
	log.monitor(cmd.Process.Pid)

	deadline := time.Now().Add(3 * time.Second)
	var written AntigravityConversation
	for {
		if raw, err := os.ReadFile(wantBinding); err == nil {
			if json.Unmarshal(raw, &written) == nil && written.ID == convID {
				break
			}
		}
		if time.Now().After(deadline) {
			t.Fatalf("timed out waiting for %s binding with convID=%s (last=%+v)", wantBinding, convID, written)
		}
		time.Sleep(10 * time.Millisecond)
	}
	if written.Generation != 1 || written.Home == "" || written.Process == "" || written.Observer == "" {
		t.Fatalf("incomplete binding written from FIFO stream: %+v", written)
	}
	observed, ok := readAntigravityConversation(lockDir, cmd.Process.Pid)
	if !ok || observed != written {
		t.Fatalf("readAntigravityConversation=%+v ok=%v, want %+v", observed, ok, written)
	}

	// Clean shutdown releases monitor goroutine and removes FIFO + binding file.
	_ = stdin.Close()
	if err := cmd.Wait(); err != nil {
		t.Fatalf("helper agy exited with error: %v", err)
	}
	log.close(true)
	started = false
	if _, err := os.Lstat(wantFIFO); !os.IsNotExist(err) {
		t.Fatalf("FIFO was not cleaned up: %v", err)
	}
	if _, err := os.Lstat(wantBinding); !os.IsNotExist(err) {
		t.Fatalf("binding file was not cleaned up: %v", err)
	}
}
