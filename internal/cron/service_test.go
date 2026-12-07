package cron

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	metadb "github.com/ybz21/Roami/internal/storage"
)

func openTest(t *testing.T, dir string) *Service {
	t.Helper()
	s, err := Open(dir, dir, "")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = metadb.Discard(s.db.Path()) })
	return s
}

func addExec(t *testing.T, s *Service, name, command string) Job {
	t.Helper()
	j, err := s.AddOrUpdate(Config{Name: name, Cron: "* * * * *", Action: "exec", Command: command, Workdir: t.TempDir()}, WriteOptions{})
	if err != nil {
		t.Fatal(err)
	}
	return j
}

func TestCoalescesDowntimeAndKeepsManualSchedule(t *testing.T) {
	s := openTest(t, t.TempDir())
	now := time.Date(2026, 7, 11, 21, 5, 2, 0, time.UTC)
	s.now = func() time.Time { return now }
	a := addExec(t, s, "a", "printf a")
	b := addExec(t, s, "b", "printf b")
	now = now.Add(71 * time.Hour)

	if _, err := s.Tick(context.Background(), []string{"a", "missing"}); !errors.Is(err, ErrNotFound) {
		t.Fatalf("unknown scope: %v", err)
	}
	fired, err := s.Tick(context.Background(), []string{"a"})
	if err != nil || !slices.Equal(fired, []string{"a"}) {
		t.Fatalf("first tick: %v %v", fired, err)
	}
	aNext, _ := s.Get(a.Name)
	bNext, _ := s.Get(b.Name)
	if aNext.Runs != 1 || aNext.NextRun <= now.Unix() || aNext.LastRun != now.Unix() || bNext.NextRun != b.NextRun || bNext.Runs != 0 {
		t.Fatalf("claim: %+v %+v", aNext, bNext)
	}
	fired, err = s.Tick(context.Background(), []string{"a"})
	if err != nil || len(fired) != 0 {
		t.Fatalf("repeat tick: %v %v", fired, err)
	}

	if _, err := s.SetEnabled(a.Name, false); err != nil {
		t.Fatal(err)
	}
	now = now.Add(time.Hour)
	run, err := s.RunNow(context.Background(), a.Name)
	current, _ := s.Get(a.Name)
	if err != nil || !run.OK || run.Trigger != "manual" || run.Output != "a" || current.NextRun != aNext.NextRun || current.Runs != 2 || current.Enabled {
		t.Fatalf("manual run changed schedule: %+v %+v %v", run, current, err)
	}
	enabled, err := s.SetEnabled(a.Name, true)
	if err != nil || enabled.NextRun <= now.Unix() {
		t.Fatalf("enable did not advance: %+v %v", enabled, err)
	}
}

func TestConcurrentTickAcrossProcesses(t *testing.T) {
	s := openTest(t, t.TempDir())
	addExec(t, s, "concurrent", "printf one")
	if _, err := s.db.Exec("UPDATE cron_jobs SET next_run=1 WHERE name='concurrent'"); err != nil {
		t.Fatal(err)
	}
	exe, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	var wg sync.WaitGroup
	for range 5 {
		wg.Add(1)
		go func() {
			defer wg.Done()
			cmd := exec.Command(exe, "-test.run=^TestTickSubprocess$")
			cmd.Env = append(os.Environ(), "ROAMI_CRON_TEST_ROOT="+s.runner.paths.Data)
			if out, err := cmd.CombinedOutput(); err != nil {
				t.Errorf("child: %v %s", err, out)
			}
		}()
	}
	wg.Wait()
	runs, err := s.Runs("concurrent", 10)
	if err != nil || len(runs) != 1 || runs[0].Output != "one" {
		t.Fatalf("runs: %+v %v", runs, err)
	}
	if _, err := os.Stat(filepath.Join(s.runner.paths.Data, "locks", "cron.lock")); err != nil {
		t.Fatal(err)
	}
}

func TestTickSubprocess(t *testing.T) {
	dir := os.Getenv("ROAMI_CRON_TEST_ROOT")
	if dir == "" {
		t.Skip("subprocess fixture")
	}
	s := openTest(t, dir)
	if _, err := s.Tick(context.Background(), nil); err != nil {
		t.Fatal(err)
	}
}

func TestLegacyImportKeepsSnapshotAndNativeJob(t *testing.T) {
	dir := t.TempDir()
	s := openTest(t, dir)
	addExec(t, s, "existing", "echo native")
	path := filepath.Join(dir, "plugins", "storage", "roam.cron", "kv.json")
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		t.Fatal(err)
	}
	jobs := []Job{
		{Config: Config{Name: "existing", Action: "exec", Command: "echo legacy", Cron: "* * * * *"}, Enabled: true},
		{Config: Config{Name: "legacy", Action: "exec", Command: "printf legacy", Cron: "0 0 * * *", Timezone: "UTC"}, NextRun: 800, Runs: 60},
	}
	var history []Run
	for i := 60; i > 0; i-- {
		history = append(history, Run{Name: "legacy", At: int64(i), Action: "exec", Trigger: "schedule", OK: true, CommandSHA256: "legacy-digest"})
	}
	jobJSON, _ := json.Marshal(jobs)
	runJSON, _ := json.Marshal(history)
	raw, _ := json.Marshal(map[string]string{"jobs": string(jobJSON), "runs": string(runJSON)})
	if err := os.WriteFile(path, raw, 0o600); err != nil {
		t.Fatal(err)
	}
	s = openTest(t, dir)
	j, _ := s.Get("existing")
	legacy, err := s.Get("legacy")
	if err != nil || j.Command != "echo native" || legacy.Runs != 60 || legacy.Enabled || legacy.NextRun != 800 {
		t.Fatalf("import: %+v %+v %v", j, legacy, err)
	}
	runs, err := s.Runs("legacy", 100)
	if err != nil || len(runs) != 50 || runs[0].At != 60 || runs[49].At != 11 || runs[0].DoneAt != 60 || runs[0].CommandSHA256 != "legacy-digest" {
		t.Fatalf("legacy history: %d %+v", len(runs), err)
	}
	kept, _ := os.ReadFile(path)
	if string(kept) != string(raw) {
		t.Fatal("legacy snapshot was changed")
	}
	if err := s.Remove("legacy"); err != nil {
		t.Fatal(err)
	}
	s = openTest(t, dir)
	if _, err := s.Get("legacy"); !errors.Is(err, ErrNotFound) {
		t.Fatalf("removed job reimported: %v", err)
	}
	runs, _ = s.Runs("legacy", 50)
	if len(runs) != 0 {
		t.Fatal("deleted job left orphan runs")
	}
}

func TestImportRollsBackAnInvalidSnapshot(t *testing.T) {
	s := openTest(t, t.TempDir())
	bad := []byte(`{"jobs":"[{\"name\":\"valid\",\"action\":\"exec\"},{\"name\":\"invalid\",\"action\":\"bogus\"}]"}`)
	if err := importSnapshot(s.db, bad, time.Now()); err == nil {
		t.Fatal("expected import failure")
	}
	var count int
	if err := s.db.QueryRow("SELECT COUNT(*) FROM cron_meta WHERE key=?", importKey).Scan(&count); err != nil || count != 0 {
		t.Fatalf("failed import marked: %d %v", count, err)
	}
	if jobs, err := s.List(); err != nil || len(jobs) != 0 {
		t.Fatalf("partial import: %+v %v", jobs, err)
	}
}

func TestLegacyImportToleratesCorruptRuns(t *testing.T) {
	const valid = `{"name":"legacy","at":10,"action":"exec","trigger":"manual"}`
	for label, legacyRuns := range map[string]any{
		"invalid JSON":   "[" + valid + ",",
		"invalid row":    "[" + valid + `,{"at":"yesterday"}]`,
		"invalid action": "[" + valid + `,{"name":"legacy","action":"broken","trigger":"manual"}]`,
		"wrong KV type":  []int{1},
	} {
		t.Run(label, func(t *testing.T) {
			dir := t.TempDir()
			path := filepath.Join(dir, "plugins", "storage", "roam.cron", "kv.json")
			if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
				t.Fatal(err)
			}
			kv := map[string]any{"jobs": `[{"name":"legacy","cron":"0 9 * * *","action":"exec","command":"echo legacy"}]`, "runs": legacyRuns}
			writeSnapshot := func() []byte {
				t.Helper()
				raw, err := json.Marshal(kv)
				if err != nil {
					t.Fatal(err)
				}
				if err := os.WriteFile(path, raw, 0o600); err != nil {
					t.Fatal(err)
				}
				return raw
			}
			raw := writeSnapshot()
			s := openTest(t, dir)
			if job, err := s.Get("legacy"); err != nil || job.Command != "echo legacy" {
				t.Fatalf("legacy job: %+v %v", job, err)
			}
			if kept, err := os.ReadFile(path); err != nil || string(kept) != string(raw) {
				t.Fatalf("legacy snapshot changed: %v", err)
			}
			var marker string
			if err := s.db.QueryRow("SELECT value FROM cron_meta WHERE key=?", importKey).Scan(&marker); err != nil || marker != "1" {
				t.Fatalf("import marker: %q %v", marker, err)
			}
			if runs, err := s.Runs("legacy", 50); err != nil || len(runs) != 0 {
				t.Fatalf("corrupt history imported: %+v %v", runs, err)
			}
			kv["runs"] = "[" + valid + "]"
			writeSnapshot()
			if err := s.Remove("legacy"); err != nil {
				t.Fatal(err)
			}
			if _, err := openTest(t, dir).Get("legacy"); !errors.Is(err, ErrNotFound) {
				t.Fatalf("job was reimported: %v", err)
			}
		})
	}
}

func TestExecReceiptsAndInbox(t *testing.T) {
	s := openTest(t, t.TempDir())
	dir := t.TempDir()
	job, err := s.AddOrUpdate(Config{Name: "receipt", Cron: "0 0 * * *", Action: "exec",
		Command: "pwd; printf artifact-tail > report; printf command-tail; exit 7", Workdir: dir, Artifact: "report", Notify: true}, WriteOptions{})
	if err != nil {
		t.Fatal(err)
	}
	run, err := s.RunNow(context.Background(), job.Name)
	if err != nil || run.OK || run.Exit == nil || *run.Exit != 7 || run.DoneAt == 0 || run.Artifact != filepath.Join(dir, "report") ||
		run.ArtifactSize != 13 || !strings.Contains(run.Output, dir+"\ncommand-tail") || run.CommandSHA256 == "" {
		t.Fatalf("run: %+v %v", run, err)
	}
	if _, err := s.complete(run); err != nil {
		t.Fatal(err)
	}
	var body string
	var count int
	if err := s.db.QueryRow("SELECT COUNT(*),body FROM plugin_notifications WHERE source='roam.web' AND type='cron.error'").Scan(&count, &body); err != nil ||
		count != 1 || !strings.Contains(body, "artifact-tail") {
		t.Fatalf("inbox: %d %q %v", count, body, err)
	}
	for range 50 {
		if _, err := s.RunNow(context.Background(), job.Name); err != nil {
			t.Fatal(err)
		}
	}
	runs, err := s.Runs(job.Name, 51)
	if err != nil || len(runs) != historyLimit || runs[0].ID <= runs[49].ID || runs[49].ID <= run.ID {
		t.Fatalf("history was not trimmed: %d %v", len(runs), err)
	}
}

func TestExecTimeoutAndOutputBound(t *testing.T) {
	_, code, err := execute(context.Background(), Job{Config: Config{Command: "sleep 30 & wait"}}, nil, 30*time.Millisecond)
	if !errors.Is(err, context.DeadlineExceeded) || code != nil {
		t.Fatalf("timeout: %v %v", code, err)
	}
	out, code, err := execute(context.Background(), Job{Config: Config{Command: "head -c 16000 /dev/zero | tr '\\000' x; printf end"}}, nil, time.Second)
	if err != nil || code == nil || *code != 0 || !strings.HasPrefix(out, "…") || !strings.HasSuffix(out, "end") || len(out) != outputLimit+len("…") {
		t.Fatalf("captured %d bytes, exit %v, error %v", len(out), code, err)
	}
}

func TestServeRunsOnStartupAndClearsHeartbeat(t *testing.T) {
	s := openTest(t, t.TempDir())
	addExec(t, s, "due", "printf resident")
	if _, err := s.db.Exec("UPDATE cron_jobs SET next_run=1"); err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	go func() { defer close(done); s.Serve(ctx) }()
	t.Cleanup(func() { cancel(); <-done })
	deadline := time.After(5 * time.Second)
	ticker := time.NewTicker(20 * time.Millisecond)
	defer ticker.Stop()
	for {
		select {
		case <-deadline:
			t.Fatal("resident scheduler failed to publish status and a run")
		case <-ticker.C:
			status, _ := s.Status()
			runs, _ := s.Runs("due", 1)
			if !status.Resident || !status.Running || len(runs) != 1 || !runs[0].OK {
				continue
			}
			cancel()
			<-done
			status, err := s.Status()
			if err != nil || status.Running || status.HeartbeatAt != 0 {
				t.Fatalf("heartbeat after shutdown: %+v %v", status, err)
			}
			return
		}
	}
}
