package term

import (
	"os"
	"path/filepath"
	"slices"
	"testing"

	agentexecution "github.com/ybz21/Roami/internal/agent/execution"
	"github.com/ybz21/Roami/internal/session/driver"
	apidriver "github.com/ybz21/Roami/internal/session/driver/api"
	runtime "github.com/ybz21/Roami/internal/terminal/tmux"
)

func TestTermDriverExposesAllSixCLIAdaptersAndCoexistsWithAPIDriver(t *testing.T) {
	binDir := t.TempDir()
	t.Setenv("HOME", t.TempDir())
	t.Setenv("PATH", binDir)
	for _, bin := range []string{"claude", "codex", "mcode"} {
		if err := os.WriteFile(filepath.Join(binDir, bin), []byte("#!/bin/sh\nexit 0\n"), 0700); err != nil {
			t.Fatal(err)
		}
	}

	svc := agentexecution.Service{Runtime: runtime.Runtime{HomeDir: t.TempDir(), DataDir: t.TempDir()}}
	td := New(svc)
	ad := apidriver.New()

	if td.Mode() != driver.ModeTerm {
		t.Fatalf("mode=%q want %q", td.Mode(), driver.ModeTerm)
	}
	wantAdapters := []string{"antigravity", "claude", "codex", "mcode", "opencode", "pi"}
	if got := td.Adapters(); !slices.Equal(got, wantAdapters) {
		t.Fatalf("adapters=%v want %v", got, wantAdapters)
	}
	desc := td.Descriptor()
	if !desc.Capabilities.RequiresTerminal || !desc.Capabilities.ResidentTUI || desc.Capabilities.SupportsModelLoop {
		t.Fatalf("unexpected term descriptor capabilities: %+v", desc.Capabilities)
	}

	reg := driver.NewRegistry()
	reg.MustRegister(td)
	reg.MustRegister(ad)

	for _, kind := range wantAdapters {
		mode, err := reg.ModeForExecutor(kind)
		if err != nil || mode != driver.ModeTerm {
			t.Fatalf("executor %q resolved to mode=%q err=%v", kind, mode, err)
		}
	}
	if mode, err := reg.ModeForExecutor("native"); err != nil || mode != driver.ModeAPI {
		t.Fatalf("native resolved to mode=%q err=%v", mode, err)
	}

	byKind := map[string]driver.ExecutorDescriptor{}
	for _, item := range td.Executors() {
		byKind[item.Kind] = item
	}
	if !byKind["claude"].Installed || !byKind["codex"].Installed || !byKind["mcode"].Installed || byKind["pi"].Installed {
		t.Fatalf("unexpected installation observation: %+v", byKind)
	}
	if status, err := td.Status("missing-key"); err != nil || status.State != "not_started" {
		t.Fatalf("Status delegation failed: %+v %v", status, err)
	}
}
