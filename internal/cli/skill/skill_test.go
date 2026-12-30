package skill

import (
	"bytes"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func testEnv(t *testing.T, home string, envs map[string]string, bins map[string]bool) (Environment, *bytes.Buffer, *bytes.Buffer) {
	t.Helper()
	var out, errBuf bytes.Buffer
	return Environment{
		HomeDir: func() (string, error) { return home, nil },
		Getenv: func(k string) string {
			if envs == nil {
				return ""
			}
			return envs[k]
		},
		LookPath: func(bin string) (string, error) {
			if bins != nil && bins[bin] {
				return "/usr/local/bin/" + bin, nil
			}
			return "", os.ErrNotExist
		},
		Out: &out,
		Err: &errBuf,
	}, &out, &errBuf
}

func TestInstallDefaultDetectedAndIdempotent(t *testing.T) {
	home := t.TempDir()
	for _, dir := range []string{
		filepath.Join(home, ".claude"),
		filepath.Join(home, ".gemini"),
		filepath.Join(home, ".config", "opencode"),
	} {
		if err := os.MkdirAll(dir, 0o755); err != nil {
			t.Fatal(err)
		}
	}
	env, out, errBuf := testEnv(t, home, nil, map[string]bool{"codex": true})
	code := RunWithEnv([]string{"install", "--json"}, env)
	if code != 0 {
		t.Fatalf("install failed (%d): %s", code, errBuf.String())
	}
	var first struct {
		Installed []installEntry `json:"installed"`
	}
	if err := json.Unmarshal(out.Bytes(), &first); err != nil {
		t.Fatalf("decode json: %v\n%s", err, out.String())
	}
	gotTargets := map[string]map[string]string{}
	for _, entry := range first.Installed {
		if entry.Status != "installed" {
			t.Fatalf("unexpected entry: %+v", entry)
		}
		if gotTargets[entry.Target] == nil {
			gotTargets[entry.Target] = map[string]string{}
		}
		gotTargets[entry.Target][entry.Skill] = entry.Path
	}
	for _, want := range []string{"local", "claude", "codex", "antigravity", "opencode"} {
		skillsByTarget, ok := gotTargets[want]
		if !ok {
			t.Fatalf("missing detected target %q in %+v", want, gotTargets)
		}
		for _, item := range catalog {
			path, ok := skillsByTarget[item.Name]
			if !ok {
				t.Fatalf("missing skill %q for target %q in %+v", item.Name, want, skillsByTarget)
			}
			data, err := os.ReadFile(path)
			if err != nil {
				t.Fatalf("read installed %s: %v", path, err)
			}
			wantBytes, _ := builtinFS.ReadFile(item.File)
			if !bytes.Equal(data, wantBytes) {
				t.Fatalf("content mismatch at %s", path)
			}
		}
		swarmRef := filepath.Join(filepath.Dir(skillsByTarget["roami"]), "references", "swarm.md")
		if _, err := os.Stat(swarmRef); err != nil {
			t.Fatalf("missing installed reference %s: %v", swarmRef, err)
		}
	}
	if _, ok := gotTargets["pi"]; ok {
		t.Fatalf("undetected pi should not be installed by default: %+v", gotTargets)
	}
	if _, ok := gotTargets["mcode"]; ok {
		t.Fatalf("undetected mcode should not be installed by default: %+v", gotTargets)
	}

	// Second install must be idempotent and report unchanged.
	out.Reset()
	errBuf.Reset()
	if code := RunWithEnv([]string{"install", "--json"}, env); code != 0 {
		t.Fatalf("second install failed (%d): %s", code, errBuf.String())
	}
	var second struct {
		Installed []installEntry `json:"installed"`
	}
	if err := json.Unmarshal(out.Bytes(), &second); err != nil {
		t.Fatal(err)
	}
	for _, entry := range second.Installed {
		if entry.Status != "unchanged" {
			t.Fatalf("expected unchanged on repeat install, got %+v", entry)
		}
	}

	// Modify one installed file and verify update status.
	claudeFile := gotTargets["claude"]["roami"]
	if err := os.WriteFile(claudeFile, []byte("old"), 0o644); err != nil {
		t.Fatal(err)
	}
	out.Reset()
	if code := RunWithEnv([]string{"install", "--target", "claude", "--json", "roami"}, env); code != 0 {
		t.Fatalf("update failed: %s", errBuf.String())
	}
	var third struct {
		Installed []installEntry `json:"installed"`
	}
	if err := json.Unmarshal(out.Bytes(), &third); err != nil {
		t.Fatal(err)
	}
	if len(third.Installed) != 1 || third.Installed[0].Status != "updated" {
		t.Fatalf("expected updated entry, got %+v", third.Installed)
	}
}

func TestInstallAllTargetsRespectsEnvOverrides(t *testing.T) {
	home := t.TempDir()
	custom := map[string]string{
		"CLAUDE_CONFIG_DIR":   filepath.Join(home, "custom-claude"),
		"CODEX_HOME":          filepath.Join(home, "custom-codex"),
		"XDG_CONFIG_HOME":     filepath.Join(home, "custom-xdg"),
		"PI_CODING_AGENT_DIR": filepath.Join(home, "custom-pi"),
		"MINIMAX_DATA_DIR":    filepath.Join(home, "custom-minimax"),
	}
	env, out, errBuf := testEnv(t, home, custom, nil)
	code := RunWithEnv([]string{"install", "--target", "all", "--json"}, env)
	if code != 0 {
		t.Fatalf("install --target all failed (%d): %s", code, errBuf.String())
	}
	var resp struct {
		Installed []installEntry `json:"installed"`
	}
	if err := json.Unmarshal(out.Bytes(), &resp); err != nil {
		t.Fatal(err)
	}
	if len(resp.Installed) != 7*len(catalog) {
		t.Fatalf("expected %d entries, got %d", 7*len(catalog), len(resp.Installed))
	}
	for _, wantPath := range []string{
		filepath.Join(home, ".agents", "skills", "roami", "SKILL.md"),
		filepath.Join(home, ".agents", "skills", "roami-world-mayor", "SKILL.md"),
		filepath.Join(home, "custom-claude", "skills", "roami", "SKILL.md"),
		filepath.Join(home, "custom-codex", "skills", "roami", "SKILL.md"),
		filepath.Join(home, ".gemini", "config", "skills", "roami", "SKILL.md"),
		filepath.Join(home, "custom-xdg", "opencode", "skills", "roami", "SKILL.md"),
		filepath.Join(home, "custom-pi", "skills", "roami", "SKILL.md"),
		filepath.Join(home, "custom-minimax", "skills", "roami", "SKILL.md"),
		filepath.Join(home, "custom-minimax", "skills", "roami-world-mayor", "SKILL.md"),
	} {
		if _, err := os.Stat(wantPath); err != nil {
			t.Fatalf("missing expected installed file %s: %v", wantPath, err)
		}
	}
}

func TestInstallCustomDirShowAndList(t *testing.T) {
	home := t.TempDir()
	projectSkills := filepath.Join(t.TempDir(), ".agents", "skills")
	env, out, errBuf := testEnv(t, home, nil, nil)

	if code := RunWithEnv([]string{"install", "--dir", projectSkills}, env); code != 0 {
		t.Fatalf("install --dir failed: %s", errBuf.String())
	}
	if _, err := os.Stat(filepath.Join(projectSkills, "roami", "SKILL.md")); err != nil {
		t.Fatalf("custom dir file missing: %v", err)
	}
	// Custom --dir without --target should NOT write to ~/.agents/skills.
	if _, err := os.Stat(filepath.Join(home, ".agents", "skills", "roami", "SKILL.md")); !os.IsNotExist(err) {
		t.Fatalf("expected default home target untouched when only --dir given")
	}

	out.Reset()
	if code := RunWithEnv([]string{"show"}, env); code != 0 {
		t.Fatalf("show failed: %s", errBuf.String())
	}
	if !strings.Contains(out.String(), "roami session fork") || !strings.Contains(out.String(), "$ROAMI_SESSION") || !strings.Contains(out.String(), "references/swarm.md") {
		t.Fatalf("show output missing fork or swarm reference")
	}

	out.Reset()
	if code := RunWithEnv([]string{"show", "roami-world-mayor"}, env); code != 0 {
		t.Fatalf("show roami-world-mayor failed: %s", errBuf.String())
	}
	if !strings.Contains(out.String(), "roami world propose") || !strings.Contains(out.String(), "energia/compute_center") || !strings.Contains(out.String(), "transporte/skyport_hub") {
		t.Fatalf("show roami-world-mayor missing expected guidance")
	}

	out.Reset()
	if code := RunWithEnv([]string{"ls", "--json"}, env); code != 0 {
		t.Fatalf("ls --json failed: %s", errBuf.String())
	}
	var listed struct {
		Skills  []builtinSkill `json:"skills"`
		Targets []targetStatus `json:"targets"`
	}
	if err := json.Unmarshal(out.Bytes(), &listed); err != nil {
		t.Fatal(err)
	}
	if len(listed.Skills) != len(catalog) || len(listed.Targets) != 7 {
		t.Fatalf("unexpected ls payload: skills=%d targets=%d", len(listed.Skills), len(listed.Targets))
	}
}

func TestInstallRejectsUnknownTargetOrSkill(t *testing.T) {
	env, _, errBuf := testEnv(t, t.TempDir(), nil, nil)
	if code := RunWithEnv([]string{"install", "--target", "bogus"}, env); code != 2 {
		t.Fatalf("expected exit 2 for unknown target, got %d (%s)", code, errBuf.String())
	}
	errBuf.Reset()
	if code := RunWithEnv([]string{"install", "nonexistent-skill"}, env); code != 2 {
		t.Fatalf("expected exit 2 for unknown skill, got %d (%s)", code, errBuf.String())
	}
}

func TestEmbeddedSkillsMatchRepoSources(t *testing.T) {
	for _, item := range catalog {
		files, err := readBuiltinFiles(item)
		if err != nil {
			t.Fatalf("read embedded %s: %v", item.Name, err)
		}
		for _, base := range []string{
			filepath.Join("..", "..", "..", "skills", item.Name),
			filepath.Join("..", "..", "..", "agent-runtime", "src", "roami_agent", "skills", item.Name),
		} {
			for rel, embedded := range files {
				repoPath := filepath.Join(base, filepath.FromSlash(rel))
				repoBytes, err := os.ReadFile(repoPath)
				if err != nil {
					t.Fatalf("read repo skill %s: %v", repoPath, err)
				}
				if !bytes.Equal(embedded, repoBytes) {
					t.Fatalf("embedded %s/%s differs from %s", item.Name, rel, repoPath)
				}
			}
		}
	}
}
