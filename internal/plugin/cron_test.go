package plugin

import (
	"encoding/json"
	"errors"
	"testing"
	"time"

	"github.com/ybz21/Roami/internal/cron"
	"github.com/ybz21/Roami/internal/terminal/tmux"
	"github.com/ybz21/Roami/pkg/plugin/manifest"
	"github.com/ybz21/Roami/pkg/plugin/rpc"
)

func TestBuiltinCronRPCSharesNativeJobs(t *testing.T) {
	dir := t.TempDir()
	env := NewEnv(runtime.Runtime{HomeDir: dir, DataDir: dir, Now: time.Now})
	service, err := cron.Open(dir, dir, "")
	if err != nil {
		t.Fatal(err)
	}
	h := HostAPI{Env: env, Plugin: RegisteredPlugin{Manifest: Manifest{ID: cronPluginID, Runtime: manifest.Runtime{Kind: "builtin"}}}}
	call := func(command string, args map[string]string) (any, error) {
		raw, _ := json.Marshal(map[string]any{"command": command, "args": args})
		return h.Handle("roam/builtin.cron", raw)
	}
	if _, err := call("add", map[string]string{"name": "legacy", "action": "exec", "command": "printf report", "cron": "0 9 * * *", "timezone": "UTC", "enabled": "false"}); err != nil {
		t.Fatal(err)
	}
	if _, err := call("add", map[string]string{"name": "legacy", "action": "exec", "command": "printf updated", "cron": "0 10 * * *"}); err != nil {
		t.Fatal(err)
	}
	job, err := service.Get("legacy")
	if err != nil || job.Enabled || job.Command != "printf updated" || job.Timezone != "UTC" {
		t.Fatalf("native job %+v %v", job, err)
	}
	if _, err := call("run", map[string]string{"name": "legacy"}); err != nil {
		t.Fatal(err)
	}
	runs, err := service.Runs("legacy", 1)
	if err != nil || len(runs) != 1 || runs[0].Output != "updated" {
		t.Fatalf("native history %+v %v", runs, err)
	}
	if _, err := call("tick", map[string]string{"names": `["legacy","missing"]`}); !errors.Is(err, cron.ErrNotFound) {
		t.Fatalf("unknown scope: %v", err)
	}
	if _, err := call("tick", map[string]string{"names": "legacy,other"}); err == nil {
		t.Fatal("legacy requires JSON array scope")
	}
	h.Plugin.Manifest.Runtime.Kind = "exec"
	_, err = call("list", nil)
	var rpcError *rpc.Error
	if !errors.As(err, &rpcError) || rpcError.Code != rpc.CodePermissionDenied {
		t.Fatalf("non-builtin plugin allowed: %v", err)
	}
}
