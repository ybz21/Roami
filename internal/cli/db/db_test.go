package db

import (
	"bytes"
	"encoding/json"
	"errors"
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/ybz21/Roami/internal/runtime"
	sessmeta "github.com/ybz21/Roami/internal/session/store"
	"github.com/ybz21/Roami/internal/storage"
)

func isolatedRuntime(t *testing.T, now time.Time) runtime.Runtime {
	t.Helper()
	root := t.TempDir()
	setIsolatedEnv(t, root)
	if now.IsZero() {
		now = time.Date(2026, 7, 25, 12, 0, 0, 0, time.UTC)
	}
	return runtime.Runtime{
		HomeDir:   root,
		DataDir:   root,
		LogsDir:   filepath.Join(root, "logs"),
		GroupsDir: filepath.Join(root, "groups"),
		MetaDir:   filepath.Join(root, "meta"),
		EnvFile:   filepath.Join(root, "env"),
		Now:       func() time.Time { return now },
	}
}

func setIsolatedEnv(t *testing.T, root string) {
	t.Helper()
	t.Setenv("ROAMI_HOME", root)
	t.Setenv("ROAMI_DATA", root)
	t.Setenv("ROAMI_DATA_DIR", root)
	t.Setenv("ROAMI_DATABASE_DIR", filepath.Join(root, "database"))
	t.Setenv("ROAMI_BACKUP_DIR", filepath.Join(root, "backups"))
	t.Setenv("ROAMI_CONFIG", filepath.Join(root, "config.yaml"))
	for _, key := range []string{"ROAM_HOME", "ROAM_DATA", "ROAM_CONFIG", "TTMUX_HOME", "TTMUX_DATA"} {
		t.Setenv(key, "")
	}
}

func captureStdIO(t *testing.T, fn func()) (string, string) {
	t.Helper()
	origOut, origErr := os.Stdout, os.Stderr
	outR, outW, err := os.Pipe()
	if err != nil {
		t.Fatalf("os.Pipe(stdout) error = %v", err)
	}
	errR, errW, err := os.Pipe()
	if err != nil {
		_ = outR.Close()
		_ = outW.Close()
		t.Fatalf("os.Pipe(stderr) error = %v", err)
	}
	os.Stdout, os.Stderr = outW, errW
	defer func() {
		os.Stdout, os.Stderr = origOut, origErr
	}()

	outDone := make(chan string, 1)
	errDone := make(chan string, 1)
	go func() {
		b, _ := io.ReadAll(outR)
		outDone <- string(b)
	}()
	go func() {
		b, _ := io.ReadAll(errR)
		errDone <- string(b)
	}()

	func() {
		defer func() {
			_ = outW.Close()
			_ = errW.Close()
		}()
		fn()
	}()

	stdout := <-outDone
	stderr := <-errDone
	_ = outR.Close()
	_ = errR.Close()
	return stdout, stderr
}

type stubReceiptOwner struct {
	owned    map[string]bool
	ownedErr error
	lockErr  error
	locked   int
	unlocked int
}

func (s *stubReceiptOwner) LockReceiptPublication() (func(), error) {
	if s.lockErr != nil {
		return nil, s.lockErr
	}
	s.locked++
	return func() { s.unlocked++ }, nil
}

func (s *stubReceiptOwner) OwnedSessionIDs() (map[string]bool, error) {
	if s.ownedErr != nil {
		return nil, s.ownedErr
	}
	return s.owned, nil
}

func TestRunStatusMigrateBackupAndUnknown(t *testing.T) {
	rt := isolatedRuntime(t, time.Time{})

	// Default subcommand is status.
	var buf bytes.Buffer
	if err := Run(rt, nil, &buf); err != nil {
		t.Fatalf("Run(nil) error = %v", err)
	}
	if !strings.Contains(buf.String(), "schema v") || !strings.Contains(buf.String(), "sessions") {
		t.Fatalf("status text output missing expected fields:\n%s", buf.String())
	}

	// status --json
	buf.Reset()
	if err := Run(rt, []string{"status", "--json"}, &buf); err != nil {
		t.Fatalf("Run(status --json) error = %v", err)
	}
	var info Info
	if err := json.Unmarshal(buf.Bytes(), &info); err != nil {
		t.Fatalf("unmarshal Info error = %v", err)
	}
	if info.Path == "" || info.Version < 1 || info.MinCompat != minCompatible || info.CLI != runtime.Version {
		t.Fatalf("unexpected Info: %+v", info)
	}
	if _, ok := info.Rows["sessions"]; !ok {
		t.Fatalf("Info.Rows missing sessions key: %+v", info.Rows)
	}

	// migrate text and --json
	buf.Reset()
	if err := Run(rt, []string{"migrate"}, &buf); err != nil {
		t.Fatalf("Run(migrate) error = %v", err)
	}
	if !strings.Contains(buf.String(), "schema") {
		t.Fatalf("migrate text output unexpected: %q", buf.String())
	}

	buf.Reset()
	if err := Run(rt, []string{"migrate", "--json"}, &buf); err != nil {
		t.Fatalf("Run(migrate --json) error = %v", err)
	}
	var mig map[string]any
	if err := json.Unmarshal(buf.Bytes(), &mig); err != nil {
		t.Fatalf("unmarshal migrate json error = %v", err)
	}
	if _, ok := mig["schemaVersion"]; !ok {
		t.Fatalf("migrate json missing schemaVersion: %+v", mig)
	}

	// backup text and --json with explicit --out
	outPath1 := filepath.Join(t.TempDir(), "snap1.db")
	buf.Reset()
	if err := Run(rt, []string{"backup", "--out", outPath1}, &buf); err != nil {
		t.Fatalf("Run(backup) error = %v", err)
	}
	if _, err := os.Stat(outPath1); err != nil {
		t.Fatalf("backup file not created at %s: %v", outPath1, err)
	}

	outPath2 := filepath.Join(t.TempDir(), "snap2.db")
	buf.Reset()
	if err := Run(rt, []string{"backup", "--out", outPath2, "--json"}, &buf); err != nil {
		t.Fatalf("Run(backup --json) error = %v", err)
	}
	var backupResp map[string]string
	if err := json.Unmarshal(buf.Bytes(), &backupResp); err != nil {
		t.Fatalf("unmarshal backup json error = %v", err)
	}
	if backupResp["path"] != outPath2 {
		t.Fatalf("backup json path = %q, want %q", backupResp["path"], outPath2)
	}

	// Unknown subcommand.
	if err := Run(rt, []string{"bogus"}, &buf); err == nil || !strings.Contains(err.Error(), "未知子命令") {
		t.Fatalf("Run(bogus) error = %v, want unknown subcommand error", err)
	}
}

func TestRunHistorySetHomeLinkAgentAndUsageErrors(t *testing.T) {
	rt := isolatedRuntime(t, time.Time{})
	d, err := open(rt)
	if err != nil {
		t.Fatalf("open() error = %v", err)
	}
	t.Cleanup(func() { _ = d.Close() })

	// Empty history in text and JSON.
	var buf bytes.Buffer
	if err := Run(rt, []string{"history"}, &buf); err != nil {
		t.Fatalf("Run(history empty) error = %v", err)
	}
	if !strings.Contains(buf.String(), "没有已结束的会话") {
		t.Fatalf("empty history text = %q", buf.String())
	}

	buf.Reset()
	if err := Run(rt, []string{"history", "--json"}, &buf); err != nil {
		t.Fatalf("Run(history --json empty) error = %v", err)
	}
	if strings.TrimSpace(buf.String()) != "[]" {
		t.Fatalf("empty history json = %q, want []", buf.String())
	}

	// Seed two dead sessions (one with label, one without) and one live session.
	if _, err := d.Exec(`INSERT INTO sessions(id,label,status,died_reason,died_at,home_dir) VALUES
		('s-labeled','My Task','dead','killed','2026-07-02T00:00:00Z','/tmp/a'),
		('s-plain','','dead','host-restart','2026-07-01T00:00:00Z','/tmp/b'),
		('s-live','Active','live','','','/tmp/c')`); err != nil {
		t.Fatalf("seed sessions error = %v", err)
	}

	buf.Reset()
	if err := Run(rt, []string{"history", "--limit", "1", "--json"}, &buf); err != nil {
		t.Fatalf("Run(history --limit 1 --json) error = %v", err)
	}
	var rows []sessmeta.Row
	if err := json.Unmarshal(buf.Bytes(), &rows); err != nil {
		t.Fatalf("unmarshal history json error = %v", err)
	}
	if len(rows) != 1 || rows[0].Session != "s-labeled" {
		t.Fatalf("history --limit 1 = %+v, want [s-labeled]", rows)
	}

	buf.Reset()
	if err := Run(rt, []string{"history"}, &buf); err != nil {
		t.Fatalf("Run(history) error = %v", err)
	}
	if !strings.Contains(buf.String(), "My Task") || !strings.Contains(buf.String(), "s-plain") || !strings.Contains(buf.String(), "共 2 个已结束会话") {
		t.Fatalf("history text output unexpected:\n%s", buf.String())
	}

	// set-home usage and success.
	if err := Run(rt, []string{"set-home", "only-one"}, &buf); err == nil {
		t.Fatalf("Run(set-home 1 arg) succeeded, want error")
	}
	newHome := filepath.Join(t.TempDir(), "proj")
	if err := Run(rt, []string{"set-home", " s-live ", newHome}, &buf); err != nil {
		t.Fatalf("Run(set-home) error = %v", err)
	}
	var gotHome string
	if err := d.QueryRow(`SELECT home_dir FROM sessions WHERE id='s-live'`).Scan(&gotHome); err != nil {
		t.Fatalf("query home_dir error = %v", err)
	}
	if gotHome != newHome {
		t.Fatalf("home_dir = %q, want %q", gotHome, newHome)
	}

	// link-agent usage, unknown kind, and valid link.
	if err := Run(rt, []string{"link-agent", "s-live"}, &buf); err == nil {
		t.Fatalf("Run(link-agent 1 arg) succeeded, want error")
	}
	if err := Run(rt, []string{"link-agent", "s-live", "conv-1", "not-an-agent"}, &buf); err == nil || !strings.Contains(err.Error(), "未知的 agent 类型") {
		t.Fatalf("Run(link-agent bad kind) error = %v, want unknown agent error", err)
	}
	if err := Run(rt, []string{"link-agent", "s-live", "conv-123", "claude"}, &buf); err != nil {
		t.Fatalf("Run(link-agent) error = %v", err)
	}
	var gotConv, gotKind string
	if err := d.QueryRow(`SELECT agent_session_uuid, agent_kind FROM sessions WHERE id='s-live'`).Scan(&gotConv, &gotKind); err != nil {
		t.Fatalf("query agent link error = %v", err)
	}
	if gotConv != "conv-123" || gotKind != "claude" {
		t.Fatalf("agent link = (%q, %q), want (conv-123, claude)", gotConv, gotKind)
	}

	// restore and revive argument validation.
	if err := Run(rt, []string{"restore"}, &buf); err == nil {
		t.Fatalf("Run(restore no args) succeeded, want usage error")
	}
	if err := Run(rt, []string{"revive"}, &buf); err == nil {
		t.Fatalf("Run(revive no args) succeeded, want usage error")
	}

	// orSelf helper.
	if got := orSelf("custom", "sid"); got != "custom" {
		t.Fatalf("orSelf(custom, sid) = %q, want custom", got)
	}
	if got := orSelf("", "sid"); got != "sid" {
		t.Fatalf("orSelf('', sid) = %q, want sid", got)
	}
}

func TestPruneDormantValidationAndLifecycle(t *testing.T) {
	now := time.Date(2026, 7, 25, 12, 0, 0, 0, time.UTC)
	rt := isolatedRuntime(t, now)
	d, err := open(rt)
	if err != nil {
		t.Fatalf("open() error = %v", err)
	}
	t.Cleanup(func() { _ = d.Close() })

	keepDir := filepath.Join(rt.HomeDir, "keep-home")
	if err := os.MkdirAll(keepDir, 0o755); err != nil {
		t.Fatalf("MkdirAll() error = %v", err)
	}
	missingDir := filepath.Join(rt.HomeDir, "deleted-home")

	if _, err := d.Exec(`INSERT INTO sessions(id,status,died_reason,died_at,tmux_epoch,home_dir) VALUES
		('keep-live-dir','dead','host-restart','2026-07-01T00:00:00Z','epoch-1',?),
		('stale-candidate','dead','host-restart','2026-07-01T00:00:00Z','epoch-1',?),
		('managed-owned','dead','host-restart','2026-07-01T00:00:00Z','epoch-1',?)`,
		keepDir, missingDir, missingDir); err != nil {
		t.Fatalf("seed dormant sessions error = %v", err)
	}

	owner := &stubReceiptOwner{owned: map[string]bool{"managed-owned": true}}
	var buf bytes.Buffer

	// Argument & flag validation.
	invalidCases := []struct {
		name string
		args []string
		want string
	}{
		{name: "missing dormant", args: nil, want: "用法：roami db prune dormant"},
		{name: "wrong target", args: []string{"other"}, want: "用法：roami db prune dormant"},
		{name: "extra positional", args: []string{"dormant", "--before", "2026-07-20", "extra"}, want: "用法：roami db prune dormant"},
		{name: "bad date", args: []string{"dormant", "--before", "2026-99-99"}, want: "--before"},
		{name: "future date", args: []string{"dormant", "--before", "2026-07-26"}, want: "--before"},
		{name: "invalid apply token", args: []string{"dormant", "--before", "2026-07-20", "--apply", "not-hex"}, want: "--apply"},
		{name: "short apply token", args: []string{"dormant", "--before", "2026-07-20", "--apply", "abcd"}, want: "--apply"},
	}
	for _, tc := range invalidCases {
		t.Run(tc.name, func(t *testing.T) {
			buf.Reset()
			err := PruneDormant(rt, tc.args, owner, &buf)
			if err == nil || !strings.Contains(err.Error(), tc.want) {
				t.Fatalf("PruneDormant(%v) error = %v, want substring %q", tc.args, err, tc.want)
			}
		})
	}

	// Lock failure blocks apply.
	lockOwner := &stubReceiptOwner{lockErr: errors.New("busy")}
	validHex := strings.Repeat("a", 64)
	if err := PruneDormant(rt, []string{"dormant", "--before", "2026-07-20", "--apply", validHex}, lockOwner, &buf); err == nil || !strings.Contains(err.Error(), "无法取得执行回执维护锁") {
		t.Fatalf("PruneDormant lock failure error = %v", err)
	}

	// Ownership check failure blocks preview.
	badOwner := &stubReceiptOwner{ownedErr: errors.New("corrupt receipt")}
	if err := PruneDormant(rt, []string{"dormant", "--before", "2026-07-20"}, badOwner, &buf); err == nil || !strings.Contains(err.Error(), "无法核对受管会话归属") {
		t.Fatalf("PruneDormant ownership error = %v", err)
	}

	// Preview JSON: only stale-candidate should be nominated.
	buf.Reset()
	if err := PruneDormant(rt, []string{"dormant", "--before", "2026-07-20", "--json"}, owner, &buf); err != nil {
		t.Fatalf("PruneDormant preview --json error = %v", err)
	}
	var plan sessmeta.DormantPrunePlan
	if err := json.Unmarshal(buf.Bytes(), &plan); err != nil {
		t.Fatalf("unmarshal prune plan error = %v", err)
	}
	if len(plan.Candidates) != 1 || plan.Candidates[0].ID != "stale-candidate" {
		t.Fatalf("plan.Candidates = %+v, want [stale-candidate]", plan.Candidates)
	}
	if len(plan.Token) != 64 {
		t.Fatalf("plan.Token length = %d, want 64", len(plan.Token))
	}

	// Preview text output includes summary, candidate, and apply command.
	buf.Reset()
	if err := PruneDormant(rt, []string{"dormant", "--before", "2026-07-20"}, owner, &buf); err != nil {
		t.Fatalf("PruneDormant preview text error = %v", err)
	}
	text := buf.String()
	for _, want := range []string{"截止日期 2026-07-20 UTC", "stale-candidate", "--apply " + plan.Token} {
		if !strings.Contains(text, want) {
			t.Fatalf("preview text missing %q:\n%s", want, text)
		}
	}

	// Apply with preview token deletes stale-candidate, creates backup, and locks/unlocks receipts.
	buf.Reset()
	if err := PruneDormant(rt, []string{"dormant", "--before", "2026-07-20", "--apply", plan.Token}, owner, &buf); err != nil {
		t.Fatalf("PruneDormant apply error = %v", err)
	}
	if owner.locked != 1 || owner.unlocked != 1 {
		t.Fatalf("receipt lock counts = (%d, %d), want (1, 1)", owner.locked, owner.unlocked)
	}
	if !strings.Contains(buf.String(), "已删除 1 条台账记录") || !strings.Contains(buf.String(), "备份 ") {
		t.Fatalf("apply output unexpected:\n%s", buf.String())
	}

	var remaining int
	if err := d.QueryRow(`SELECT COUNT(*) FROM sessions`).Scan(&remaining); err != nil {
		t.Fatalf("count remaining sessions error = %v", err)
	}
	if remaining != 2 {
		t.Fatalf("remaining sessions = %d, want 2", remaining)
	}
}

func TestRunCLIWorkflowAndDispatch(t *testing.T) {
	root := t.TempDir()
	setIsolatedEnv(t, root)

	var delegated []string
	engine := func(args []string) int {
		delegated = append([]string(nil), args...)
		return 7
	}
	ownerFactory := func(runtime.Runtime) DormantReceiptOwner {
		return &stubReceiptOwner{owned: map[string]bool{}}
	}

	// Help entrypoints.
	for _, helpArg := range []string{"help", "--help", "-h"} {
		stdout, _ := captureStdIO(t, func() {
			if code := RunCLI([]string{helpArg}, "v1.0.0", engine, ownerFactory); code != 0 {
				t.Errorf("RunCLI(%s) = %d, want 0", helpArg, code)
			}
		})
		if !strings.Contains(stdout, "roami db") {
			t.Fatalf("help output for %s missing roami db:\n%s", helpArg, stdout)
		}
	}

	// prune dormant --help
	stdout, _ := captureStdIO(t, func() {
		if code := RunCLI([]string{"prune", "dormant", "--help"}, "v1.0.0", engine, ownerFactory); code != 0 {
			t.Errorf("RunCLI(prune dormant --help) = %d, want 0", code)
		}
	})
	if !strings.Contains(stdout, "prune dormant") {
		t.Fatalf("prune dormant help unexpected:\n%s", stdout)
	}

	// prune error path
	_, stderr := captureStdIO(t, func() {
		if code := RunCLI([]string{"prune", "bad"}, "v1.0.0", engine, ownerFactory); code != 1 {
			t.Errorf("RunCLI(prune bad) = %d, want 1", code)
		}
	})
	if !strings.Contains(stderr, "用法：roami db prune dormant") {
		t.Fatalf("prune bad stderr = %q", stderr)
	}

	// Flag parse error -> exit 2; flag --help -> exit 0.
	_, _ = captureStdIO(t, func() {
		if code := RunCLI([]string{"status", "--no-such-flag"}, "v1.0.0", engine, ownerFactory); code != 2 {
			t.Errorf("RunCLI(unknown flag) = %d, want 2", code)
		}
		if code := RunCLI([]string{"status", "--help"}, "v1.0.0", engine, ownerFactory); code != 0 {
			t.Errorf("RunCLI(status --help) = %d, want 0", code)
		}
	})

	// Uninitialized status.
	stdout, _ = captureStdIO(t, func() {
		if code := RunCLI(nil, "v1.2.3", engine, ownerFactory); code != 0 {
			t.Errorf("RunCLI(nil) uninitialized = %d, want 0", code)
		}
	})
	var uninit map[string]any
	if err := json.Unmarshal([]byte(stdout), &uninit); err != nil {
		t.Fatalf("unmarshal uninitialized status error = %v (stdout=%q)", err, stdout)
	}
	if uninit["mode"] != "uninitialized" {
		t.Fatalf("uninitialized mode = %v, want uninitialized", uninit["mode"])
	}

	// migrate --layout --dry-run
	stdout, _ = captureStdIO(t, func() {
		if code := RunCLI([]string{"migrate", "--layout", "--dry-run"}, "v1.2.3", engine, ownerFactory); code != 0 {
			t.Errorf("RunCLI(migrate --layout --dry-run) = %d, want 0", code)
		}
	})
	if !json.Valid([]byte(stdout)) {
		t.Fatalf("migrate --layout --dry-run output is not valid JSON: %q", stdout)
	}

	// migrate initializes sqlite storage.
	stdout, _ = captureStdIO(t, func() {
		if code := RunCLI([]string{"migrate"}, "v1.2.3", engine, ownerFactory); code != 0 {
			t.Errorf("RunCLI(migrate) = %d, want 0", code)
		}
	})
	var migResp map[string]any
	if err := json.Unmarshal([]byte(stdout), &migResp); err != nil {
		t.Fatalf("unmarshal migrate output error = %v", err)
	}
	if migResp["path"] == "" {
		t.Fatalf("migrate output missing path: %+v", migResp)
	}

	// Initialized status returns sqlite mode and cliVersion.
	stdout, _ = captureStdIO(t, func() {
		if code := RunCLI([]string{"status", "--json"}, "v1.2.3", engine, ownerFactory); code != 0 {
			t.Errorf("RunCLI(status) initialized = %d, want 0", code)
		}
	})
	var initStatus map[string]any
	if err := json.Unmarshal([]byte(stdout), &initStatus); err != nil {
		t.Fatalf("unmarshal initialized status error = %v", err)
	}
	if initStatus["mode"] != "sqlite" || initStatus["cliVersion"] != "v1.2.3" {
		t.Fatalf("unexpected initialized status: %+v", initStatus)
	}

	// prune dormant --before succeeds via RunCLI against initialized DB.
	stdout, _ = captureStdIO(t, func() {
		if code := RunCLI([]string{"prune", "dormant", "--before", "2026-07-01", "--json"}, "v1.2.3", engine, ownerFactory); code != 0 {
			t.Errorf("RunCLI(prune dormant) = %d, want 0", code)
		}
	})
	if !json.Valid([]byte(stdout)) {
		t.Fatalf("RunCLI(prune dormant --json) invalid json: %q", stdout)
	}

	// backup to destination directory.
	backupDir := filepath.Join(t.TempDir(), "backup-set")
	stdout, _ = captureStdIO(t, func() {
		if code := RunCLI([]string{"backup", backupDir}, "v1.2.3", engine, ownerFactory); code != 0 {
			t.Errorf("RunCLI(backup) = %d, want 0", code)
		}
	})
	if !json.Valid([]byte(stdout)) {
		t.Fatalf("backup output invalid json: %q", stdout)
	}

	// restore without path returns STORAGE_ERROR in --json mode and stderr in text mode.
	stdout, _ = captureStdIO(t, func() {
		if code := RunCLI([]string{"restore", "--json"}, "v1.2.3", engine, ownerFactory); code != 1 {
			t.Errorf("RunCLI(restore --json) = %d, want 1", code)
		}
	})
	if !strings.Contains(stdout, "STORAGE_ERROR") {
		t.Fatalf("restore --json error output = %q, want STORAGE_ERROR", stdout)
	}

	_, stderr = captureStdIO(t, func() {
		if code := RunCLI([]string{"restore"}, "v1.2.3", engine, ownerFactory); code != 1 {
			t.Errorf("RunCLI(restore) = %d, want 1", code)
		}
	})
	if !strings.Contains(stderr, "需要一个备份集路径") {
		t.Fatalf("restore stderr = %q", stderr)
	}

	// Restore backup set into a brand-new empty instance.
	restoreRoot := t.TempDir()
	setIsolatedEnv(t, restoreRoot)
	stdout, stderr = captureStdIO(t, func() {
		if code := RunCLI([]string{"restore", backupDir}, "v1.2.3", engine, ownerFactory); code != 0 {
			t.Errorf("RunCLI(restore backupDir) = %d, want 0 (stderr=%s)", code, stderr)
		}
	})
	if !strings.Contains(stdout, `"ok": true`) {
		t.Fatalf("restore ok output unexpected: %q", stdout)
	}

	// Unknown subcommand delegates to runSessionEngine.
	if code := RunCLI([]string{"history", "--json"}, "v1.2.3", engine, ownerFactory); code != 7 {
		t.Fatalf("RunCLI(history) = %d, want 7", code)
	}
	if strings.Join(delegated, " ") != "db history --json" {
		t.Fatalf("delegated args = %v, want [db history --json]", delegated)
	}

	// Close pooled DBs created in temp roots before TempDir cleanup.
	for _, r := range []string{root, restoreRoot} {
		if p, err := storage.ResolvePaths(r, r); err == nil {
			if db, err := storage.Open(p.Home, storage.Options{HomeDir: p.Home, DataDir: p.Data}); err == nil {
				_ = db.Close()
			}
		}
	}
}
