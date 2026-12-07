package croncli

import (
	"bytes"
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/ybz21/Roami/internal/cli/instance"
	"github.com/ybz21/Roami/internal/cron"
)

func TestCommandsShareInstanceLedger(t *testing.T) {
	home, data := t.TempDir(), t.TempDir()
	t.Setenv("ROAMI_HOME", home)
	t.Setenv("ROAMI_DATA", "")
	t.Setenv("ROAMI_DATA_DIR", data)
	t.Setenv("ROAMI_DATABASE_DIR", "")
	t.Setenv("ROAMI_BACKUP_DIR", "")
	t.Setenv("ROAMI_CONFIG", filepath.Join(home, "config.yaml"))

	call := func(code int, args ...string) map[string]any {
		t.Helper()
		var stdout, stderr bytes.Buffer
		status := run(context.Background(), args, &stdout, &stderr)
		if status != code {
			t.Fatalf("cron %v returned %d, want %d: %s", args, status, code, &stderr)
		}
		if code != 0 {
			if stderr.Len() == 0 || stdout.Len() != 0 {
				t.Fatalf("cron %v: stdout=%q stderr=%q", args, &stdout, &stderr)
			}
			return nil
		}
		var response map[string]any
		if err := json.Unmarshal(stdout.Bytes(), &response); err != nil {
			t.Fatalf("cron %v: %v; %s", args, err, &stdout)
		}
		return response
	}
	if status := call(0, "status", "--json"); status["running"] != false {
		t.Fatalf("status: %v", status)
	}
	if _, err := os.Stat(filepath.Join(data, "database", "meta.db")); err != nil {
		t.Fatal(err)
	}
	job := call(0, "add", "--name", "report", "--cron", "0 9 * * *", "--tz", "UTC", "--action", "exec", "--command", "printf report", "--disabled", "--json")
	if job["timezone"] != "UTC" || job["enabled"] != false {
		t.Fatalf("job: %v", job)
	}
	for _, alias := range []string{"list", "ls"} {
		if list := call(0, alias, "--json"); list["count"] != float64(1) {
			t.Fatalf("list: %v", list)
		}
	}
	if preview := call(0, "preview", "0 9 * * *", "--tz=Asia/Shanghai", "--count", "2", "--json"); len(preview["next"].([]any)) != 2 {
		t.Fatalf("preview: %v", preview)
	}
	run := call(0, "run", "report", "--json")["result"].(map[string]any)
	if run["trigger"] != "manual" || run["output"] != "report" {
		t.Fatalf("run: %v", run)
	}
	if history := call(0, "runs", "report", "--limit", "1", "--json"); history["count"] != float64(1) {
		t.Fatalf("runs: %v", history)
	}
	call(0, "enable", "report", "--json")
	call(0, "disable", "--name", "report", "--json")
	for _, scope := range []string{"report", `["report"]`} {
		if tick := call(0, "tick", "--names", scope, "--json"); tick["count"] != float64(0) {
			t.Fatalf("tick: %v", tick)
		}
	}
	call(2, "run", "report", "--unexpected")
	call(1, "tick", "--name", "missing")
	call(0, "remove", "report", "--json")
	call(1, "runs", "report")
	t.Setenv("ROAMI_DATABASE_DIR", "")
	t.Setenv("ROAMI_BACKUP_DIR", "")
	rest, err := instance.ParsePaths([]string{"--data-dir", t.TempDir(), "cron", "ls", "--json"})
	if err != nil || strings.Join(rest, " ") != "cron ls --json" {
		t.Fatalf("instance args: %v %v", rest, err)
	}
	if list := call(0, rest[1:]...); list["count"] != float64(0) {
		t.Fatalf("explicit instance did not isolate the list: %v", list)
	}
}

func TestInvalidArgumentsDoNotOpenAnInstance(t *testing.T) {
	root := filepath.Join(t.TempDir(), "untouched")
	t.Setenv("ROAMI_HOME", root)
	t.Setenv("ROAMI_DATA", root)
	for _, args := range [][]string{
		{"add"}, {"preview", "0 9 * * *", "--count", "21"}, {"tick", "--names", "["},
		{"enable"}, {"remove", "a", "b"}, {"status", "--limit", "2"}, {"unknown"},
	} {
		var output, errs bytes.Buffer
		if code := run(context.Background(), args, &output, &errs); code != 2 || output.Len() != 0 || errs.Len() == 0 {
			t.Errorf("%v: %d %q %q", args, code, &output, &errs)
		}
	}
	if _, err := os.Stat(root); !os.IsNotExist(err) {
		t.Fatalf("invalid command touched %s", root)
	}
}

func TestPreviewDoesNotOpenAnInstance(t *testing.T) {
	root := filepath.Join(t.TempDir(), "untouched")
	t.Setenv("ROAMI_HOME", root)
	t.Setenv("ROAMI_DATA", root)
	t.Setenv("ROAMI_DATABASE_DIR", filepath.Join(root, "database"))
	t.Setenv("ROAMI_BACKUP_DIR", filepath.Join(root, "backups"))

	var out, stderr bytes.Buffer
	args := []string{"preview", "0 9 * * *", "--tz", "UTC", "--count", "2"}
	if code := run(context.Background(), append(args, "--json"), &out, &stderr); code != 0 {
		t.Fatalf("preview returned %d: %s", code, &stderr)
	}
	var preview cron.PreviewResult
	if err := json.Unmarshal(out.Bytes(), &preview); err != nil || len(preview.Next) != 2 {
		t.Fatalf("preview JSON: %s (%v)", &out, err)
	}
	out.Reset()
	if code := run(context.Background(), args, &out, &stderr); code != 0 || len(strings.Split(strings.TrimSpace(out.String()), "\n")) != 2 {
		t.Fatalf("preview text: %d, %q, %q", code, &out, &stderr)
	}
	out.Reset()
	if code := run(context.Background(), []string{"preview", "invalid"}, &out, &stderr); code != 1 || stderr.Len() == 0 || out.Len() != 0 {
		t.Fatalf("invalid expression: %d, %q, %q", code, &out, &stderr)
	}
	if _, err := os.Stat(root); !os.IsNotExist(err) {
		t.Fatalf("preview touched instance storage: %v", err)
	}
}
