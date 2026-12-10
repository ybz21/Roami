// Package sdk implements server-side policy enforcement, workspace management,
// and isolated per-session runtime overlays for remote Roami Agent UI SDK clients.
package sdk

import (
	"errors"
	"fmt"
	"net/url"
	"os"
	"path/filepath"
	"regexp"
	"strings"
)

var (
	ErrForbiddenPath      = errors.New("FORBIDDEN_BY_POLICY")
	ErrMCPStdioForbidden  = errors.New("MCP_STDIO_FORBIDDEN")
	ErrMCPHostForbidden   = errors.New("MCP_HOST_FORBIDDEN")
	ErrInvalidMCPConfig   = errors.New("INVALID_MCP_CONFIG")
	ErrInvalidSkillConfig = errors.New("INVALID_SKILL_CONFIG")
	ErrInvalidVirtualPath = errors.New("INVALID_VIRTUAL_PATH")
	ErrUploadTooLarge     = errors.New("UPLOAD_TOO_LARGE")
)

var validNameRe = regexp.MustCompile(`^[a-zA-Z0-9][a-zA-Z0-9._-]{0,63}$`)

// Policy describes server-enforced boundaries derived from config + EmbedToken claims.
type Policy struct {
	AllowedRoots          []string
	AllowCreateEphemeral  bool
	AllowWorktree         bool
	MaxUploadBytes        int64
	ReadOnly              bool
	AllowInlineSkills     bool
	AllowedMCPHosts       []string
	AllowedStdioTemplates []string
	SecretBindings        map[string]string
}

// ValidateName ensures an identifier (skill, mcp, folder alias) is safe for filesystem & config keys.
func ValidateName(name string) bool {
	return validNameRe.MatchString(strings.TrimSpace(name))
}

// SanitizeVirtualPath validates a relative path inside a virtual file bundle.
// It rejects absolute paths, parent traversal (".."), null bytes, and drive prefixes.
func SanitizeVirtualPath(raw string) (string, error) {
	if strings.ContainsRune(raw, 0) {
		return "", fmt.Errorf("%w: null byte", ErrInvalidVirtualPath)
	}
	normalized := strings.ReplaceAll(strings.TrimSpace(raw), "\\", "/")
	if normalized == "" || strings.HasPrefix(normalized, "/") {
		return "", fmt.Errorf("%w: must be relative", ErrInvalidVirtualPath)
	}
	if len(normalized) >= 2 && normalized[1] == ':' {
		return "", fmt.Errorf("%w: drive prefix not allowed", ErrInvalidVirtualPath)
	}
	cleaned := filepath.Clean(normalized)
	if cleaned == "." || cleaned == ".." || strings.HasPrefix(cleaned, ".."+string(filepath.Separator)) || filepath.IsAbs(cleaned) {
		return "", fmt.Errorf("%w: traversal rejected", ErrInvalidVirtualPath)
	}
	return cleaned, nil
}

// ResolvePathWithSymlinks resolves symlinks even when the leaf path does not yet exist
// by resolving the deepest existing ancestor and re-appending the remaining segments.
func ResolvePathWithSymlinks(target string) (string, error) {
	abs, err := filepath.Abs(strings.TrimSpace(target))
	if err != nil {
		return "", err
	}
	if real, err := filepath.EvalSymlinks(abs); err == nil {
		return real, nil
	}
	// Walk upward until an existing ancestor is found.
	cur := abs
	var tail []string
	for {
		parent := filepath.Dir(cur)
		if parent == cur {
			return filepath.Clean(abs), nil
		}
		tail = append([]string{filepath.Base(cur)}, tail...)
		cur = parent
		if real, err := filepath.EvalSymlinks(cur); err == nil {
			parts := append([]string{real}, tail...)
			return filepath.Join(parts...), nil
		} else if !errors.Is(err, os.ErrNotExist) {
			return "", err
		}
	}
}

// ValidatePathWithinRoots verifies that target (after symlink resolution) resides inside at least one allowed root.
// An empty roots list denies all host path access unless the path is inside an ephemeral SDK workspace.
func ValidatePathWithinRoots(target string, roots []string) (string, error) {
	if strings.TrimSpace(target) == "" {
		return "", fmt.Errorf("%w: empty path", ErrForbiddenPath)
	}
	resolved, err := ResolvePathWithSymlinks(target)
	if err != nil {
		return "", fmt.Errorf("%w: %v", ErrForbiddenPath, err)
	}
	if len(roots) == 0 {
		return "", fmt.Errorf("%w: no allowed roots configured", ErrForbiddenPath)
	}
	for _, root := range roots {
		r := strings.TrimSpace(root)
		if r == "" {
			continue
		}
		if r == "*" {
			return resolved, nil
		}
		realRoot, err := ResolvePathWithSymlinks(r)
		if err != nil {
			continue
		}
		rel, err := filepath.Rel(realRoot, resolved)
		if err == nil && rel != ".." && !strings.HasPrefix(rel, ".."+string(filepath.Separator)) {
			return resolved, nil
		}
	}
	return "", fmt.Errorf("%w: path outside allowed roots", ErrForbiddenPath)
}

// ValidateSkill checks skill input against policy rules.
func ValidateSkill(skill SkillInput, policy Policy) error {
	if !ValidateName(skill.Name) {
		return fmt.Errorf("%w: invalid skill name %q", ErrInvalidSkillConfig, skill.Name)
	}
	switch skill.Source {
	case "registry":
		return nil
	case "inline":
		if !policy.AllowInlineSkills {
			return fmt.Errorf("%w: inline skills disabled by policy", ErrForbiddenPath)
		}
		if strings.TrimSpace(skill.SkillMD) == "" {
			return fmt.Errorf("%w: inline skillMd is required", ErrInvalidSkillConfig)
		}
		for _, f := range skill.Files {
			if _, err := SanitizeVirtualPath(f.Path); err != nil {
				return err
			}
		}
		return nil
	case "path":
		if _, err := ValidatePathWithinRoots(skill.Path, policy.AllowedRoots); err != nil {
			return err
		}
		return nil
	default:
		return fmt.Errorf("%w: unsupported skill source %q", ErrInvalidSkillConfig, skill.Source)
	}
}

// ValidateMCP validates an MCP server entry and blocks unauthorized stdio or host targets.
func ValidateMCP(mcp MCPServerInput, policy Policy) error {
	if !ValidateName(mcp.Name) {
		return fmt.Errorf("%w: invalid mcp name %q", ErrInvalidMCPConfig, mcp.Name)
	}
	switch mcp.Transport {
	case "ref":
		if strings.TrimSpace(mcp.RefName) == "" {
			return fmt.Errorf("%w: refName is required", ErrInvalidMCPConfig)
		}
		return nil
	case "streamable_http", "sse":
		u, err := url.Parse(strings.TrimSpace(mcp.URL))
		if err != nil || u.Hostname() == "" || (u.Scheme != "https" && u.Scheme != "http") {
			return fmt.Errorf("%w: invalid mcp url", ErrInvalidMCPConfig)
		}
		if u.User != nil || u.Fragment != "" {
			return fmt.Errorf("%w: credentials/fragment not allowed in url", ErrInvalidMCPConfig)
		}
		host := strings.ToLower(u.Hostname())
		if u.Scheme == "http" && host != "127.0.0.1" && host != "localhost" && host != "::1" {
			return fmt.Errorf("%w: plain http only allowed on loopback", ErrInvalidMCPConfig)
		}
		if len(policy.AllowedMCPHosts) > 0 && !hostAllowed(host, policy.AllowedMCPHosts) {
			return fmt.Errorf("%w: host %q not in allowlist", ErrMCPHostForbidden, host)
		}
		return nil
	case "stdio", "stdio_template":
		// Browser SDK cannot supply arbitrary stdio shell commands; only pre-approved template IDs are allowed.
		if strings.TrimSpace(mcp.Command) != "" || strings.TrimSpace(mcp.TemplateID) == "" || len(policy.AllowedStdioTemplates) == 0 {
			return fmt.Errorf("%w: stdio mcp requires server-authorized templateId", ErrMCPStdioForbidden)
		}
		for _, tpl := range policy.AllowedStdioTemplates {
			if tpl == mcp.TemplateID {
				return nil
			}
		}
		return fmt.Errorf("%w: template %q not authorized", ErrMCPStdioForbidden, mcp.TemplateID)
	default:
		return fmt.Errorf("%w: unsupported transport %q", ErrInvalidMCPConfig, mcp.Transport)
	}
}

func hostAllowed(host string, allowlist []string) bool {
	for _, entry := range allowlist {
		e := strings.ToLower(strings.TrimSpace(entry))
		if e == "" {
			continue
		}
		if e == "*" || e == host {
			return true
		}
		if strings.HasPrefix(e, "*.") && strings.HasSuffix(host, e[1:]) {
			return true
		}
	}
	return false
}
