package api

import (
	"context"
	"net"
	"net/http"
	"path/filepath"
	"testing"

	"github.com/ybz21/Roami/internal/session/driver"
	metadb "github.com/ybz21/Roami/internal/storage"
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

func TestAPIDriverRuntimeBridgeAndHealthProbe(t *testing.T) {
	home, data := t.TempDir(), t.TempDir()
	paths, err := metadb.ResolvePaths(home, data)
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
		if r.URL.Path == "/health" {
			w.WriteHeader(http.StatusOK)
			return
		}
		w.WriteHeader(http.StatusNotFound)
	})}
	go func() { _ = srv.Serve(ln) }()
	defer srv.Close()

	if err := ProbeHealth(context.Background(), sock); err != nil {
		t.Fatalf("ProbeHealth failed: %v", err)
	}
	if err := ProbeHealth(context.Background(), ""); err == nil {
		t.Fatal("empty socket accepted")
	}
}
