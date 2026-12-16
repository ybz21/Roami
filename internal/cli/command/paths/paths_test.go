package paths

import (
	"slices"
	"testing"

	agentcommands "github.com/ybz21/Roami/agent-runtime"
	okrcommands "github.com/ybz21/Roami/agent-runtime/src/roami_okr"
)

func TestManagedMergesAgentAndOKRPaths(t *testing.T) {
	got := Managed()
	if len(got) == 0 {
		t.Fatalf("Managed() returned empty map")
	}

	for name, path := range got {
		if name == "" {
			t.Errorf("Managed() contains empty command name")
		}
		if len(path) == 0 {
			t.Errorf("Managed()[%q] has empty path slice", name)
		}
		for _, seg := range path {
			if seg == "" {
				t.Errorf("Managed()[%q] contains empty path segment: %v", name, path)
			}
		}
	}

	// Verify all agent-runtime paths are included (unless overridden by okrcommands).
	okr := okrcommands.Paths()
	for name, want := range agentcommands.Paths() {
		if _, overridden := okr[name]; overridden {
			continue
		}
		if !slices.Equal(got[name], want) {
			t.Errorf("Managed()[%q] = %v, want %v", name, got[name], want)
		}
	}
	for name, want := range okr {
		if !slices.Equal(got[name], want) {
			t.Errorf("Managed()[%q] = %v, want okr path %v", name, got[name], want)
		}
	}
}
