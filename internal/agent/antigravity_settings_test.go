package agent

import (
	"bytes"
	"encoding/json"
	"os"
	"path/filepath"
	"testing"
)

func TestAntigravitySettingsAltScreenModeLifecycle(t *testing.T) {
	home := t.TempDir()
	agyDir := filepath.Join(home, ".gemini", "antigravity-cli")

	mode, explicit, err := ReadAntigravityAltScreenModeIn(agyDir)
	if err != nil || explicit || mode != "" {
		t.Fatalf("missing settings = (%q, %v, %v), want empty/non-explicit", mode, explicit, err)
	}

	if err := EnsureAntigravityDefaultAltScreenModeIn(agyDir); err != nil {
		t.Fatalf("EnsureAntigravityDefaultAltScreenModeIn: %v", err)
	}
	mode, explicit, err = ReadAntigravityAltScreenModeIn(agyDir)
	if err != nil || !explicit || mode != AntigravityAltScreenAlways {
		t.Fatalf("after default ensure = (%q, %v, %v), want always/true", mode, explicit, err)
	}

	// Switching to never must persist and must not be overwritten by EnsureAntigravityDefaultAltScreenModeIn.
	if err := WriteAntigravityAltScreenModeIn(agyDir, AntigravityAltScreenNever); err != nil {
		t.Fatalf("WriteAntigravityAltScreenModeIn(never): %v", err)
	}
	if err := EnsureAntigravityDefaultAltScreenModeIn(agyDir); err != nil {
		t.Fatalf("EnsureAntigravityDefaultAltScreenModeIn after explicit never: %v", err)
	}
	mode, explicit, err = ReadAntigravityAltScreenModeIn(agyDir)
	if err != nil || !explicit || mode != AntigravityAltScreenNever {
		t.Fatalf("explicit never was clobbered: (%q, %v, %v)", mode, explicit, err)
	}
}

func TestAntigravitySettingsPreservesExistingKeysAndRejectsInvalid(t *testing.T) {
	agyDir := t.TempDir()
	settingsPath := filepath.Join(agyDir, "settings.json")
	original := "{\n  \"theme\": \"dark\",\n  \"trustedWorkspaces\": [\"/repo\"],\n  \"limits\": {\"count\": 9007199254740993}\n}\n"
	if err := os.WriteFile(settingsPath, []byte(original), 0640); err != nil {
		t.Fatal(err)
	}

	if err := WriteAntigravityAltScreenModeIn(agyDir, AntigravityAltScreenAlways); err != nil {
		t.Fatalf("WriteAntigravityAltScreenModeIn: %v", err)
	}
	raw, err := os.ReadFile(settingsPath)
	if err != nil {
		t.Fatal(err)
	}
	var parsed map[string]json.RawMessage
	if err := json.Unmarshal(raw, &parsed); err != nil {
		t.Fatal(err)
	}
	if string(parsed["altScreenMode"]) != `"always"` {
		t.Fatalf("altScreenMode = %s, want \"always\"", parsed["altScreenMode"])
	}
	if string(parsed["theme"]) != `"dark"` {
		t.Fatalf("theme lost: %s", parsed["theme"])
	}
	var trusted []string
	if err := json.Unmarshal(parsed["trustedWorkspaces"], &trusted); err != nil || len(trusted) != 1 || trusted[0] != "/repo" {
		t.Fatalf("trustedWorkspaces lost: %s (%v)", parsed["trustedWorkspaces"], err)
	}
	var limits struct {
		Count json.Number `json:"count"`
	}
	dec := json.NewDecoder(bytes.NewReader(parsed["limits"]))
	dec.UseNumber()
	if err := dec.Decode(&limits); err != nil || limits.Count.String() != "9007199254740993" {
		t.Fatalf("limits precision lost: %s (%v)", parsed["limits"], err)
	}

	if err := WriteAntigravityAltScreenModeIn(agyDir, "invalid"); err == nil {
		t.Fatal("invalid altScreenMode accepted")
	}

	// Refuse symlink settings.json.
	symlinkDir := t.TempDir()
	target := filepath.Join(t.TempDir(), "real.json")
	if err := os.WriteFile(target, []byte(`{}`), 0600); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(target, filepath.Join(symlinkDir, "settings.json")); err != nil {
		t.Fatal(err)
	}
	if _, _, err := ReadAntigravityAltScreenModeIn(symlinkDir); err == nil {
		t.Fatal("symlink settings.json should be rejected")
	}
}
