package agent

import (
	"encoding/json"
	"os"
	"path/filepath"
	"slices"
	"testing"

	agentexecution "github.com/ybz21/Roami/internal/agent/execution"
	sessiondriver "github.com/ybz21/Roami/internal/session/driver"
	apidriver "github.com/ybz21/Roami/internal/session/driver/api"
	runtime "github.com/ybz21/Roami/internal/terminal/tmux"
)

func TestProductionDriverRegistryCatalogAndRouting(t *testing.T) {
	binDir := t.TempDir()
	t.Setenv("HOME", t.TempDir())
	t.Setenv("PATH", binDir)
	for _, bin := range []string{"claude", "codex", "agy", "mcode"} {
		if err := os.WriteFile(filepath.Join(binDir, bin), []byte("#!/bin/sh\nexit 0\n"), 0700); err != nil {
			t.Fatal(err)
		}
	}

	service := agentexecution.Service{Runtime: runtime.Runtime{HomeDir: t.TempDir(), DataDir: t.TempDir()}}
	registry, _ := agentSessionDrivers(service)

	// Verify routing across both driver modes on the production CLI registry.
	if apiDriver, err := registry.ResolveAPI(apidriver.KindNative); err != nil || apiDriver.Mode() != sessiondriver.ModeAPI {
		t.Fatalf("ResolveAPI(native) failed: %v", err)
	}
	if _, err := registry.ResolveAPI("claude"); err == nil {
		t.Fatal("ResolveAPI accepted a term-mode executor")
	}
	for _, kind := range []string{"antigravity", "claude", "codex", "mcode", "opencode", "pi"} {
		mode, err := registry.ModeForExecutor(kind)
		if err != nil || mode != sessiondriver.ModeTerm {
			t.Fatalf("executor %q resolved to mode=%q err=%v", kind, mode, err)
		}
	}

	// Verify production registry catalog JSON matches the backward-compatible contract.
	catalog := agentexecution.DiscoverExecutorsFromRegistry(registry)
	raw, err := json.Marshal(catalog)
	if err != nil {
		t.Fatal(err)
	}
	var decoded agentexecution.ExecutorCatalog
	if err := json.Unmarshal(raw, &decoded); err != nil {
		t.Fatal(err)
	}
	if decoded.Version != 1 || len(decoded.Drivers) != 2 {
		t.Fatalf("unexpected catalog envelope: %+v", decoded)
	}
	if decoded.Drivers[0].Mode != sessiondriver.ModeAPI || decoded.Drivers[1].Mode != sessiondriver.ModeTerm {
		t.Fatalf("unexpected driver order: %+v", decoded.Drivers)
	}
	wantTermExecutors := []string{"antigravity", "claude", "codex", "mcode", "opencode", "pi"}
	if !slices.Equal(decoded.Drivers[1].Executors, wantTermExecutors) {
		t.Fatalf("term driver executors=%v want %v", decoded.Drivers[1].Executors, wantTermExecutors)
	}

	byKind := map[string]agentexecution.ExecutorCandidate{}
	for _, candidate := range decoded.Candidates {
		if candidate.Authentication != "unknown" || candidate.Usage != "unknown" {
			t.Fatalf("catalog inferred auth/usage for %q: %+v", candidate.Kind, candidate)
		}
		byKind[candidate.Kind] = candidate
	}
	for _, kind := range wantTermExecutors {
		c, ok := byKind[kind]
		if !ok || c.DriverMode != "term" || !c.ResidentTUI || !c.Persistent || !c.Tracked {
			t.Fatalf("unexpected CLI candidate %q: %+v", kind, c)
		}
	}
	native, ok := byKind["native"]
	if !ok || native.DriverMode != "api" || native.ResidentTUI || native.Interactive || !native.Persistent || !native.GatewayRouted || !native.Installed || !native.Tracked {
		t.Fatalf("unexpected built-in API candidate: %+v", native)
	}
}
