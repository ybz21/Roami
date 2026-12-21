package agent

import (
	"os/exec"
	"slices"
	"strings"
	"testing"
)

func TestMergeNodeOptions(t *testing.T) {
	cases := []struct {
		name     string
		existing string
		want     string
	}{
		{name: "empty", existing: "", want: "--max-old-space-size=1024"},
		{name: "unrelated-flag", existing: "--inspect=9229", want: "--max-old-space-size=1024 --inspect=9229"},
		{name: "override-heap-size", existing: "--max-old-space-size=2048", want: "--max-old-space-size=2048"},
		{name: "override-with-extra", existing: "--max-old-space-size=4096 --trace-warnings", want: "--max-old-space-size=4096 --trace-warnings"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if got := MergeNodeOptions(tc.existing); got != tc.want {
				t.Fatalf("MergeNodeOptions(%q) = %q, want %q", tc.existing, got, tc.want)
			}
		})
	}
}

func TestRuntimeMemoryEnvOverrides(t *testing.T) {
	nodeDefaults := RuntimeMemoryEnvOverrides("mcode", []string{})
	if !slices.Contains(nodeDefaults, "MALLOC_ARENA_MAX=2") ||
		!slices.Contains(nodeDefaults, "NODE_OPTIONS=--max-old-space-size=1024") {
		t.Fatalf("unexpected mcode defaults: %v", nodeDefaults)
	}

	nodeMerged := RuntimeMemoryEnvOverrides("claude", []string{"MALLOC_ARENA_MAX=4", "NODE_OPTIONS=--inspect"})
	if slices.Contains(nodeMerged, "MALLOC_ARENA_MAX=2") {
		t.Fatalf("existing MALLOC_ARENA_MAX must not be overridden: %v", nodeMerged)
	}
	if !slices.Contains(nodeMerged, "NODE_OPTIONS=--max-old-space-size=1024 --inspect") {
		t.Fatalf("NODE_OPTIONS did not merge cleanly: %v", nodeMerged)
	}

	goDefaults := RuntimeMemoryEnvOverrides("antigravity", []string{})
	if !slices.Contains(goDefaults, "GOGC=50") || !slices.Contains(goDefaults, "GOMEMLIMIT=384MiB") {
		t.Fatalf("unexpected antigravity defaults: %v", goDefaults)
	}

	goOverridden := RuntimeMemoryEnvOverrides("agy", []string{"GOGC=100", "GOMEMLIMIT=1GiB"})
	if len(goOverridden) != 0 {
		t.Fatalf("existing Go runtime overrides must be preserved, got %v", goOverridden)
	}

	if other := RuntimeMemoryEnvOverrides("codex", []string{}); len(other) != 0 {
		t.Fatalf("codex should have no runtime memory env overrides, got %v", other)
	}
}

func TestRuntimeMemoryEnvShellPrefixPOSIXExecution(t *testing.T) {
	t.Run("node-defaults-and-override", func(t *testing.T) {
		script := RuntimeMemoryEnvShellPrefix("minimax-code") + `sh -c 'printf "%s|%s" "$MALLOC_ARENA_MAX" "$NODE_OPTIONS"'`
		cmd := exec.Command("/bin/sh", "-c", script)
		cmd.Env = []string{"PATH=/usr/bin:/bin"}
		out, err := cmd.CombinedOutput()
		if err != nil {
			t.Fatalf("shell defaults failed: %v (%s)", err, out)
		}
		if string(out) != "2|--max-old-space-size=1024" {
			t.Fatalf("unexpected default output: %q", string(out))
		}

		cmd = exec.Command("/bin/sh", "-c", script)
		cmd.Env = []string{"PATH=/usr/bin:/bin", "MALLOC_ARENA_MAX=8", "NODE_OPTIONS=--max-old-space-size=2048 --inspect"}
		out, err = cmd.CombinedOutput()
		if err != nil {
			t.Fatalf("shell override failed: %v (%s)", err, out)
		}
		if string(out) != "8|--max-old-space-size=1024 --max-old-space-size=2048 --inspect" {
			t.Fatalf("unexpected merged override output: %q", string(out))
		}
	})

	t.Run("real-node-accepts-node-options", func(t *testing.T) {
		nodeBin, err := exec.LookPath("node")
		if err != nil {
			t.Skip("node not installed")
		}
		cmd := exec.Command(nodeBin, "-e", "process.exit(0)")
		cmd.Env = append([]string{"PATH=/usr/bin:/bin"}, RuntimeMemoryEnvOverrides("mcode", []string{})...)
		if out, err := cmd.CombinedOutput(); err != nil {
			t.Fatalf("real node rejected DefaultNodeOptions (%q): %v (%s)", DefaultNodeOptions, err, out)
		}
	})

	t.Run("go-defaults-and-override", func(t *testing.T) {
		script := RuntimeMemoryEnvShellPrefix("antigravity") + `sh -c 'printf "%s|%s" "$GOGC" "$GOMEMLIMIT"'`
		cmd := exec.Command("/bin/sh", "-c", script)
		cmd.Env = []string{"PATH=/usr/bin:/bin"}
		out, err := cmd.CombinedOutput()
		if err != nil {
			t.Fatalf("shell defaults failed: %v (%s)", err, out)
		}
		if string(out) != "50|384MiB" {
			t.Fatalf("unexpected default Go output: %q", string(out))
		}

		cmd = exec.Command("/bin/sh", "-c", script)
		cmd.Env = []string{"PATH=/usr/bin:/bin", "GOGC=80", "GOMEMLIMIT=512MiB"}
		out, err = cmd.CombinedOutput()
		if err != nil {
			t.Fatalf("shell override failed: %v (%s)", err, out)
		}
		if string(out) != "80|512MiB" {
			t.Fatalf("unexpected overridden Go output: %q", string(out))
		}
	})

	t.Run("export-form", func(t *testing.T) {
		exp := RuntimeMemoryEnvExport("antigravity")
		if !strings.HasPrefix(exp, "export ") || !strings.HasSuffix(exp, " && ") {
			t.Fatalf("unexpected export form: %q", exp)
		}
		cmd := exec.Command("/bin/sh", "-c", exp+`if true; then printf "%s|%s" "$GOGC" "$GOMEMLIMIT"; fi`)
		cmd.Env = []string{"PATH=/usr/bin:/bin"}
		out, err := cmd.CombinedOutput()
		if err != nil || string(out) != "50|384MiB" {
			t.Fatalf("export form execution failed: err=%v out=%q", err, out)
		}
	})
}
