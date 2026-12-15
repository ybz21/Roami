package agentproviders

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestNativeSettingsReadWriteAllAgents(t *testing.T) {
	ctx := context.Background()
	home := t.TempDir()
	data := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("CLAUDE_CONFIG_DIR", "")
	t.Setenv("CODEX_HOME", "")
	t.Setenv("PI_CODING_AGENT_DIR", "")
	t.Setenv("XDG_CONFIG_HOME", "")
	t.Setenv("OPENCODE_CONFIG", "")
	t.Setenv("OPENCODE_CONFIG_CONTENT", "")
	t.Setenv("MINIMAX_DATA_DIR", "")

	store := NewStore(data)

	cases := []struct {
		kind        string
		fileName    string
		format      string
		displayPath string
		diskPath    string
		valid       string
		invalid     string
	}{
		{
			kind: "claude", fileName: "settings", format: "json",
			displayPath: "~/.claude/settings.json",
			diskPath:    filepath.Join(home, ".claude", "settings.json"),
			valid:       "{\n  \"theme\": \"dark\"\n}\n",
			invalid:     "{ invalid json",
		},
		{
			kind: "codex", fileName: "config", format: "toml",
			displayPath: "~/.codex/config.toml",
			diskPath:    filepath.Join(home, ".codex", "config.toml"),
			valid:       "model = \"gpt-5\"\nmodel_reasoning_effort = \"high\"\n",
			invalid:     "model = [unterminated",
		},
		{
			kind: "antigravity", fileName: "settings", format: "json",
			displayPath: "~/.gemini/antigravity-cli/settings.json",
			diskPath:    filepath.Join(home, ".gemini", "antigravity-cli", "settings.json"),
			valid:       "{\n  \"trustedWorkspaces\": [\"/tmp/demo\"]\n}\n",
			invalid:     "// comment not allowed in standard json\n{}",
		},
		{
			kind: "opencode", fileName: "config", format: "jsonc",
			displayPath: "~/.config/opencode/opencode.json",
			diskPath:    filepath.Join(home, ".config", "opencode", "opencode.json"),
			valid:       "// allow jsonc comment\n{\n  \"model\": \"demo/model\"\n}\n",
			invalid:     "[\"array-not-object\"]",
		},
		{
			kind: "pi", fileName: "settings", format: "json",
			displayPath: "~/.pi/agent/settings.json",
			diskPath:    filepath.Join(home, ".pi", "agent", "settings.json"),
			valid:       "{\n  \"defaultProvider\": \"demo\"\n}\n",
			invalid:     "{\"a\": 1, \"a\": 2}",
		},
		{
			kind: "mcode", fileName: "config", format: "yaml",
			displayPath: "~/.minimax/config.yaml",
			diskPath:    filepath.Join(home, ".minimax", "config.yaml"),
			valid:       "logLevel: debug\nmemory:\n  enabled: false\n",
			invalid:     "- root-sequence-not-mapping\n",
		},
	}

	for _, tc := range cases {
		t.Run(tc.kind, func(t *testing.T) {
			if !HasNativeSettings(tc.kind) {
				t.Fatalf("HasNativeSettings(%q) = false", tc.kind)
			}
			initial, err := store.NativeSettings(ctx, tc.kind)
			if err != nil {
				t.Fatalf("initial NativeSettings(%q): %v", tc.kind, err)
			}
			if initial.Kind != tc.kind || initial.Revision == "" || len(initial.Files) == 0 {
				t.Fatalf("unexpected initial settings view: %+v", initial)
			}
			if tc.kind == "pi" && len(initial.Files) != 2 {
				t.Fatalf("expected 2 files for pi, got %d", len(initial.Files))
			}
			var target NativeSettingFile
			for _, f := range initial.Files {
				if f.Name == tc.fileName {
					target = f
				}
			}
			if target.Format != tc.format || target.Exists {
				t.Fatalf("unexpected target file before save: %+v", target)
			}
			if target.Path != tc.displayPath {
				t.Fatalf("expected display path %q, got %q", tc.displayPath, target.Path)
			}

			// Invalid syntax must fail with ConfigValidationError and not create the file.
			_, err = store.SaveNativeSettings(ctx, tc.kind, NativeSettingsUpdate{
				Name: tc.fileName, Content: tc.invalid, Revision: initial.Revision,
			})
			var validationErr *ConfigValidationError
			if !errors.As(err, &validationErr) || validationErr.Detail == "" {
				t.Fatalf("expected ConfigValidationError for %q, got %v", tc.kind, err)
			}
			if _, statErr := os.Stat(tc.diskPath); !os.IsNotExist(statErr) {
				t.Fatalf("invalid save created file %s", tc.diskPath)
			}

			// Valid content saves cleanly and returns updated revision.
			saved, err := store.SaveNativeSettings(ctx, tc.kind, NativeSettingsUpdate{
				Name: tc.fileName, Content: tc.valid, Revision: initial.Revision,
			})
			if err != nil {
				t.Fatalf("SaveNativeSettings(%q): %v", tc.kind, err)
			}
			if saved.Revision == initial.Revision {
				t.Fatalf("revision did not change after save")
			}
			raw, err := os.ReadFile(tc.diskPath)
			if err != nil || string(raw) != tc.valid {
				t.Fatalf("file content mismatch: %q (%v)", raw, err)
			}

			// Stale revision must be rejected with AGENT_CONFIG_CHANGED.
			_, err = store.SaveNativeSettings(ctx, tc.kind, NativeSettingsUpdate{
				Name: tc.fileName, Content: tc.valid, Revision: initial.Revision,
			})
			if err == nil || err.Error() != "AGENT_CONFIG_CHANGED" {
				t.Fatalf("expected AGENT_CONFIG_CHANGED, got %v", err)
			}
		})
	}
}

func TestNativeSettingsAllowsReadingBrokenFileForRepair(t *testing.T) {
	ctx := context.Background()
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("CLAUDE_CONFIG_DIR", filepath.Join(home, ".claude"))

	path := filepath.Join(home, ".claude", "settings.json")
	if err := writePrivate(path, []byte("{ broken")); err != nil {
		t.Fatal(err)
	}
	store := NewStore(t.TempDir())
	view, err := store.NativeSettings(ctx, "claude")
	if err != nil {
		t.Fatalf("NativeSettings should read broken file for repair, got %v", err)
	}
	if len(view.Files) != 1 || view.Files[0].Content != "{ broken" || !view.Files[0].Exists {
		t.Fatalf("unexpected view: %+v", view)
	}
	repaired, err := store.SaveNativeSettings(ctx, "claude", NativeSettingsUpdate{
		Name: "settings", Content: "{\"fixed\": true}\n", Revision: view.Revision,
	})
	if err != nil || repaired.Files[0].Content != "{\"fixed\": true}\n" {
		t.Fatalf("repair save failed: %+v, %v", repaired, err)
	}
}

func TestNativeSettingsRejectsInvalidKindAndMCodeSymlink(t *testing.T) {
	ctx := context.Background()
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("MINIMAX_DATA_DIR", "")
	store := NewStore(t.TempDir())

	if _, err := store.NativeSettings(ctx, "unknown"); err == nil || err.Error() != "INVALID_AGENT_KIND" {
		t.Fatalf("expected INVALID_AGENT_KIND, got %v", err)
	}
	if err := os.Symlink(t.TempDir(), filepath.Join(home, ".minimax")); err != nil {
		t.Fatal(err)
	}
	if _, err := store.NativeSettings(ctx, "mcode"); !errors.Is(err, errConfigPathInvalid) {
		t.Fatalf("expected AGENT_CONFIG_PATH_INVALID on symlinked .minimax, got %v", err)
	}
	if _, err := store.SaveNativeSettings(ctx, "mcode", NativeSettingsUpdate{Name: "config", Content: "logLevel: info\n", Revision: "x"}); !errors.Is(err, errConfigPathInvalid) {
		t.Fatalf("expected AGENT_CONFIG_PATH_INVALID on save to symlinked .minimax, got %v", err)
	}
	if _, err := store.SaveNativeSettings(ctx, "claude", NativeSettingsUpdate{Name: "settings", Content: strings.Repeat(" ", maxFileSize+1), Revision: "x"}); err == nil {
		t.Fatal("expected error for oversized content")
	}
}

func TestDisplaySettingPathPreservesPathsOutsideHome(t *testing.T) {
	home := filepath.Join(t.TempDir(), "home")
	outside := filepath.Join(t.TempDir(), "custom-minimax", "config.yaml")
	if got := displaySettingPath(home, filepath.Join(home, ".minimax", "config.yaml")); got != "~/.minimax/config.yaml" {
		t.Fatalf("inside home: got %q", got)
	}
	if got := displaySettingPath(home, outside); got != outside {
		t.Fatalf("outside home: got %q, want %q", got, outside)
	}
}
