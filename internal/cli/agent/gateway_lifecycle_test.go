package agent

import (
	"net/http"
	"os"
	"path/filepath"
	"testing"

	agentruntime "github.com/ybz21/Roami/internal/agent/runtime"
	"github.com/ybz21/Roami/internal/cli/agent/daemon"
	"github.com/ybz21/Roami/internal/modelgateway"
	"github.com/ybz21/Roami/internal/storage"
)

func setupIsolatedGatewayEnv(t *testing.T) agentruntime.Paths {
	t.Helper()
	root := t.TempDir()
	t.Setenv("ROAMI_HOME", root)
	t.Setenv("ROAMI_DATA", root)
	t.Setenv("ROAMI_DATABASE_DIR", "")
	t.Setenv("ROAMI_BACKUP_DIR", "")
	t.Setenv("ROAMI_AGENT_RUNTIME", filepath.Join(root, "missing-agent-runtime"))

	db, err := storage.Open(root, storage.Options{HomeDir: root, DataDir: root})
	if err != nil {
		t.Fatalf("storage.Open: %v", err)
	}
	_ = db.Close()

	paths, err := agentruntime.Resolve("", "")
	if err != nil {
		t.Fatalf("agentruntime.Resolve: %v", err)
	}
	return paths
}

func TestStartGatewayIndependentOfAgentRuntime(t *testing.T) {
	paths := setupIsolatedGatewayEnv(t)

	stopGateway, err := StartGateway()
	if err != nil {
		t.Fatalf("StartGateway: %v", err)
	}
	t.Cleanup(stopGateway)

	gwSocket := modelgateway.Socket(paths.Socket)
	if _, err := daemon.Request(gwSocket, "GET", "/v1/model-gateway/settings", nil); err != nil {
		t.Fatalf("gateway request before supervisor attempt: %v", err)
	}

	stopAgent, err := (Build{}).StartSupervisor()
	if err == nil {
		stopAgent()
		t.Fatal("StartSupervisor succeeded despite missing agent-runtime")
	}

	if _, err := daemon.Request(gwSocket, "GET", "/v1/model-gateway/settings", nil); err != nil {
		t.Fatalf("gateway request after supervisor failure: %v", err)
	}

	stopGateway()
	if _, err := daemon.Request(gwSocket, "GET", "/v1/model-gateway/settings", nil); err == nil {
		t.Fatal("gateway still responded after stopGateway")
	}
}

func TestStartGatewaySkipsWhenManuallyManagedRuntimeActive(t *testing.T) {
	paths := setupIsolatedGatewayEnv(t)
	if err := os.MkdirAll(filepath.Dir(paths.Socket), 0o700); err != nil {
		t.Fatalf("mkdir socket dir: %v", err)
	}
	startUpgradeTestSocket(t, paths.Socket, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/v1/status" {
			w.WriteHeader(http.StatusOK)
			_, _ = w.Write([]byte(`{"data":{"managed":false}}`))
			return
		}
		w.WriteHeader(http.StatusNotFound)
	}))

	stopGateway, err := StartGateway()
	if err != nil {
		t.Fatalf("StartGateway with active manual runtime: %v", err)
	}
	defer stopGateway()

	if _, err := os.Stat(modelgateway.Socket(paths.Socket)); !os.IsNotExist(err) {
		t.Fatalf("StartGateway created gateway socket while manual runtime was active: err=%v", err)
	}
}
