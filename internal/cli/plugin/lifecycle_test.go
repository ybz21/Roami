package plugincmd

import (
	"errors"
	"io"
	"os"
	"path/filepath"
	"slices"
	"testing"
	"time"

	"github.com/ybz21/Roami/internal/plugin"
	"github.com/ybz21/Roami/internal/terminal/tmux"
)

func TestBuiltinLifecycleCommandsAreDenied(t *testing.T) {
	env := lifecycleTestEnv(t)
	store, err := openStore(env)
	if err != nil {
		t.Fatal(err)
	}
	for _, id := range []string{"roam.cron", "roam.host-monitor", "roam.im-bridge", "roam.keepalive", "roam.review-mesh"} {
		t.Run(id, func(t *testing.T) {
			if err := env.SaveConfig(id, map[string]string{"fixture": "retained"}); err != nil {
				t.Fatal(err)
			}
			for _, args := range [][]string{{"disable", id}, {"uninstall", id}, {"uninstall", "--purge", id}} {
				if err := Run(env.RT, args, io.Discard); !errors.Is(err, plugin.ErrBuiltinPluginProtected) {
					t.Fatalf("%v: %v", args, err)
				}
			}
			cfg, err := env.LoadConfig(id)
			if err != nil || cfg["fixture"] != "retained" {
				t.Fatalf("config changed after purge: %v (%v)", cfg, err)
			}
			p, err := store.Get(id)
			if err != nil || !p.Enabled {
				t.Fatalf("builtin is unavailable: %+v (%v)", p, err)
			}
			rows, err := env.AuditTail(id, 10)
			if err != nil {
				t.Fatal(err)
			}
			var actions []string
			for _, row := range rows {
				if row.Decision != "denied" {
					t.Errorf("audit decision = %q for %s", row.Decision, row.Action)
				}
				actions = append(actions, row.Action)
			}
			if !slices.Equal(actions, []string{"plugin.uninstall", "plugin.uninstall", "plugin.disable"}) {
				t.Fatalf("audit actions = %v", actions)
			}
		})
	}
}

func TestExternalLifecycleCommands(t *testing.T) {
	env := lifecycleTestEnv(t)
	store, err := openStore(env)
	if err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct {
		kind  string
		purge bool
	}{{"node", false}, {"exec", true}} {
		t.Run(tc.kind, func(t *testing.T) {
			id := "example." + tc.kind
			m := plugin.Manifest{ID: id, Publisher: "example", Name: tc.kind, Version: "1.0.0", Runtime: plugin.Runtime{Kind: tc.kind}}
			dir := filepath.Join(env.InstalledRoot(), id, m.Version)
			if err := os.MkdirAll(dir, 0o700); err != nil {
				t.Fatal(err)
			}
			if err := store.InstallExternal(m, dir); err != nil {
				t.Fatal(err)
			}
			if err := env.SaveConfig(id, map[string]string{"fixture": "external"}); err != nil {
				t.Fatal(err)
			}
			for _, verb := range []string{"enable", "disable"} {
				if err := Run(env.RT, []string{verb, id}, io.Discard); err != nil {
					t.Fatal(err)
				}
				p, err := store.Get(id)
				if err != nil || p.Enabled != (verb == "enable") {
					t.Fatalf("%s: enabled=%v (%v)", verb, p.Enabled, err)
				}
			}
			args := []string{"uninstall", id}
			if tc.purge {
				args = append(args, "--purge")
			}
			if err := Run(env.RT, args, io.Discard); err != nil {
				t.Fatal(err)
			}
			if _, err := store.Get(id); err == nil {
				t.Fatal("external plugin is still registered")
			}
			if _, err := os.Stat(dir); !os.IsNotExist(err) {
				t.Fatalf("install directory was not deleted: %v", err)
			}
			if _, err := os.Stat(env.StorageDir(id)); (tc.purge && !os.IsNotExist(err)) || (!tc.purge && err != nil) {
				t.Fatalf("storage after purge=%v: %v", tc.purge, err)
			}
		})
	}
}

func lifecycleTestEnv(t *testing.T) plugin.Env {
	t.Helper()
	root := t.TempDir()
	t.Setenv("ROAMI_DATABASE_DIR", filepath.Join(root, "database"))
	t.Setenv("ROAMI_BACKUP_DIR", filepath.Join(root, "backups"))
	return plugin.NewEnv(runtime.Runtime{HomeDir: filepath.Join(root, "home"), DataDir: filepath.Join(root, "data"), Now: time.Now})
}
