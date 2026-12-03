package structured

import (
	"context"
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/ybz21/Roami/internal/agent/execution/journal"
	"github.com/ybz21/Roami/internal/agent/execution/record"
)

func TestStructuredCLIExitAndCancelOverrideOptimisticEvents(t *testing.T) {
	for _, kind := range []string{"opencode", "pi"} {
		t.Run(kind, func(t *testing.T) {
			dir := t.TempDir()
			stream := `{"type":"text","sessionID":"ses_1","part":{"text":"done"}}
{"type":"step_finish","sessionID":"ses_1","part":{"reason":"stop"}}`
			if kind == "pi" {
				stream = `{"type":"message_end","message":{"role":"assistant","content":[{"type":"text","text":"done"}]}}
{"type":"agent_settled","aborted":false}`
			}
			bin := filepath.Join(dir, kind)
			if err := os.WriteFile(bin, []byte("#!/bin/sh\nprintf '%s\\n' "+("'"+strings.ReplaceAll(stream, "'", "'\\''")+"'")+"\nexit 7\n"), 0700); err != nil {
				t.Fatal(err)
			}
			t.Setenv("PATH", dir+string(os.PathListSeparator)+os.Getenv("PATH"))
			spec := record.Spec{Executor: kind, Prompt: "test", TimeoutSeconds: 10}
			receipt := record.Receipt{Workspace: &record.Workspace{Directory: dir}, DeadlineMS: time.Now().Add(10 * time.Second).UnixMilli()}
			r, _ := Run(context.Background(), dir, spec, receipt, "", io.Discard, io.Discard)
			if r.State != "failed" || r.ExitCode != 7 {
				t.Fatalf("%+v", r)
			}
			if err := journal.Write(filepath.Join(dir, "cancel.json"), map[string]bool{"cancel": true}); err != nil {
				t.Fatal(err)
			}
			r, _ = Run(context.Background(), dir, spec, receipt, "", io.Discard, io.Discard)
			if r.State != "cancelled" {
				t.Fatalf("%+v", r)
			}
		})
	}
}

func TestStructuredInterruptionReasons(t *testing.T) {
	for _, reason := range []string{"deadline", "interrupted"} {
		t.Run(reason, func(t *testing.T) {
			dir := t.TempDir()
			bin := filepath.Join(dir, "pi")
			if err := os.WriteFile(bin, []byte("#!/bin/sh\nsleep 5\n"), 0700); err != nil {
				t.Fatal(err)
			}
			t.Setenv("PATH", dir+string(os.PathListSeparator)+os.Getenv("PATH"))
			ctx, cancel := context.WithCancel(context.Background())
			defer cancel()
			receipt := record.Receipt{Workspace: &record.Workspace{Directory: dir}}
			expected := "EXECUTION_INTERRUPTED"
			if reason == "deadline" {
				receipt.DeadlineMS = 1
				expected = "EXECUTION_DEADLINE"
			} else {
				cancel()
			}
			r, _ := Run(ctx, dir, record.Spec{Executor: "pi", Prompt: "test"}, receipt, "", io.Discard, io.Discard)
			if r.State != "failed" || r.Summary != expected {
				t.Fatalf("unexpected interruption: %+v", r)
			}
		})
	}
}
