package agentexecution

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/ybz21/Roami/internal/agent/execution/journal"
	"github.com/ybz21/Roami/internal/agent/execution/process"
	runtime "github.com/ybz21/Roami/internal/runtime"
	sessionbackend "github.com/ybz21/Roami/internal/session/backend"
)

func fastTempDir(t *testing.T) string {
	t.Helper()
	if dir, err := os.MkdirTemp("/dev/shm", "roami-exec-test-*"); err == nil {
		t.Cleanup(func() { _ = os.RemoveAll(dir) })
		return dir
	}
	return t.TempDir()
}

func testService(t *testing.T) Service {
	t.Helper()
	root := fastTempDir(t)
	return Service{Runtime: runtime.Runtime{HomeDir: root, DataDir: root, Now: time.Now}}
}

func TestExecutionTitleUsesTaskTopicBeforeInfrastructurePrompt(t *testing.T) {
	spec := Spec{Executor: "codex", Title: "修复报告链接", Prompt: "[Roami platform capabilities] Discover installed Skills, MCP and CLI"}
	if got := executionTitle(spec); got != "修复报告链接" {
		t.Fatalf("session label must be the task topic: %q", got)
	}
	spec.Title = "  修复报告\n链接  "
	if got := executionTitle(spec); got != "修复报告 链接" {
		t.Fatalf("normalize whitespace: %q", got)
	}
	spec.Title = strings.Repeat("修", 81)
	if got := executionTitle(spec); len([]rune(got)) != 80 {
		t.Fatalf("title truncation must preserve UTF-8: %q", got)
	}
	spec.Title, spec.Prompt = "", "Repair report links"
	if got := executionTitle(spec); got != spec.Prompt {
		t.Fatalf("legacy launch must retain its topic without executor prefix: %q", got)
	}
	for _, tc := range []struct {
		name string
		spec Spec
		want string
	}{
		{
			name: "restore-readiness",
			spec: Spec{Key: "native-restore:abc", Prompt: "Restore this conversation and confirm readiness with READY. Take no actions, call no tools, and await the next turn."},
			want: "swarm.session.restore",
		},
		{
			name: "rebuild-readiness",
			spec: Spec{Key: "native-rebuild:abc", Prompt: "Prepare this replacement persistent session and confirm readiness with READY. Take no actions."},
			want: "swarm.session.rebuild",
		},
		{
			name: "prepare-readiness",
			spec: Spec{Key: "prep-1", Prompt: "Prepare this persistent session and confirm readiness with READY. Take no actions."},
			want: "swarm.session.prepare",
		},
		{
			name: "markdown-task-heading",
			spec: Spec{Key: "task-1", Prompt: "# 任务：\n\n修复支付回调超时\n\n# 开工准备\n\n细节"},
			want: "修复支付回调超时",
		},
		{
			name: "json-system-payload",
			spec: Spec{Key: "task-2", Prompt: `{"messages":[{"role":"system","content":"raw"}]}`},
			want: "execution.session.managed",
		},
	} {
		if got := executionTitle(tc.spec); got != tc.want {
			t.Fatalf("%s: executionTitle=%q want %q", tc.name, got, tc.want)
		}
	}
}

func TestUnknownLaunchNeverExecutesAgain(t *testing.T) {
	s := testService(t)
	dir, _ := s.directory("lost-receipt")
	if err := os.MkdirAll(dir, 0700); err != nil {
		t.Fatal(err)
	}
	spec := Spec{Key: "lost-receipt", Executor: "codex", Directory: dir, Prompt: "write", TimeoutSeconds: 10}
	if err := journal.Write(filepath.Join(dir, "spec.json"), spec); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "started"), nil, 0600); err != nil {
		t.Fatal(err)
	}
	err := s.Run(context.Background(), spec.Key, io.Discard, io.Discard)
	if err == nil || !strings.Contains(err.Error(), "EXECUTION_ALREADY_STARTED") {
		t.Fatalf("must not replay an unknown execution: %v", err)
	}
}

func TestMissingLaunchAndPartiallyWrittenLaunchAreDifferent(t *testing.T) {
	s := testService(t)
	status, err := s.Status("missing")
	if err != nil || status.State != "not_started" {
		t.Fatalf("missing launch: %+v, %v", status, err)
	}
	dir, _ := s.directory("partial")
	if err = os.MkdirAll(dir, 0700); err != nil {
		t.Fatal(err)
	}
	if err = journal.Write(filepath.Join(dir, "spec.json"), Spec{Key: "partial"}); err != nil {
		t.Fatal(err)
	}
	status, err = s.Status("partial")
	if err != nil || status.State != "unknown" {
		t.Fatalf("partial launch must not be replayed: %+v, %v", status, err)
	}
}

func TestObservationFailureDoesNotClaimAgentStopped(t *testing.T) {
	s := testService(t)
	dir, _ := s.directory("observation")
	if err := os.MkdirAll(dir, 0700); err != nil {
		t.Fatal(err)
	}
	if err := journal.Write(filepath.Join(dir, "receipt.json"), Receipt{State: "launched", Session: executionSessionPrefix + "known"}); err != nil {
		t.Fatal(err)
	}
	stub := newNativeStub(s.Runtime.DataDir)
	stub.observeErr = errors.New("permission denied")
	s.Backend = stub
	_, err := s.Status("observation")
	if err == nil || !strings.Contains(err.Error(), "EXECUTION_OBSERVATION_FAILED") {
		t.Fatalf("must preserve observation uncertainty: %v", err)
	}
	if _, err = s.Cancel("observation"); err == nil {
		t.Fatal("cannot confirm cancellation without observing runner")
	}
	if _, err = os.Stat(filepath.Join(dir, "cancel.json")); !os.IsNotExist(err) {
		t.Fatal("uncertain cancellation mutated execution")
	}
}

func TestStatusKeepsDurableCancellationWhenHostExitsDuringObservation(t *testing.T) {
	s := testService(t)
	dir, _ := s.directory("cancel-race")
	if err := os.MkdirAll(dir, 0700); err != nil {
		t.Fatal(err)
	}
	if err := journal.Write(filepath.Join(dir, "receipt.json"), Receipt{State: "launched", Session: executionSessionPrefix + "finishing"}); err != nil {
		t.Fatal(err)
	}
	stub := newNativeStub(s.Runtime.DataDir)
	stub.onObserve = func(string) (sessionbackend.SessionState, error, bool) {
		_ = os.WriteFile(filepath.Join(dir, "result.json"), []byte(`{"state":"cancelled","summary":"","exitCode":-1,"finishedMs":1}`), 0600)
		return sessionbackend.SessionState{}, errors.New("host exited"), true
	}
	s.Backend = stub
	status, err := s.Status("cancel-race")
	if err != nil || status.State != "cancelled" || status.Result == nil || status.Result.State != "cancelled" {
		t.Fatalf("durable cancellation lost during host shutdown: %+v, %v", status, err)
	}
}

func TestRunnerBoundsOutputAndKeepsNonzeroExit(t *testing.T) {
	s := testService(t)
	dir, _ := s.directory("bounded")
	if err := os.MkdirAll(dir, 0700); err != nil {
		t.Fatal(err)
	}
	bin := filepath.Join(dir, "codex")
	t.Setenv("GIT_DIR", "/foreign/repository")
	t.Setenv("GIT_INDEX_FILE", "/foreign/index")
	t.Setenv("GIT_IMPLICIT_WORK_TREE", "0")
	script := "#!/bin/sh\nif [ -n \"${GIT_DIR+x}${GIT_INDEX_FILE+x}${GIT_IMPLICIT_WORK_TREE+x}\" ]; then exit 77; fi\nhead -c 100000 /dev/zero | tr '\\000' 'x'\nprintf 'diagnostic' >&2\nexit 7\n"
	if err := os.WriteFile(bin, []byte(script), 0700); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", dir+string(os.PathListSeparator)+os.Getenv("PATH"))
	spec := Spec{Key: "bounded", Executor: "codex", Directory: dir, Prompt: "test", TimeoutSeconds: 10}
	if err := journal.Write(filepath.Join(dir, "spec.json"), spec); err != nil {
		t.Fatal(err)
	}
	if err := journal.Write(filepath.Join(dir, "receipt.json"), Receipt{State: "launched"}); err != nil {
		t.Fatal(err)
	}
	if err := s.Run(context.Background(), spec.Key, io.Discard, io.Discard); err != nil {
		t.Fatal(err)
	}
	status, err := s.Status(spec.Key)
	if err != nil {
		t.Fatal(err)
	}
	if status.Result == nil || status.State != "failed" || status.Result.ExitCode != 7 || len(status.Result.Summary) != 32000 || status.Result.Stderr != "diagnostic" {
		t.Fatalf("unexpected result: %+v", status)
	}
	// A completed execution is replayable even after the coding binary disappears.
	if err = os.Remove(bin); err != nil {
		t.Fatal(err)
	}
	replay, err := s.Launch(context.Background(), spec)
	if err != nil || replay.Result == nil || replay.Result.ExitCode != 7 {
		t.Fatalf("completed launch was not replayed: %+v, %v", replay, err)
	}
	if err = s.Run(context.Background(), spec.Key, io.Discard, io.Discard); err != nil {
		t.Fatal(err)
	}
}

func TestDeadlineRetainsPartialOutputForInspection(t *testing.T) {
	s := testService(t)
	dir, _ := s.directory("deadline-evidence")
	if err := os.MkdirAll(dir, 0700); err != nil {
		t.Fatal(err)
	}
	bin := filepath.Join(dir, "codex")
	if err := os.WriteFile(bin, []byte("#!/bin/sh\nprintf 'partial deliverable evidence'\nprintf 'diagnostic' >&2\nsleep 5\n"), 0700); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", dir+string(os.PathListSeparator)+os.Getenv("PATH"))
	spec := Spec{Key: "deadline-evidence", Executor: "codex", Directory: dir, Prompt: "work", TimeoutSeconds: 1}
	if err := journal.Write(filepath.Join(dir, "spec.json"), spec); err != nil {
		t.Fatal(err)
	}
	if err := journal.Write(filepath.Join(dir, "receipt.json"), Receipt{State: "running"}); err != nil {
		t.Fatal(err)
	}
	if err := s.Run(context.Background(), spec.Key, io.Discard, io.Discard); err != nil {
		t.Fatal(err)
	}
	status, err := s.Status(spec.Key)
	if err != nil {
		t.Fatal(err)
	}
	if status.Result == nil || status.Result.State != "failed" || status.Result.Summary != "EXECUTION_DEADLINE" || status.Result.Output != "partial deliverable evidence" || status.Result.Stderr != "diagnostic" {
		t.Fatalf("lost deadline evidence: %+v", status.Result)
	}
}

func TestUnlimitedExecutionContextRemainsCancellable(t *testing.T) {
	if executionDeadline(0) != 0 {
		t.Fatal("zero must not become an immediate deadline")
	}
	parent, stop := context.WithCancel(context.Background())
	ctx, cancel := process.Context(parent, 0)
	defer cancel()
	if _, ok := ctx.Deadline(); ok {
		t.Fatal("unexpected task-wide deadline")
	}
	stop()
	<-ctx.Done()
	if ctx.Err() != context.Canceled {
		t.Fatal(ctx.Err())
	}
}

func TestExecutionTimeoutIsOptionalAndCanExceedOneDay(t *testing.T) {
	if executionDeadline(0) != 0 || !validExecutionTimeout(0) || validExecutionTimeout(-1) {
		t.Fatal("invalid optional execution timeout")
	}
	seconds := 3 * 24 * 60 * 60
	if !validExecutionTimeout(seconds) {
		t.Fatal("a three-day task is a valid explicit deadline")
	}
	deadline := executionDeadline(seconds)
	if deadline <= time.Now().Add(71*time.Hour).UnixMilli() {
		t.Fatal("explicit deadline was truncated")
	}
	ctx, cancel := process.Context(context.Background(), 0)
	defer cancel()
	if _, bounded := ctx.Deadline(); bounded {
		t.Fatal("default execution has no deadline")
	}
}

func TestParentInterruptionRemainsDistinctFromDeadline(t *testing.T) {
	s := testService(t)
	dir, _ := s.directory("parent-interruption")
	if err := os.MkdirAll(dir, 0700); err != nil {
		t.Fatal(err)
	}
	spec := Spec{Key: "parent-interruption", Executor: "codex", Directory: dir, Prompt: "work"}
	marker := filepath.Join(dir, "process-started")
	bin := filepath.Join(dir, "codex")
	if err := os.WriteFile(bin, []byte("#!/bin/sh\nprintf 'partial output'\nprintf 'diagnostic' >&2\ntouch "+quote(marker)+"\nsleep 5\n"), 0700); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", dir+string(os.PathListSeparator)+os.Getenv("PATH"))
	if err := journal.Write(filepath.Join(dir, "spec.json"), spec); err != nil {
		t.Fatal(err)
	}
	if err := journal.Write(filepath.Join(dir, "receipt.json"), Receipt{State: "running"}); err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	done := make(chan struct{})
	defer close(done)
	go func() {
		for {
			if _, err := os.Stat(marker); err == nil {
				cancel()
				return
			}
			select {
			case <-done:
				return
			case <-time.After(10 * time.Millisecond):
			}
		}
	}()
	if err := s.Run(ctx, spec.Key, io.Discard, io.Discard); err != nil {
		t.Fatal(err)
	}
	var result Result
	if err := journal.Read(filepath.Join(dir, "result.json"), &result); err != nil {
		t.Fatal(err)
	}
	if result.State != "failed" || result.Summary != "EXECUTION_INTERRUPTED" || result.Output != "partial output" || result.Stderr != "diagnostic" {
		t.Fatalf("unexpected result: %+v", result)
	}
}

func TestUnconfirmedNativeIdentityIsNotPublishedAsASessionBinding(t *testing.T) {
	s := testService(t)
	dir, _ := s.directory("pending-provider")
	if err := os.MkdirAll(dir, 0700); err != nil {
		t.Fatal(err)
	}
	receipt := Receipt{State: "running", Session: "owned", Binding: &SessionBinding{ID: "owned"}}
	if err := journal.Write(filepath.Join(dir, "receipt.json"), receipt); err != nil {
		t.Fatal(err)
	}
	if err := journal.Write(filepath.Join(dir, "result.json"), Result{State: "failed", Summary: "before native session creation"}); err != nil {
		t.Fatal(err)
	}
	status, err := s.Status("pending-provider")
	if err != nil || status.Binding != nil || status.Session != "owned" || status.Result == nil {
		t.Fatal(status, err)
	}
	receipt.Binding.ProviderID = "confirmed"
	if err = journal.Write(filepath.Join(dir, "receipt.json"), receipt); err != nil {
		t.Fatal(err)
	}
	status, err = s.Status("pending-provider")
	if err != nil || status.Binding == nil || status.Binding.ProviderID != "confirmed" {
		t.Fatal(status, err)
	}
}

func TestStatusPublishesSpecPermissionAndAllowMeteredExplicitly(t *testing.T) {
	s := testService(t)
	cases := []struct {
		name         string
		writeSpec    bool
		permission   string
		allowMetered bool
	}{
		{name: "empty-permission-free", writeSpec: true, permission: "", allowMetered: false},
		{name: "plan-permission-metered", writeSpec: true, permission: "plan", allowMetered: true},
		{name: "missing-spec-omitted", writeSpec: false},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			key := "spec-contract-" + tc.name
			dir, err := s.directory(key)
			if err != nil {
				t.Fatal(err)
			}
			if err := os.MkdirAll(dir, 0700); err != nil {
				t.Fatal(err)
			}
			if tc.writeSpec {
				spec := Spec{Key: key, Executor: "claude", Permission: tc.permission, AllowMetered: tc.allowMetered}
				if err := journal.Write(filepath.Join(dir, "spec.json"), spec); err != nil {
					t.Fatal(err)
				}
			}
			receipt := Receipt{State: "succeeded", Session: "s1", Binding: &SessionBinding{ID: "s1", ProviderID: "p1"}}
			if err := journal.Write(filepath.Join(dir, "receipt.json"), receipt); err != nil {
				t.Fatal(err)
			}
			if err := journal.Write(filepath.Join(dir, "result.json"), Result{State: "succeeded"}); err != nil {
				t.Fatal(err)
			}
			status, err := s.Status(key)
			if err != nil {
				t.Fatal(err)
			}
			raw, err := json.Marshal(status)
			if err != nil {
				t.Fatal(err)
			}
			var decoded map[string]any
			if err := json.Unmarshal(raw, &decoded); err != nil {
				t.Fatal(err)
			}
			if !tc.writeSpec {
				if _, ok := decoded["specPermission"]; ok {
					t.Fatalf("missing spec must omit specPermission: %s", raw)
				}
				if _, ok := decoded["specAllowMetered"]; ok {
					t.Fatalf("missing spec must omit specAllowMetered: %s", raw)
				}
				return
			}
			perm, ok := decoded["specPermission"].(string)
			if !ok || perm != tc.permission {
				t.Fatalf("unexpected specPermission in %s: want %q", raw, tc.permission)
			}
			metered, ok := decoded["specAllowMetered"].(bool)
			if !ok || metered != tc.allowMetered {
				t.Fatalf("unexpected specAllowMetered in %s: want %v", raw, tc.allowMetered)
			}
		})
	}
}
