package sdk

import (
	"path/filepath"
	"regexp"
	"strings"
)

// Principal identifies the owning (App, Tenant, User) tuple for multi-user SDK isolation.
type Principal struct {
	AppID    string `json:"appId"`
	TenantID string `json:"tenantId"`
	UserID   string `json:"userId"`
}

var unsafeSegmentRe = regexp.MustCompile(`[^a-zA-Z0-9._-]+`)

// Normalize fills empty fields with safe defaults so ownership checks always compare canonical values.
func (p Principal) Normalize() Principal {
	out := Principal{
		AppID:    strings.TrimSpace(p.AppID),
		TenantID: strings.TrimSpace(p.TenantID),
		UserID:   strings.TrimSpace(p.UserID),
	}
	if out.AppID == "" {
		out.AppID = "default"
	}
	if out.TenantID == "" {
		out.TenantID = "default"
	}
	if out.UserID == "" {
		out.UserID = "admin"
	}
	return out
}

// Equals reports whether two principals represent the exact same owner.
func (p Principal) Equals(other Principal) bool {
	a, b := p.Normalize(), other.Normalize()
	return a.AppID == b.AppID && a.TenantID == b.TenantID && a.UserID == b.UserID
}

// SafePathSegment converts an arbitrary principal identifier into a safe single directory name.
func SafePathSegment(raw string) string {
	cleaned := strings.TrimSpace(raw)
	if cleaned == "" {
		return "default"
	}
	cleaned = unsafeSegmentRe.ReplaceAllString(cleaned, "_")
	cleaned = strings.Trim(cleaned, "._")
	if cleaned == "" || cleaned == "." || cleaned == ".." {
		return "default"
	}
	if len(cleaned) > 64 {
		cleaned = cleaned[:64]
	}
	return cleaned
}

// TenantRoot returns <dataDir>/sdk-tenants/<appId>/<tenantId>/<userId>.
func (p Principal) TenantRoot(dataDir string) string {
	n := p.Normalize()
	return filepath.Join(
		dataDir,
		"sdk-tenants",
		SafePathSegment(n.AppID),
		SafePathSegment(n.TenantID),
		SafePathSegment(n.UserID),
	)
}

// HomeDir returns the isolated HOME directory for this user's SDK agent processes.
func (p Principal) HomeDir(dataDir string) string {
	return filepath.Join(p.TenantRoot(dataDir), "home")
}

// AgentStateDir returns the isolated persistent agent state root (e.g. claude/codex/mcode) for this user.
func (p Principal) AgentStateDir(dataDir, agentKind string) string {
	return filepath.Join(p.TenantRoot(dataDir), "agent-state", SafePathSegment(strings.ToLower(agentKind)))
}

// ManagedWorkspacesDir returns the isolated workspaces root for this user.
func (p Principal) ManagedWorkspacesDir(dataDir string) string {
	return filepath.Join(p.TenantRoot(dataDir), "workspaces")
}

// LibrarySkillsDir returns the isolated uploaded-skill storage root for this user.
func (p Principal) LibrarySkillsDir(dataDir string) string {
	return filepath.Join(p.TenantRoot(dataDir), "library", "skills")
}
