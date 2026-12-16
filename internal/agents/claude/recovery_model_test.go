package claude

import (
	"context"
	"encoding/json"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"testing"

	"github.com/ybz21/Roami/internal/agent/execution/record"
	agentproviders "github.com/ybz21/Roami/internal/agent/providers"
	agentruntime "github.com/ybz21/Roami/internal/agent/runtime"
	"github.com/ybz21/Roami/internal/modelgateway/directory"
	"github.com/ybz21/Roami/internal/modelgateway/httpapi"
	corestorage "github.com/ybz21/Roami/internal/storage"
)

func TestClaudeRecoveryUsesSavedFreeModelWithoutWritingProviderSettings(t *testing.T) {
	root := t.TempDir()
	service := Session{HomeDir: root, DataDir: root}
	storage, err := corestorage.ResolvePaths(service.HomeDir, service.DataDir)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := storage.Ensure(); err != nil {
		t.Fatal(err)
	}
	paths, err := agentruntime.Resolve(storage.Home, storage.Data)
	if err != nil {
		t.Fatal(err)
	}
	socket := httpapi.Socket(paths.Socket)
	if err := os.MkdirAll(filepath.Dir(socket), 0700); err != nil {
		t.Fatal(err)
	}
	listener, err := net.Listen("unix", socket)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { listener.Close() })
	if err := os.Chmod(socket, 0600); err != nil {
		t.Fatal(err)
	}
	const gateway = "http://127.0.0.1:19147"
	const selected = "configured-vision"
	server := &http.Server{Handler: http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
		if req.Method != http.MethodGet || req.Header.Get("X-Roami-Owner") != "local" {
			http.Error(w, "bad request", http.StatusBadRequest)
			return
		}
		switch req.URL.Path {
		case "/v1/model-gateway/models":
			windows := map[string]int{}
			for _, route := range req.URL.Query()["contextRoute"] {
				switch route {
				case selected:
					windows[route] = 262144
				case "quota-model":
					windows[route] = 2000000
				default:
					t.Errorf("unexpected context lookup for %q", route)
				}
			}
			rows := []directory.Row{
				{ID: selected, Configured: true, Enabled: true, Pricing: "confirmed-free", MinKnownContext: windows[selected]},
				{ID: "metered", Configured: true, Enabled: true, Pricing: "metered"},
				{ID: "quota-model", Configured: true, Enabled: true, Pricing: "unknown", ContextWindow: windows["quota-model"]},
				{ID: "unconfigured", Enabled: true, Pricing: "confirmed-free"},
				{ID: "hidden", Configured: true, Enabled: true, GatewayHidden: true, Pricing: "confirmed-free"},
				{ID: "disabled", Configured: true, Pricing: "free-only", FreeOnly: true},
			}
			_ = json.NewEncoder(w).Encode(map[string]any{"data": map[string]any{"models": rows, "revision": "fixture"}})
		case "/v1/model-gateway/catalog":
			_ = json.NewEncoder(w).Encode(map[string]any{"data": map[string]any{
				"baseUrl": gateway, "revision": "fixture",
				"models":            []map[string]string{{"id": selected, "name": "Vision"}, {"id": "quota-model", "name": "Approval"}},
				"qualifiedModelIds": map[string]string{"quota-model": "workbuddy/approval"},
			}})
		default:
			http.NotFound(w, req)
		}
	})}
	go func() { _ = server.Serve(listener) }()
	t.Cleanup(func() { server.Close() })
	ctx := context.Background()
	for _, model := range []string{"metered", "quota-model", "unknown", "unconfigured", "hidden", "disabled", "roami-claude/" + selected} {
		if _, err := service.RecoveryGateway(ctx, model, false); err == nil || err.Error() != "SESSION_RECOVERY_MODEL_NOT_AVAILABLE" {
			t.Fatalf("%s: %v", model, err)
		}
	}
	for _, model := range []string{"metered", "quota-model", selected} {
		if config, err := service.claudeGateway(ctx, model, true); err != nil || config.BaseURL != gateway {
			t.Fatalf("explicit selection of %s: %+v %v", model, config, err)
		}
	}
	for _, model := range []string{"unknown", "unconfigured", "hidden", "disabled"} {
		if _, err := service.claudeGateway(ctx, model, true); err == nil || err.Error() != "SESSION_RECOVERY_MODEL_NOT_AVAILABLE" {
			t.Fatalf("unauthorized selection of %s: %v", model, err)
		}
	}
	profileHome := t.TempDir()
	t.Setenv("CLAUDE_CONFIG_DIR", profileHome)
	t.Setenv("ANTHROPIC_BASE_URL", "")
	store := agentproviders.NewStore(paths.Storage.Data)
	view, err := store.View(ctx, "claude")
	if err != nil {
		t.Fatal(err)
	}
	fixtureKey := "node-test"
	profile, err := store.Save(ctx, "claude", "", agentproviders.ProfileInput{
		Name: "Roami Gateway", BaseURL: gateway, Model: "existing-model", Protocol: "anthropic-messages", AuthMode: "bearer", APIKey: &fixtureKey,
	})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := store.Apply(ctx, "claude", profile.ID, view.Revision); err != nil {
		t.Fatal(err)
	}
	configPath := filepath.Join(profileHome, "settings.json")
	before, err := os.ReadFile(configPath)
	if err != nil {
		t.Fatal(err)
	}
	binding := record.SessionBinding{ProviderHome: profileHome}
	if got, err := service.RecoveryModel(ctx, selected, binding, false); err != nil ||
		got.Primary != "roami-claude/"+selected || got.CompactWindows[got.Primary] != 262144 ||
		got.GatewayURL != gateway+httpapi.ClaudeFreeOnlyPath {
		t.Fatalf("startup routes = %+v, %v", got, err)
	}
	if routes, err := service.RecoveryModel(ctx, "quota-model", binding, true); err != nil ||
		routes.Primary != "roami-claude/workbuddy/approval" || routes.GatewayURL != gateway {
		t.Fatalf("metered recovery routes = %+v, %v", routes, err)
	}
	spec := record.Spec{Executor: "claude", Persistent: true, Model: selected, ClassifierModel: "quota-model"}
	if _, err := service.LaunchRoutes(ctx, spec, binding); err == nil {
		t.Fatal("classifier plan route accepted without explicit opt-in")
	}
	free := spec
	free.ClassifierModel = selected
	t.Setenv("ANTHROPIC_BASE_URL", gateway+httpapi.ClaudeFreeOnlyPath)
	if routes, err := service.LaunchRoutes(ctx, free, binding); err != nil || routes.GatewayURL != gateway+httpapi.ClaudeFreeOnlyPath {
		t.Fatalf("default launch inherited an unrestricted endpoint: %+v (%v)", routes, err)
	}
	spec.AllowMetered = true
	routes, err := service.LaunchRoutes(ctx, spec, binding)
	if err != nil || routes.Primary != "roami-claude/"+selected || routes.Classifier != "roami-claude/workbuddy/approval" ||
		routes.GatewayURL != gateway {
		t.Fatalf("scoped routes = %+v (%v)", routes, err)
	}
	if len(routes.CompactWindows) != 2 || routes.CompactWindows[routes.Primary] != 262144 || routes.CompactWindows[routes.Classifier] != 1000000 {
		t.Fatalf("scoped context windows = %+v", routes.CompactWindows)
	}
	after, err := os.ReadFile(configPath)
	if err != nil || string(after) != string(before) {
		t.Fatal("existing profile settings changed")
	}
	var userProfile map[string]any
	if err := json.Unmarshal(before, &userProfile); err != nil {
		t.Fatal(err)
	}
	userProfile["modelSettings"] = map[string]any{routes.Primary: map[string]int{"autoCompactWindow": 200000}}
	custom, err := json.Marshal(userProfile)
	if err != nil || os.WriteFile(configPath, custom, 0600) != nil {
		t.Fatal("could not configure a smaller window for the fixture", err)
	}
	updated, err := service.LaunchRoutes(ctx, spec, binding)
	if err != nil || updated.CompactWindows[routes.Primary] != 200000 {
		t.Fatalf("explicit smaller context was discarded: %+v (%v)", updated, err)
	}
	t.Setenv("ANTHROPIC_BASE_URL", "http://127.0.0.1:19148")
	if _, err := service.RecoveryModel(ctx, selected, binding, false); err == nil || err.Error() != "SESSION_RECOVERY_GATEWAY_PROFILE_REQUIRED" {
		t.Fatalf("different gateway accepted: %v", err)
	}
	if _, err := service.LaunchRoutes(ctx, spec, binding); err == nil || err.Error() != "SESSION_RECOVERY_GATEWAY_PROFILE_REQUIRED" {
		t.Fatalf("classifier accepted on a foreign gateway: %v", err)
	}
}

func TestClaudeClassifierOptionRequiresManagedLaunch(t *testing.T) {
	for _, spec := range []record.Spec{
		{Executor: "codex", Persistent: true, Model: "main", ClassifierModel: "approval"},
		{Executor: "claude", Model: "main", ClassifierModel: "approval"},
		{Executor: "claude", Persistent: true, ClassifierModel: "approval"},
		{Executor: "claude", Model: "main", AllowMetered: true},
		{Executor: "claude", Persistent: true, Model: "main", ClassifierModel: "approval", SessionID: "existing"},
	} {
		if err := ValidateClassifierLaunch(spec); err == nil {
			t.Fatalf("unexpected classifier launch: %+v", spec)
		}
	}
	if err := ValidateClassifierLaunch(record.Spec{Executor: "claude", Persistent: true, Model: "quota-model", AllowMetered: true}); err != nil {
		t.Fatalf("metered launch without classifier: %v", err)
	}
}
