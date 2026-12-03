package agent

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"testing"
	"time"

	sessionbackend "github.com/ybz21/Roami/internal/session/backend"
	sessionipc "github.com/ybz21/Roami/internal/session/ipc"
)

func TestOriginalNotifierAndLifecycleFailIndependently(t *testing.T) {
	fixture := t.TempDir()
	build := exec.Command("go", "build", "-o", fixture+string(os.PathSeparator), "./cmd/roami", "./cmd/roami-term")
	build.Dir = "../../.."
	if out, err := build.CombinedOutput(); err != nil {
		t.Fatalf("build session fixture: %v %s", err, out)
	}
	for _, scenario := range []string{"success", "original-fails", "storage-fails"} {
		t.Run(scenario, func(t *testing.T) {
			root := t.TempDir()
			const launcher = "../../../scripts/dev/isolated-roami.sh"
			if out, err := exec.Command(launcher, root, "true").CombinedOutput(); err != nil {
				t.Fatalf("initialize isolated fixture: %v %s", err, out)
			}
			t.Cleanup(func() {
				if out, err := exec.Command(launcher, root, "--stop").CombinedOutput(); err != nil {
					t.Errorf("clean up isolated fixture: %v %s", err, out)
				}
			})
			notifier := filepath.Join(root, "notifier")
			script := "#!/bin/sh\nprintf '%s' \"$1\" > '" + filepath.Join(root, "notified") + "'\n"
			if scenario == "original-fails" {
				script += "exit 1\n"
			}
			if err := os.WriteFile(notifier, []byte(script), 0700); err != nil {
				t.Fatal(err)
			}
			data, _ := json.Marshal([]string{notifier})
			digest := sha256.Sum256(data)
			directory := filepath.Join(root, "agents", "codex-notifiers")
			if err := os.MkdirAll(directory, 0700); err != nil {
				t.Fatal(err)
			}
			chain := filepath.Join(directory, hex.EncodeToString(digest[:])+".json")
			if err := os.WriteFile(chain, data, 0600); err != nil {
				t.Fatal(err)
			}
			if scenario == "storage-fails" {
				if err := os.WriteFile(filepath.Join(root, "database"), []byte("fixture blocker"), 0600); err != nil {
					t.Fatal(err)
				}
			}
			notification := `{"hook_event_name":"SessionStart","session_id":"fixture-provider"}`
			status, callbackLog := filepath.Join(root, "status"), filepath.Join(root, "callback.log")
			probe := filepath.Join(root, "retired-terminal")
			marker := filepath.Join(root, "retired-terminal-invoked")
			if err := os.WriteFile(probe, []byte("#!/bin/sh\ntouch "+marker+"\n"), 0700); err != nil {
				t.Fatal(err)
			}
			callback := fmt.Sprintf("%q agent execution notify --executor codex --chain %q --notification '%s' --tmux-bin %q > %q 2>&1\nprintf '%%s' \"$?\" > %q\n",
				filepath.Join(fixture, "roami"), chain, notification, probe, callbackLog, status)
			ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
			defer cancel()
			host := sessionipc.NewManager(root, filepath.Join(fixture, "roami-term"), "")
			defer host.Close()
			router, err := host.Router(ctx)
			if err != nil {
				t.Fatal(err)
			}
			_, err = router.Create(ctx, sessionbackend.CreateSpec{
				SessionID: "notifier-fixture", Dir: root, Exe: "/bin/sh", Args: []string{"-c", callback},
				Env: []string{"ROAMI_HOME=" + root, "ROAMI_DATA=" + root, "ROAMI_DATABASE_DIR=" + filepath.Join(root, "database"),
					"ROAMI_BACKUP_DIR=" + filepath.Join(root, "backups"), "ROAMI_CONFIG=" + filepath.Join(root, "config.yaml")},
			})
			if err != nil {
				t.Fatal(err)
			}
			var result []byte
			for ctx.Err() == nil && len(result) == 0 {
				result, _ = os.ReadFile(status)
				time.Sleep(20 * time.Millisecond)
			}
			if len(result) == 0 || (string(result) == "0") != (scenario == "success") {
				log, _ := os.ReadFile(callbackLog)
				t.Fatalf("unexpected status %q: %s", result, log)
			}
			if _, err := os.Stat(marker); !os.IsNotExist(err) {
				t.Fatalf("retired callback executable was invoked: %v", err)
			}
			received, err := os.ReadFile(filepath.Join(root, "notified"))
			if err != nil || string(received) != notification {
				t.Fatal("original notifier lost its event")
			}
			states, _ := filepath.Glob(filepath.Join(root, "agents", "session-lifecycle", "*", "state.json"))
			if err != nil {
				t.Fatal(err)
			}
			if scenario != "storage-fails" && len(states) != 1 {
				t.Fatal("original notifier failure suppressed lifecycle observation")
			}
		})
	}
}
