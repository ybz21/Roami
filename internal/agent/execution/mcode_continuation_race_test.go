package agentexecution

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/ybz21/Roami/internal/agent/execution/journal"
	"github.com/ybz21/Roami/internal/agent/execution/record"
	"github.com/ybz21/Roami/internal/agent/mcode"
)

type racingMCodeContinuation struct {
	mcodeResidentTUIAdapter
	check func(Service, SessionBinding) error
}

func (a racingMCodeContinuation) CheckContinuationInput(s Service, _, binding SessionBinding) error {
	return a.check(s, binding)
}

func TestMCodeContinuationRejectsDraftCreatedBetweenChecks(t *testing.T) {
	s, binding := preparedNativePane(t)
	if binding.Scope == "" {
		t.Skip("native execution needs a delegated pane scope")
	}
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	binding.ProviderID = mcodeTestID
	binding.ProviderHome = t.TempDir()
	if err := os.Chmod(binding.ProviderHome, 0700); err != nil {
		t.Fatal(err)
	}
	path, err := s.lifecycleFile(binding)
	if err != nil {
		t.Fatal(err)
	}
	state := record.Lifecycle{Executor: "mcode", State: "idle", Binding: binding}
	if err := journal.Write(path, state); err != nil {
		t.Fatal(err)
	}
	hash := func(value string) string {
		sum := sha256.Sum256([]byte(value))
		return hex.EncodeToString(sum[:12])
	}
	draftPath := filepath.Join(binding.ProviderHome, "v2", "mcode", "drafts", hash(binding.Directory), hash(binding.ProviderID)+".json")
	emptyObserved, resume := make(chan struct{}), make(chan struct{})
	checks := 0
	swapResidentTUIAdapterForTest(t, racingMCodeContinuation{check: func(_ Service, current SessionBinding) error {
		hasDraft, err := mcode.HasDraft(current.ProviderHome, current.Directory, current.ProviderID)
		if err != nil {
			return err
		}
		checks++
		if checks == 1 {
			if hasDraft {
				return errors.New("draft present on the first check")
			}
			close(emptyObserved)
			select {
			case <-resume:
			case <-ctx.Done():
				return ctx.Err()
			}
		} else {
			outside := s.Runtime
			wait, stop := context.WithTimeout(ctx, 40*time.Millisecond)
			defer stop()
			outside.Context = wait
			if unlock, err := outside.InputLease("=" + current.Name); !errors.Is(err, context.DeadlineExceeded) {
				if unlock != nil {
					unlock()
				}
				return errors.New("late draft check ran without exclusive pane input")
			}
		}
		if hasDraft {
			return errors.New("MCODE_DRAFT_PENDING")
		}
		return nil
	}})

	before, err := s.executionInputVersion(binding)
	if err != nil {
		t.Fatal(err)
	}
	spec := Spec{Key: "racing-mcode-draft", Executor: "mcode", Persistent: true, SessionID: binding.ID, Prompt: "Never merge into draft"}
	done := make(chan error, 1)
	go func() {
		_, err := s.Launch(ctx, spec)
		done <- err
	}()
	select {
	case <-emptyObserved:
	case err := <-done:
		t.Fatalf("failed before the initial draft check: %v", err)
	case <-ctx.Done():
		t.Fatal(ctx.Err())
	}
	if err := os.MkdirAll(filepath.Dir(draftPath), 0700); err != nil {
		t.Fatal(err)
	}
	const draft = `{"schemaVersion":2,"editor":{"schemaVersion":1,"text":"preserve my draft"}}`
	if err := os.WriteFile(draftPath, []byte(draft), 0600); err != nil {
		t.Fatal(err)
	}
	close(resume)
	select {
	case err := <-done:
		if err == nil || err.Error() != "MCODE_DRAFT_PENDING" {
			t.Fatalf("late draft was not rejected: %v", err)
		}
	case <-ctx.Done():
		t.Fatal(ctx.Err())
	}
	after, err := s.executionInputVersion(binding)
	if err != nil || *after != *before {
		t.Fatalf("managed launch wrote input: before=%+v after=%+v err=%v", before, after, err)
	}
	if raw, err := os.ReadFile(draftPath); err != nil || string(raw) != draft {
		t.Fatalf("draft changed: %q %v", raw, err)
	}
	var restored record.Lifecycle
	if err := journal.Read(path, &restored); err != nil || restored.State != "idle" || restored.LaunchKey != "" {
		t.Fatalf("rejected submission left a busy journal: %+v %v", restored, err)
	}
	dir, err := s.directory(spec.Key)
	if err != nil {
		t.Fatal(err)
	}
	var result Result
	if err := journal.Read(filepath.Join(dir, "result.json"), &result); err != nil || result.State != "failed" ||
		result.ExecutionStarted == nil || *result.ExecutionStarted {
		t.Fatalf("rejected submission lacks a pre-start receipt: %+v %v", result, err)
	}
}
