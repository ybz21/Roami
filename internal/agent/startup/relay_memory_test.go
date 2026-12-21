//go:build linux || darwin

package agentstartup

import (
	"bytes"
	"context"
	"math"
	"os"
	"path/filepath"
	"runtime/debug"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/ybz21/Roami/internal/terminal"
)

func TestReleaseRelayMemoryRespectsOverrides(t *testing.T) {
	prevGC := debug.SetGCPercent(100)
	prevLimit := debug.SetMemoryLimit(math.MaxInt64)
	defer func() {
		debug.SetGCPercent(prevGC)
		debug.SetMemoryLimit(prevLimit)
	}()

	t.Setenv("GOGC", "")
	t.Setenv("GOMEMLIMIT", "")
	releaseRelayMemory()
	if got := debug.SetGCPercent(100); got != relayIdleGCPercent {
		t.Fatalf("GOGC after releaseRelayMemory = %d, want %d", got, relayIdleGCPercent)
	}
	if got := debug.SetMemoryLimit(math.MaxInt64); got != relayIdleMemoryLimit {
		t.Fatalf("GOMEMLIMIT after releaseRelayMemory = %d, want %d", got, relayIdleMemoryLimit)
	}

	t.Setenv("GOGC", "75")
	t.Setenv("GOMEMLIMIT", "256MiB")
	releaseRelayMemory()
	if got := debug.SetGCPercent(100); got != 100 {
		t.Fatalf("releaseRelayMemory overwrote GOGC when env set: %d", got)
	}
	if got := debug.SetMemoryLimit(math.MaxInt64); got != math.MaxInt64 {
		t.Fatalf("releaseRelayMemory overwrote GOMEMLIMIT when env set: %d", got)
	}
}

func TestAntigravityStartInjectsGoRuntimeEnvAndDirectRelaysAfterHandoff(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	fakeAgy := filepath.Join(dir, "agy")
	envFile := filepath.Join(dir, "env.txt")
	script := `#!/bin/sh
printf '%s|%s' "$GOGC" "$GOMEMLIMIT" > ` + strconv.Quote(envFile) + `
printf 'Antigravity CLI test\r\n────────────────────\r\n>\r\n────────────────────\r\n? for shortcuts\r\n'
sleep 1.4
printf 'POST_HANDOFF_OK\r\n'
exit 0
`
	if err := os.WriteFile(fakeAgy, []byte(script), 0700); err != nil {
		t.Fatal(err)
	}
	outcomePath := filepath.Join(dir, "0123456789abcdef0123456789abcdef")
	observeUntil := time.Now().Add(8 * time.Second)
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()

	// Ensure inherited GOGC/GOMEMLIMIT are empty so defaults take effect.
	term, err := terminal.NewBackend().Start(ctx, terminal.LaunchSpec{
		Exe: os.Args[0],
		Args: []string{
			"-test.run=^TestAntigravityStartProcess$", "--",
			CommandName, outcomePath, strconv.FormatInt(observeUntil.UnixMilli(), 10), fakeAgy,
		},
		Env:  []string{"GOGC=", "GOMEMLIMIT="},
		Cols: 80,
		Rows: 24,
	})
	if err != nil {
		t.Fatal(err)
	}
	defer term.Close()

	var mu sync.Mutex
	var out bytes.Buffer
	go func() {
		buf := make([]byte, 4096)
		for {
			n, readErr := term.Read(buf)
			if n > 0 {
				mu.Lock()
				out.Write(buf[:n])
				mu.Unlock()
			}
			if readErr != nil {
				return
			}
		}
	}()

	res, err := term.Wait()
	if err != nil {
		t.Fatalf("wait relay: %v", err)
	}
	if !res.Exited || res.ExitCode != 0 {
		t.Fatalf("relay exited unexpectedly: %+v", res)
	}
	outcome, err := ReadOutcome(outcomePath)
	if err != nil || outcome != Ready {
		t.Fatalf("outcome = %v (err=%v), want Ready", outcome, err)
	}
	envRaw, err := os.ReadFile(envFile)
	if err != nil {
		t.Fatalf("read env file: %v", err)
	}
	if string(envRaw) != "50|384MiB" {
		t.Fatalf("agy Go runtime env = %q, want 50|384MiB", string(envRaw))
	}
	deadline := time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) {
		mu.Lock()
		got := out.String()
		mu.Unlock()
		if strings.Contains(got, "POST_HANDOFF_OK") {
			return
		}
		time.Sleep(20 * time.Millisecond)
	}
	mu.Lock()
	got := out.String()
	mu.Unlock()
	t.Fatalf("post-handoff direct output missing; got:\n%s", got)
}
