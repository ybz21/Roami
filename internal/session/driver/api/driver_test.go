package api

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/ybz21/Roami/internal/session/driver"
	"github.com/ybz21/Roami/internal/storage"
)

func TestAPIDriverContract(t *testing.T) {
	d := New()
	if d.Mode() != driver.ModeAPI {
		t.Fatalf("mode=%q want %q", d.Mode(), driver.ModeAPI)
	}
	desc := d.Descriptor()
	if desc.Mode != driver.ModeAPI || desc.Name != "roami-native" || desc.Capabilities.RequiresTerminal || !desc.Capabilities.SupportsModelLoop || !desc.Capabilities.GatewayRouted {
		t.Fatalf("unexpected API driver descriptor: %+v", desc)
	}
	if !d.SupportsExecutor("native") || !d.SupportsExecutor("roami") || d.SupportsExecutor("claude") {
		t.Fatal("unexpected executor support matrix")
	}
	execs := d.Executors()
	if len(execs) != 1 || execs[0].Kind != KindNative || execs[0].DriverMode != driver.ModeAPI || !execs[0].Installed || !execs[0].Tracked {
		t.Fatalf("unexpected API executors: %+v", execs)
	}
}

func TestAPIDriverRuntimeBridgeAndReadyProbe(t *testing.T) {
	home, data := t.TempDir(), t.TempDir()
	paths, err := storage.ResolvePaths(home, data)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := paths.Ensure(); err != nil {
		t.Fatal(err)
	}
	bridge, err := New(Options{HomeDir: home, DataDir: data}).ResolveRuntime()
	if err != nil {
		t.Fatalf("ResolveRuntime failed: %v", err)
	}
	if bridge.Paths.Socket == "" || bridge.Transport == nil {
		t.Fatalf("incomplete runtime bridge: %+v", bridge)
	}

	sock := filepath.Join(t.TempDir(), "agent.sock")
	ln, err := net.Listen("unix", sock)
	if err != nil {
		t.Fatal(err)
	}
	defer ln.Close()
	srv := &http.Server{Handler: http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/v1/status" && r.Header.Get("X-Roami-Owner") == "local" {
			w.WriteHeader(http.StatusOK)
			return
		}
		w.WriteHeader(http.StatusNotFound)
	})}
	go func() { _ = srv.Serve(ln) }()
	defer srv.Close()

	if !ProbeReady(context.Background(), sock) {
		t.Fatal("ProbeReady returned false for healthy UDS runtime")
	}
	if ProbeReady(context.Background(), "") {
		t.Fatal("empty socket reported ready")
	}
}

type stubWorkspacePort struct {
	writerRoot string
}

func (p stubWorkspacePort) PrepareWorkspace(_ context.Context, spec driver.NativeHoldSpec, _ string) (Workspace, error) {
	return Workspace{ID: "ws-test-1", Directory: spec.Directory}, nil
}

func (stubWorkspacePort) PreparationCode(error) string { return "WORKSPACE_PREPARATION_FAILED" }

func (p stubWorkspacePort) ClaimWorkspace(_ context.Context, _, launchKey string) (func(), error) {
	if err := os.MkdirAll(p.writerRoot, 0700); err != nil {
		return nil, err
	}
	if err := writeAtomicJSON(filepath.Join(p.writerRoot, "writer.json"), struct {
		Key string `json:"key"`
	}{launchKey}); err != nil {
		return nil, err
	}
	return func() {}, nil
}

func (stubWorkspacePort) WorkspaceClaimResult(err error) any {
	return NativeResult{State: "failed", Summary: err.Error(), ExitCode: -1}
}

func (p stubWorkspacePort) LockWorkspaceWriter(context.Context, string) (string, func(), error) {
	return p.writerRoot, func() {}, nil
}

func (stubWorkspacePort) WriteReceipt(dir string, receipt any) error {
	return writeAtomicJSON(filepath.Join(dir, "receipt.json"), receipt)
}

func TestAPIDriverHoldAndReconcileLifecycle(t *testing.T) {
	dataDir := t.TempDir()
	workDir := t.TempDir()
	writerRoot := filepath.Join(dataDir, "writer")
	d := New(Options{DataDir: dataDir, Workspace: stubWorkspacePort{writerRoot: writerRoot}})

	inR, inW := io.Pipe()
	outR, outW := io.Pipe()
	defer inR.Close()
	defer outR.Close()

	spec := driver.NativeHoldSpec{Key: "api-hold-ok", Executor: KindNative, Directory: workDir, TimeoutSeconds: 15}
	done := make(chan error, 1)
	go func() {
		done <- d.Hold(context.Background(), spec, json.NewDecoder(inR), outW)
		outW.Close()
	}()
	dec := json.NewDecoder(outR)
	var receipt NativeReceipt
	if err := dec.Decode(&receipt); err != nil || receipt.State != "native_running" || receipt.Workspace == nil {
		t.Fatalf("unexpected hold receipt: %+v %v", receipt, err)
	}
	if err := json.NewEncoder(inW).Encode(map[string]any{"state": "succeeded", "stopped": true}); err != nil {
		t.Fatal(err)
	}
	var ack map[string]bool
	if err := dec.Decode(&ack); err != nil || !ack["released"] {
		t.Fatalf("unexpected release ack: %+v %v", ack, err)
	}
	if err := <-done; err != nil {
		t.Fatalf("Hold returned error: %v", err)
	}

	// Abandoned hold can be reconciled with valid stop evidence and never promotes to succeeded.
	inR2, inW2 := io.Pipe()
	outR2, outW2 := io.Pipe()
	defer inR2.Close()
	defer outR2.Close()
	spec2 := driver.NativeHoldSpec{Key: "api-hold-abandoned", Executor: KindNative, Directory: workDir, TimeoutSeconds: 15}
	done2 := make(chan error, 1)
	go func() {
		done2 <- d.Hold(context.Background(), spec2, json.NewDecoder(inR2), outW2)
		outW2.Close()
	}()
	var receipt2 NativeReceipt
	if err := json.NewDecoder(outR2).Decode(&receipt2); err != nil {
		t.Fatal(err)
	}
	inW2.Close()
	if err := <-done2; err == nil || err.Error() != "NATIVE_WORKSPACE_OUTCOME_UNKNOWN" {
		t.Fatalf("abandoned hold returned unexpected err: %v", err)
	}
	proof := driver.NativeStopConfirmation{Stopped: true, EvidenceSHA256: strings.Repeat("b", 64)}
	rec, err := d.Reconcile(context.Background(), spec2.Key, proof)
	if err != nil || !rec.Released || !rec.InputStopped || rec.Reused || rec.WorkspaceID != "ws-test-1" {
		t.Fatalf("Reconcile failed: %+v %v", rec, err)
	}
	reused, err := d.Reconcile(context.Background(), spec2.Key, proof)
	if err != nil || !reused.Reused {
		t.Fatalf("idempotent Reconcile failed: %+v %v", reused, err)
	}
}

func TestRuntimeClientCreateSessionRetriesWithoutEnvOnLegacy422(t *testing.T) {
	home, data := t.TempDir(), t.TempDir()
	paths, err := storage.ResolvePaths(home, data)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := paths.Ensure(); err != nil {
		t.Fatal(err)
	}
	client := NewRuntimeClient(home, data)
	bridge, err := client.driver.ResolveRuntime()
	if err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Dir(bridge.Paths.Socket), 0o700); err != nil {
		t.Fatal(err)
	}
	ln, err := net.Listen("unix", bridge.Paths.Socket)
	if err != nil {
		t.Fatal(err)
	}
	defer ln.Close()

	var attempts []map[string]any
	alwaysFail := false
	srv := &http.Server{Handler: http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var body map[string]any
		if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
			w.WriteHeader(http.StatusBadRequest)
			return
		}
		attempts = append(attempts, body)
		if alwaysFail {
			w.WriteHeader(http.StatusUnprocessableEntity)
			_ = json.NewEncoder(w).Encode(map[string]any{"error": map[string]any{"code": "INVALID_REQUEST", "message": "body.task: too long"}})
			return
		}
		if _, hasEnv := body["env"]; hasEnv {
			w.WriteHeader(http.StatusUnprocessableEntity)
			_ = json.NewEncoder(w).Encode(map[string]any{"error": map[string]any{"code": "INVALID_REQUEST"}})
			return
		}
		w.WriteHeader(http.StatusAccepted)
		_ = json.NewEncoder(w).Encode(map[string]any{
			"data": map[string]any{"nativeSessionId": "ns-legacy-1", "taskId": "task-legacy-1"},
		})
	})}
	go func() { _ = srv.Serve(ln) }()
	defer srv.Close()

	created, err := client.CreateSession(context.Background(), CreateSessionInput{
		RequestKey: "lifecycle:legacy-env-test",
		Title:      "codes",
		Directory:  "/tmp/work",
		Env:        map[string]string{"ROAMI_SESSION": "2026-1220-1905-zpow"},
	})
	if err != nil {
		t.Fatalf("CreateSession failed on legacy 422 fallback: %v", err)
	}
	if created.AgentUUID != "ns-legacy-1" || created.TaskID != "task-legacy-1" {
		t.Fatalf("unexpected created session: %+v", created)
	}
	if len(attempts) != 2 {
		t.Fatalf("expected 2 attempts (with env, then without env), got %d", len(attempts))
	}
	if _, hasEnv := attempts[0]["env"]; !hasEnv {
		t.Fatalf("first attempt should include env: %+v", attempts[0])
	}
	if _, hasEnv := attempts[1]["env"]; hasEnv {
		t.Fatalf("retry attempt must omit env: %+v", attempts[1])
	}

	alwaysFail = true
	_, err = client.CreateSession(context.Background(), CreateSessionInput{
		RequestKey: "lifecycle:real-422-test",
		Title:      "codes",
		Env:        map[string]string{"ROAMI_SESSION": "2026-1220-1905-zpow"},
	})
	var apiErr *RuntimeAPIError
	if !errors.As(err, &apiErr) || apiErr.Code != "INVALID_REQUEST" || !strings.Contains(apiErr.Message, "body.task") {
		t.Fatalf("expected structured 422 error when non-env validation fails, got %v", err)
	}
}
