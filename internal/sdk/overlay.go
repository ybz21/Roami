package sdk

import (
	"encoding/base64"
	"encoding/json"
	"fmt"
	"log"
	"os"
	"path/filepath"
	"strings"
	"time"
)

// VirtualFileEntry is an in-memory file transferred from a browser or third-party host.
type VirtualFileEntry struct {
	Path     string `json:"path"`
	Content  string `json:"content"`
	Encoding string `json:"encoding,omitempty"` // "utf-8" (default) | "base64"
}

// SkillInput describes a skill injected into a single SDK session without mutating global config.
type SkillInput struct {
	ID          string             `json:"id,omitempty"`
	Source      string             `json:"source"` // "registry" | "inline" | "path"
	Name        string             `json:"name"`
	Version     string             `json:"version,omitempty"`
	Description string             `json:"description,omitempty"`
	SkillMD     string             `json:"skillMd,omitempty"`
	Path        string             `json:"path,omitempty"`
	Files       []VirtualFileEntry `json:"files,omitempty"`
	Enabled     *bool              `json:"enabled,omitempty"`
	Locked      bool               `json:"locked,omitempty"`
	Hidden      bool               `json:"hidden,omitempty"`
}

func (s SkillInput) IsEnabled() bool {
	return s.Enabled == nil || *s.Enabled
}

// MCPServerInput describes an MCP server attached to a single SDK session.
type MCPServerInput struct {
	ID               string            `json:"id,omitempty"`
	Name             string            `json:"name"`
	Transport        string            `json:"transport"` // "ref" | "streamable_http" | "sse" | "stdio"
	RefName          string            `json:"refName,omitempty"`
	URL              string            `json:"url,omitempty"`
	Command          string            `json:"command,omitempty"`
	TemplateID       string            `json:"templateId,omitempty"`
	Args             []string          `json:"args,omitempty"`
	Headers          map[string]string `json:"headers,omitempty"`
	HeaderSecretRefs map[string]string `json:"headerSecretRefs,omitempty"`
	ReadOnlyTools    []string          `json:"readOnlyTools,omitempty"`
	Enabled          *bool             `json:"enabled,omitempty"`
	Locked           bool              `json:"locked,omitempty"`
	Hidden           bool              `json:"hidden,omitempty"`
}

func (m MCPServerInput) IsEnabled() bool {
	return m.Enabled == nil || *m.Enabled
}

// FolderMount describes an extra directory attached alongside the primary working directory.
type FolderMount struct {
	ID      string             `json:"id,omitempty"`
	Alias   string             `json:"alias"`
	Type    string             `json:"type"` // "path" | "virtual"
	Path    string             `json:"path,omitempty"`
	Files   []VirtualFileEntry `json:"files,omitempty"`
	Access  string             `json:"access,omitempty"` // "ro" (default) | "rw"
	Locked  bool               `json:"locked,omitempty"`
	RealDir string             `json:"realDir,omitempty"` // resolved host path populated by server
}

// OverlaySpec captures all per-session capabilities to materialize before agent launch.
type OverlaySpec struct {
	SessionID         string
	Owner             Principal
	DataDir           string
	ProviderSessionID string
	Resume            bool
	Agent             string
	Model             string
	Workdir           string
	Folders           []FolderMount
	Skills            []SkillInput
	MCPs              []MCPServerInput
}

// MaterializedOverlay holds the isolated directory, process-scoped env, and launch args.
type MaterializedOverlay struct {
	SessionID         string            `json:"sessionId"`
	Agent             string            `json:"agent"`
	OverlayDir        string            `json:"overlayDir"`
	TranscriptRoot    string            `json:"transcriptRoot,omitempty"`
	ProviderSessionID string            `json:"providerSessionId,omitempty"`
	Env               []string          `json:"-"`
	EnvPreview        map[string]string `json:"envPreview"`
	LaunchArgs        []string          `json:"launchArgs"`
	LaunchPreview     string            `json:"launchPreview"`
	HotReloadable     bool              `json:"hotReloadable"`
	SkillNames        []string          `json:"skillNames"`
	MCPNames          []string          `json:"mcpNames"`
}

type overlayManifest struct {
	SessionID string    `json:"sessionId"`
	Agent     string    `json:"agent"`
	Workdir   string    `json:"workdir"`
	CreatedAt time.Time `json:"createdAt"`
	Skills    []string  `json:"skills"`
	MCPs      []string  `json:"mcps"`
}

func init() {
	RegisterOverlayAdapter(funcOverlayAdapter{
		kind:        "claude",
		mode:        "CLAUDE_CONFIG_DIR + --mcp-config + --add-dir",
		materialize: materializeClaude,
	})
	RegisterOverlayAdapter(funcOverlayAdapter{
		kind:        "codex",
		mode:        "CODEX_HOME + config.toml + --add-dir",
		materialize: materializeCodex,
	})
	RegisterOverlayAdapter(funcOverlayAdapter{
		kind:        "opencode",
		mode:        "XDG_CONFIG_HOME + OPENCODE_CONFIG",
		materialize: materializeOpenCode,
	})
	RegisterOverlayAdapter(funcOverlayAdapter{
		kind:        "pi",
		mode:        "PI_CODING_AGENT_DIR + skills/",
		materialize: materializePi,
	})
	RegisterOverlayAdapter(funcOverlayAdapter{
		kind:        "antigravity",
		mode:        "ANTIGRAVITY_SKILLS_DIR + MCP Profile",
		materialize: materializeAntigravity,
	})
	RegisterOverlayAdapter(funcOverlayAdapter{
		kind:        "mcode",
		mode:        "MINIMAX_DATA_DIR + skills/ + mcp.json",
		materialize: materializeMCode,
	})
	for _, nativeKind := range []string{"roami", "native"} {
		RegisterOverlayAdapter(funcOverlayAdapter{
			kind:          nativeKind,
			mode:          "agent-runtime per-session hot reload",
			hotReloadable: true,
			materialize: func(root string, spec OverlaySpec, skills []SkillInput, mcps []MCPServerInput, _ map[string]string, res *MaterializedOverlay) error {
				return materializeRoamiNative(root, spec, skills, mcps, res)
			},
		})
	}
}

// Materialize builds an isolated per-session overlay under <dataDir>/sdk-overlays/<sessionId>.
// It never writes to user-global agent configuration directories.
func Materialize(dataDir string, spec OverlaySpec, secrets map[string]string) (*MaterializedOverlay, error) {
	if !ValidateName(spec.SessionID) {
		return nil, fmt.Errorf("invalid session id %q", spec.SessionID)
	}
	root := filepath.Join(dataDir, "sdk-overlays", spec.SessionID)
	if err := os.RemoveAll(root); err != nil {
		return nil, err
	}
	if err := os.MkdirAll(root, 0o700); err != nil {
		return nil, err
	}

	activeSkills := make([]SkillInput, 0, len(spec.Skills))
	skillNames := make([]string, 0, len(spec.Skills))
	for _, s := range spec.Skills {
		if s.IsEnabled() {
			activeSkills = append(activeSkills, s)
			skillNames = append(skillNames, s.Name)
		}
	}

	activeMCPs := make([]MCPServerInput, 0, len(spec.MCPs))
	mcpNames := make([]string, 0, len(spec.MCPs))
	for _, m := range spec.MCPs {
		if m.IsEnabled() {
			activeMCPs = append(activeMCPs, m)
			mcpNames = append(mcpNames, m.Name)
		}
	}

	if spec.DataDir == "" {
		spec.DataDir = dataDir
	}
	spec.Owner = spec.Owner.Normalize()
	res := &MaterializedOverlay{
		SessionID:         spec.SessionID,
		Agent:             spec.Agent,
		OverlayDir:        root,
		ProviderSessionID: strings.TrimSpace(spec.ProviderSessionID),
		EnvPreview:        make(map[string]string),
		SkillNames:        skillNames,
		MCPNames:          mcpNames,
	}

	adapter := LookupOverlayAdapter(spec.Agent)
	res.HotReloadable = adapter.HotReloadable()
	if err := adapter.Materialize(root, spec, activeSkills, activeMCPs, secrets, res); err != nil {
		return nil, err
	}

	manifestBytes, err := json.MarshalIndent(overlayManifest{
		SessionID: spec.SessionID,
		Agent:     spec.Agent,
		Workdir:   spec.Workdir,
		CreatedAt: time.Now().UTC(),
		Skills:    skillNames,
		MCPs:      mcpNames,
	}, "", "  ")
	if err != nil {
		return nil, err
	}
	if err := os.WriteFile(filepath.Join(root, "manifest.json"), manifestBytes, 0o600); err != nil {
		return nil, err
	}
	return res, nil
}

// Cleanup removes an isolated session overlay directory.
func Cleanup(dataDir, sessionID string) error {
	if !ValidateName(sessionID) {
		return nil
	}
	return os.RemoveAll(filepath.Join(dataDir, "sdk-overlays", sessionID))
}

// PruneExpired removes stale overlay directories older than maxAge.
func PruneExpired(dataDir string, maxAge time.Duration) int {
	base := filepath.Join(dataDir, "sdk-overlays")
	entries, err := os.ReadDir(base)
	if err != nil {
		return 0
	}
	removed := 0
	cutoff := time.Now().Add(-maxAge)
	for _, entry := range entries {
		if !entry.IsDir() {
			continue
		}
		dir := filepath.Join(base, entry.Name())
		info, err := entry.Info()
		if err == nil && info.ModTime().Before(cutoff) {
			if os.RemoveAll(dir) == nil {
				removed++
			}
		}
	}
	return removed
}

func materializeSkillsInto(skillsDir string, skills []SkillInput) error {
	if err := os.MkdirAll(skillsDir, 0o700); err != nil {
		return err
	}
	for _, s := range skills {
		dest := filepath.Join(skillsDir, s.Name)
		switch s.Source {
		case "inline":
			if err := os.MkdirAll(dest, 0o700); err != nil {
				return err
			}
			if err := os.WriteFile(filepath.Join(dest, "SKILL.md"), []byte(s.SkillMD), 0o600); err != nil {
				return err
			}
			for _, f := range s.Files {
				rel, err := SanitizeVirtualPath(f.Path)
				if err != nil {
					return err
				}
				full := filepath.Join(dest, rel)
				if err := os.MkdirAll(filepath.Dir(full), 0o700); err != nil {
					return err
				}
				data, err := decodeVirtualBytes(f)
				if err != nil {
					return err
				}
				if err := os.WriteFile(full, data, 0o600); err != nil {
					return err
				}
			}
		case "path":
			if s.Path != "" {
				if err := os.Symlink(s.Path, dest); err != nil {
					return err
				}
			}
		case "registry":
			// Link from local ~/.agents/skills/<name> if present, otherwise emit stub reference.
			var candidate string
			if home, err := os.UserHomeDir(); err == nil {
				candidate = filepath.Join(home, ".agents", "skills", s.Name)
			}
			if candidate != "" {
				if st, err := os.Stat(candidate); err == nil && st.IsDir() {
					if err := os.Symlink(candidate, dest); err != nil {
						return err
					}
					continue
				}
			}
			if err := os.MkdirAll(dest, 0o700); err != nil {
				return err
			}
			body := fmt.Sprintf("---\nname: %s\ndescription: %s\n---\nUse registered Roami skill %q.\n", s.Name, s.Description, s.Name)
			if err := os.WriteFile(filepath.Join(dest, "SKILL.md"), []byte(body), 0o600); err != nil {
				return err
			}
		}
	}
	return nil
}

func normalizeMCPTypeForAgent(agentKind, transport string) string {
	t := strings.ToLower(strings.TrimSpace(transport))
	switch strings.ToLower(strings.TrimSpace(agentKind)) {
	case "mcode", "claude":
		if t == "streamable_http" || t == "streamable-http" {
			return "http"
		}
	}
	return t
}

func buildMCPServersMap(mcps []MCPServerInput, secrets map[string]string, redact bool) map[string]any {
	return buildMCPServersMapForAgent("", mcps, secrets, redact)
}

func buildMCPServersMapForAgent(agentKind string, mcps []MCPServerInput, secrets map[string]string, redact bool) map[string]any {
	out := make(map[string]any, len(mcps))
	for _, m := range mcps {
		entry := map[string]any{
			"type": normalizeMCPTypeForAgent(agentKind, m.Transport),
		}
		if m.URL != "" {
			entry["url"] = m.URL
		}
		if m.RefName != "" {
			entry["ref"] = m.RefName
		}
		headers := make(map[string]string)
		for k, v := range m.Headers {
			if redact {
				headers[k] = "<redacted>"
			} else {
				headers[k] = v
			}
		}
		for k, ref := range m.HeaderSecretRefs {
			if redact {
				headers[k] = "<secretRef:" + ref + ">"
			} else if val, ok := secrets[ref]; ok {
				headers[k] = val
			}
		}
		if len(headers) > 0 {
			entry["headers"] = headers
		}
		out[m.Name] = entry
	}
	return out
}

func symlinkUserFileIfExists(src, dst string) {
	if _, err := os.Stat(src); err == nil {
		if err := os.Symlink(src, dst); err != nil && !os.IsExist(err) {
			log.Printf("sdk overlay: link %s -> %s: %v", src, dst, err)
		}
	}
}

func materializeClaude(root string, spec OverlaySpec, skills []SkillInput, mcps []MCPServerInput, secrets map[string]string, res *MaterializedOverlay) error {
	cfgDir := filepath.Join(root, "claude-config")
	if err := materializeSkillsInto(filepath.Join(cfgDir, "skills"), skills); err != nil {
		return err
	}
	// Isolate per-user projects/ and sessions/ under sdk-tenants/<app>/<tenant>/<user>/agent-state/claude
	// so multi-user histories, memories, and /resume NEVER mix with each other or with host ~/.claude.
	userClaudeState := spec.Owner.AgentStateDir(spec.DataDir, "claude")
	isolatedProjects := filepath.Join(userClaudeState, "projects")
	isolatedSessions := filepath.Join(userClaudeState, "sessions")
	if err := os.MkdirAll(isolatedProjects, 0o700); err != nil {
		return err
	}
	if err := os.MkdirAll(isolatedSessions, 0o700); err != nil {
		return err
	}
	if err := os.Symlink(isolatedProjects, filepath.Join(cfgDir, "projects")); err != nil {
		return err
	}
	if err := os.Symlink(isolatedSessions, filepath.Join(cfgDir, "sessions")); err != nil {
		return err
	}
	res.TranscriptRoot = isolatedProjects

	// Link read-only auth/model settings so Claude launches without onboarding prompts.
	if home, err := os.UserHomeDir(); err == nil {
		srcClaude := filepath.Join(home, ".claude")
		for _, keep := range []string{".credentials.json", "settings.json"} {
			symlinkUserFileIfExists(filepath.Join(srcClaude, keep), filepath.Join(cfgDir, keep))
		}
		if _, err := os.Stat(filepath.Join(home, ".claude.json")); err == nil {
			symlinkUserFileIfExists(filepath.Join(home, ".claude.json"), filepath.Join(cfgDir, ".claude.json"))
		} else {
			symlinkUserFileIfExists(filepath.Join(srcClaude, ".claude.json"), filepath.Join(cfgDir, ".claude.json"))
		}
	}
	mcpPath := filepath.Join(root, "mcp.json")
	mcpPayload := map[string]any{"mcpServers": buildMCPServersMapForAgent("claude", mcps, secrets, false)}
	raw, err := json.MarshalIndent(mcpPayload, "", "  ")
	if err != nil {
		return err
	}
	if err := os.WriteFile(mcpPath, raw, 0o600); err != nil {
		return err
	}

	res.Env = append(res.Env, "CLAUDE_CONFIG_DIR="+cfgDir)
	res.EnvPreview["CLAUDE_CONFIG_DIR"] = cfgDir
	if pid := strings.TrimSpace(spec.ProviderSessionID); pid != "" {
		if spec.Resume {
			res.LaunchArgs = append(res.LaunchArgs, "--resume", pid)
		} else {
			res.LaunchArgs = append(res.LaunchArgs, "--session-id", pid)
		}
	}
	if len(mcps) > 0 {
		res.LaunchArgs = append(res.LaunchArgs, "--mcp-config", mcpPath, "--strict-mcp-config")
	}
	for _, f := range spec.Folders {
		if f.RealDir != "" {
			res.LaunchArgs = append(res.LaunchArgs, "--add-dir", f.RealDir)
		}
	}
	redacted, err := json.MarshalIndent(map[string]any{"mcpServers": buildMCPServersMapForAgent("claude", mcps, secrets, true)}, "", "  ")
	if err != nil {
		return err
	}
	res.LaunchPreview = fmt.Sprintf("CLAUDE_CONFIG_DIR=%s\nclaude %s\n\n# mcp.json\n%s", cfgDir, strings.Join(res.LaunchArgs, " "), string(redacted))
	return nil
}

func materializeCodex(root string, spec OverlaySpec, skills []SkillInput, mcps []MCPServerInput, secrets map[string]string, res *MaterializedOverlay) error {
	codexHome := filepath.Join(root, "codex-home")
	if err := materializeSkillsInto(filepath.Join(codexHome, "skills"), skills); err != nil {
		return err
	}
	// Isolate per-user Codex sessions under sdk-tenants/<app>/<tenant>/<user>/agent-state/codex/sessions.
	isolatedSessions := filepath.Join(spec.Owner.AgentStateDir(spec.DataDir, "codex"), "sessions")
	if err := os.MkdirAll(isolatedSessions, 0o700); err != nil {
		return err
	}
	if err := os.Symlink(isolatedSessions, filepath.Join(codexHome, "sessions")); err != nil {
		return err
	}
	res.TranscriptRoot = isolatedSessions

	if home, err := os.UserHomeDir(); err == nil {
		srcCodex := filepath.Join(home, ".codex")
		symlinkUserFileIfExists(filepath.Join(srcCodex, "auth.json"), filepath.Join(codexHome, "auth.json"))
	}
	var tomlBuf, redactedBuf strings.Builder
	for _, m := range mcps {
		if m.URL == "" {
			continue
		}
		fmt.Fprintf(&tomlBuf, "[mcp_servers.%s]\nurl = %q\n", m.Name, m.URL)
		fmt.Fprintf(&redactedBuf, "[mcp_servers.%s]\nurl = %q\n", m.Name, m.URL)
		for k, ref := range m.HeaderSecretRefs {
			if val, ok := secrets[ref]; ok {
				fmt.Fprintf(&tomlBuf, "http_headers.%s = %q\n", k, val)
			}
			fmt.Fprintf(&redactedBuf, "http_headers.%s = \"<secretRef:%s>\"\n", k, ref)
		}
		tomlBuf.WriteString("\n")
		redactedBuf.WriteString("\n")
	}
	cfgPath := filepath.Join(codexHome, "config.toml")
	if err := os.WriteFile(cfgPath, []byte(tomlBuf.String()), 0o600); err != nil {
		return err
	}
	res.Env = append(res.Env, "CODEX_HOME="+codexHome)
	res.EnvPreview["CODEX_HOME"] = codexHome
	for _, f := range spec.Folders {
		if f.RealDir != "" {
			res.LaunchArgs = append(res.LaunchArgs, "--add-dir", f.RealDir)
		}
	}
	res.LaunchPreview = fmt.Sprintf("CODEX_HOME=%s\ncodex %s\n\n# config.toml\n%s", codexHome, strings.Join(res.LaunchArgs, " "), strings.TrimSpace(redactedBuf.String()))
	return nil
}

func materializeOpenCode(root string, spec OverlaySpec, skills []SkillInput, mcps []MCPServerInput, secrets map[string]string, res *MaterializedOverlay) error {
	xdg := filepath.Join(root, "xdg")
	ocDir := filepath.Join(xdg, "opencode")
	if err := materializeSkillsInto(filepath.Join(ocDir, "skills"), skills); err != nil {
		return err
	}
	cfgPath := filepath.Join(ocDir, "opencode.json")
	raw, err := json.MarshalIndent(map[string]any{"mcp": buildMCPServersMap(mcps, secrets, false)}, "", "  ")
	if err != nil {
		return err
	}
	if err := os.WriteFile(cfgPath, raw, 0o600); err != nil {
		return err
	}
	res.Env = append(res.Env, "XDG_CONFIG_HOME="+xdg, "OPENCODE_CONFIG="+cfgPath)
	res.EnvPreview["XDG_CONFIG_HOME"] = xdg
	res.EnvPreview["OPENCODE_CONFIG"] = cfgPath
	redacted, err := json.MarshalIndent(map[string]any{"mcp": buildMCPServersMap(mcps, secrets, true)}, "", "  ")
	if err != nil {
		return err
	}
	res.LaunchPreview = fmt.Sprintf("XDG_CONFIG_HOME=%s\nOPENCODE_CONFIG=%s\n\n%s", xdg, cfgPath, string(redacted))
	return nil
}

func materializePi(root string, spec OverlaySpec, skills []SkillInput, mcps []MCPServerInput, secrets map[string]string, res *MaterializedOverlay) error {
	piDir := filepath.Join(root, "pi")
	if err := materializeSkillsInto(filepath.Join(piDir, "skills"), skills); err != nil {
		return err
	}
	mcpPath := filepath.Join(piDir, "mcp.json")
	raw, err := json.MarshalIndent(map[string]any{"mcpServers": buildMCPServersMap(mcps, secrets, false)}, "", "  ")
	if err != nil {
		return err
	}
	if err := os.WriteFile(mcpPath, raw, 0o600); err != nil {
		return err
	}
	res.Env = append(res.Env, "PI_CODING_AGENT_DIR="+piDir)
	res.EnvPreview["PI_CODING_AGENT_DIR"] = piDir
	res.LaunchPreview = fmt.Sprintf("PI_CODING_AGENT_DIR=%s\npi --skills %s", piDir, filepath.Join(piDir, "skills"))
	return nil
}

func materializeAntigravity(root string, spec OverlaySpec, skills []SkillInput, mcps []MCPServerInput, secrets map[string]string, res *MaterializedOverlay) error {
	skillsDir := filepath.Join(root, "skills")
	if err := materializeSkillsInto(skillsDir, skills); err != nil {
		return err
	}
	mcpPath := filepath.Join(root, "mcp.json")
	raw, err := json.MarshalIndent(map[string]any{"mcpServers": buildMCPServersMap(mcps, secrets, false)}, "", "  ")
	if err != nil {
		return err
	}
	if err := os.WriteFile(mcpPath, raw, 0o600); err != nil {
		return err
	}
	res.Env = append(res.Env, "ANTIGRAVITY_SKILLS_DIR="+skillsDir, "ANTIGRAVITY_MCP_CONFIG="+mcpPath)
	res.EnvPreview["ANTIGRAVITY_SKILLS_DIR"] = skillsDir
	res.EnvPreview["ANTIGRAVITY_MCP_CONFIG"] = mcpPath
	res.LaunchPreview = fmt.Sprintf("ANTIGRAVITY_SKILLS_DIR=%s\nANTIGRAVITY_MCP_CONFIG=%s", skillsDir, mcpPath)
	return nil
}

func materializeRoamiNative(root string, spec OverlaySpec, skills []SkillInput, mcps []MCPServerInput, res *MaterializedOverlay) error {
	if err := materializeSkillsInto(filepath.Join(root, "skills"), skills); err != nil {
		return err
	}
	payload := map[string]any{
		"hotReload": true,
		"workdir":   spec.Workdir,
		"skills":    res.SkillNames,
		"mcps":      res.MCPNames,
		"folders":   spec.Folders,
	}
	raw, err := json.MarshalIndent(payload, "", "  ")
	if err != nil {
		return err
	}
	if err := os.WriteFile(filepath.Join(root, "roami-overlay.json"), raw, 0o600); err != nil {
		return err
	}
	res.LaunchPreview = string(raw)
	return nil
}

func materializeMCode(root string, spec OverlaySpec, skills []SkillInput, mcps []MCPServerInput, secrets map[string]string, res *MaterializedOverlay) error {
	skillsDir := filepath.Join(root, "skills")
	if err := materializeSkillsInto(skillsDir, skills); err != nil {
		return err
	}
	mcpPath := filepath.Join(root, "mcp.json")
	raw, err := json.MarshalIndent(map[string]any{"mcpServers": buildMCPServersMapForAgent("mcode", mcps, secrets, false)}, "", "  ")
	if err != nil {
		return err
	}
	if err := os.WriteFile(mcpPath, raw, 0o600); err != nil {
		return err
	}
	res.Env = append(res.Env, "ROAMI_SDK_OVERLAY_DIR="+root)
	res.EnvPreview["ROAMI_SDK_OVERLAY_DIR"] = root
	redacted, err := json.MarshalIndent(map[string]any{"mcpServers": buildMCPServersMapForAgent("mcode", mcps, secrets, true)}, "", "  ")
	if err != nil {
		return err
	}
	res.LaunchPreview = fmt.Sprintf("ROAMI_SDK_OVERLAY_DIR=%s\n\n# mcp.json\n%s", root, string(redacted))
	return nil
}

func materializeGeneric(root string, spec OverlaySpec, skills []SkillInput, mcps []MCPServerInput, secrets map[string]string, res *MaterializedOverlay) error {
	skillsDir := filepath.Join(root, "skills")
	if err := materializeSkillsInto(skillsDir, skills); err != nil {
		return err
	}
	mcpPath := filepath.Join(root, "mcp.json")
	raw, err := json.MarshalIndent(map[string]any{"mcpServers": buildMCPServersMap(mcps, secrets, false)}, "", "  ")
	if err != nil {
		return err
	}
	if err := os.WriteFile(mcpPath, raw, 0o600); err != nil {
		return err
	}
	res.Env = append(res.Env, "ROAMI_SDK_OVERLAY_DIR="+root)
	res.EnvPreview["ROAMI_SDK_OVERLAY_DIR"] = root
	res.LaunchPreview = fmt.Sprintf("ROAMI_SDK_OVERLAY_DIR=%s", root)
	return nil
}

func decodeVirtualBytes(entry VirtualFileEntry) ([]byte, error) {
	if strings.EqualFold(entry.Encoding, "base64") {
		return base64.StdEncoding.DecodeString(entry.Content)
	}
	return []byte(entry.Content), nil
}
