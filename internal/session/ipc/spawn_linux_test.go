//go:build linux

package sessionipc

import (
	"os"
	"path/filepath"
	"slices"
	"testing"
)

func TestSanitizeSystemdUnitToken(t *testing.T) {
	if got := sanitizeSystemdUnitToken("host-123/abc:def"); got != "host-123-abc-def" {
		t.Fatalf("sanitizeSystemdUnitToken = %q", got)
	}
}

func TestHostLaunchSpecsRespectsDisableEnvAndIncludesFallback(t *testing.T) {
	t.Setenv("ROAMI_TERM_NO_SYSTEMD_SCOPE", "1")
	specs := hostLaunchSpecs("host-1", "/usr/bin/roami-term", []string{"--host-id", "host-1"})
	if len(specs) != 1 || !slices.Equal(specs[0], []string{"/usr/bin/roami-term", "--host-id", "host-1"}) {
		t.Fatalf("unexpected specs with scope disabled: %v", specs)
	}

	t.Setenv("ROAMI_TERM_NO_SYSTEMD_SCOPE", "")
	fakeRunDir := t.TempDir()
	if err := os.WriteFile(filepath.Join(fakeRunDir, "bus"), nil, 0600); err != nil {
		t.Fatal(err)
	}
	fakeBinDir := t.TempDir()
	fakeSystemdRun := filepath.Join(fakeBinDir, "systemd-run")
	if err := os.WriteFile(fakeSystemdRun, []byte("#!/bin/sh\nexit 0\n"), 0755); err != nil {
		t.Fatal(err)
	}
	t.Setenv("XDG_RUNTIME_DIR", fakeRunDir)
	t.Setenv("PATH", fakeBinDir)

	specs = hostLaunchSpecs("host-42", "/usr/bin/roami-term", []string{"--host-id", "host-42"})
	if len(specs) != 3 {
		t.Fatalf("expected [withOOM, plainScope, direct], got %d specs: %v", len(specs), specs)
	}
	if !slices.Contains(specs[0], "--property=ManagedOOMPreference=omit") {
		t.Fatalf("first candidate missing ManagedOOMPreference=omit: %v", specs[0])
	}
	if !slices.Contains(specs[0], "roami-term-host-42.scope") {
		t.Fatalf("first candidate missing scope unit name: %v", specs[0])
	}
	if slices.Contains(specs[1], "--property=ManagedOOMPreference=omit") {
		t.Fatalf("second fallback candidate should omit ManagedOOMPreference: %v", specs[1])
	}
	if !slices.Equal(specs[2], []string{"/usr/bin/roami-term", "--host-id", "host-42"}) {
		t.Fatalf("final fallback must be direct binary launch: %v", specs[2])
	}
}
