package sdk

import (
	"archive/tar"
	"archive/zip"
	"bytes"
	"compress/gzip"
	"encoding/json"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
)

const (
	DefaultMaxSkillArchiveBytes int64 = 10 << 20 // 10MB uncompressed cap
	DefaultMaxSkillFiles        int   = 200
)

// SkillMeta holds parsed metadata from SKILL.md YAML frontmatter.
type SkillMeta struct {
	Name        string
	Description string
	FileCount   int
	TotalBytes  int64
}

// MCPImportRejection reports a rejected entry during batch mcp.json import.
type MCPImportRejection struct {
	Name   string `json:"name"`
	Code   string `json:"code"`
	Reason string `json:"reason"`
}

// ExtractSkillArchive safely extracts a .zip or .tar.gz skill package into destDir,
// preventing Zip Slip, Zip Bomb, and symlink escapes.
func ExtractSkillArchive(destDir, filename string, data []byte, maxBytes int64, maxFiles int) (SkillMeta, error) {
	if maxBytes <= 0 {
		maxBytes = DefaultMaxSkillArchiveBytes
	}
	if maxFiles <= 0 {
		maxFiles = DefaultMaxSkillFiles
	}
	if err := os.MkdirAll(destDir, 0o700); err != nil {
		return SkillMeta{}, err
	}
	lower := strings.ToLower(strings.TrimSpace(filename))
	var files map[string][]byte
	var err error
	switch {
	case strings.HasSuffix(lower, ".zip"):
		files, err = readZipEntries(data, maxBytes, maxFiles)
	case strings.HasSuffix(lower, ".tar.gz") || strings.HasSuffix(lower, ".tgz"):
		files, err = readTarGzEntries(data, maxBytes, maxFiles)
	default:
		return SkillMeta{}, fmt.Errorf("%w: unsupported archive format %q (use .zip or .tar.gz)", ErrInvalidSkillConfig, filename)
	}
	if err != nil {
		return SkillMeta{}, err
	}
	return materializeUploadedSkillFiles(destDir, files)
}

// WriteUploadedSkillFiles validates and writes uploaded directory files or a standalone SKILL.md into destDir.
func WriteUploadedSkillFiles(destDir string, entries []VirtualFileEntry, maxBytes int64, maxFiles int) (SkillMeta, error) {
	if maxBytes <= 0 {
		maxBytes = DefaultMaxSkillArchiveBytes
	}
	if maxFiles <= 0 {
		maxFiles = DefaultMaxSkillFiles
	}
	if len(entries) == 0 {
		return SkillMeta{}, fmt.Errorf("%w: no skill files provided", ErrInvalidSkillConfig)
	}
	if len(entries) > maxFiles {
		return SkillMeta{}, fmt.Errorf("%w: too many files (%d > %d)", ErrUploadTooLarge, len(entries), maxFiles)
	}
	files := make(map[string][]byte, len(entries))
	var total int64
	for _, e := range entries {
		rel, err := SanitizeVirtualPath(e.Path)
		if err != nil {
			return SkillMeta{}, err
		}
		raw, err := decodeVirtualBytes(e)
		if err != nil {
			return SkillMeta{}, err
		}
		total += int64(len(raw))
		if total > maxBytes {
			return SkillMeta{}, fmt.Errorf("%w: skill package exceeds %d bytes", ErrUploadTooLarge, maxBytes)
		}
		files[filepath.ToSlash(rel)] = raw
	}
	return materializeUploadedSkillFiles(destDir, files)
}

func readZipEntries(data []byte, maxBytes int64, maxFiles int) (map[string][]byte, error) {
	zr, err := zip.NewReader(bytes.NewReader(data), int64(len(data)))
	if err != nil {
		return nil, fmt.Errorf("%w: invalid zip: %v", ErrInvalidSkillConfig, err)
	}
	files := make(map[string][]byte)
	var total int64
	for _, f := range zr.File {
		if f.FileInfo().IsDir() {
			continue
		}
		if f.Mode()&os.ModeSymlink != 0 {
			return nil, fmt.Errorf("%w: symlinks are forbidden in uploaded skill archives", ErrInvalidVirtualPath)
		}
		if strings.HasPrefix(filepath.Base(f.Name), "._") || strings.Contains(f.Name, "__MACOSX/") {
			continue
		}
		rel, err := SanitizeVirtualPath(f.Name)
		if err != nil {
			return nil, err
		}
		if len(files) >= maxFiles {
			return nil, fmt.Errorf("%w: archive exceeds max file count (%d)", ErrUploadTooLarge, maxFiles)
		}
		rc, err := f.Open()
		if err != nil {
			return nil, err
		}
		limited := io.LimitReader(rc, maxBytes-total+1)
		raw, readErr := io.ReadAll(limited)
		_ = rc.Close()
		if readErr != nil {
			return nil, readErr
		}
		total += int64(len(raw))
		if total > maxBytes {
			return nil, fmt.Errorf("%w: uncompressed skill exceeds %d bytes", ErrUploadTooLarge, maxBytes)
		}
		files[filepath.ToSlash(rel)] = raw
	}
	return files, nil
}

func readTarGzEntries(data []byte, maxBytes int64, maxFiles int) (map[string][]byte, error) {
	gz, err := gzip.NewReader(bytes.NewReader(data))
	if err != nil {
		return nil, fmt.Errorf("%w: invalid gzip: %v", ErrInvalidSkillConfig, err)
	}
	defer gz.Close()
	tr := tar.NewReader(gz)
	files := make(map[string][]byte)
	var total int64
	for {
		hdr, err := tr.Next()
		if err == io.EOF {
			break
		}
		if err != nil {
			return nil, fmt.Errorf("%w: invalid tar: %v", ErrInvalidSkillConfig, err)
		}
		if hdr.Typeflag == tar.TypeDir {
			continue
		}
		if hdr.Typeflag == tar.TypeSymlink || hdr.Typeflag == tar.TypeLink {
			return nil, fmt.Errorf("%w: symlinks are forbidden in uploaded skill archives", ErrInvalidVirtualPath)
		}
		if hdr.Typeflag != tar.TypeReg {
			continue
		}
		if strings.HasPrefix(filepath.Base(hdr.Name), "._") || strings.Contains(hdr.Name, "__MACOSX/") {
			continue
		}
		rel, err := SanitizeVirtualPath(hdr.Name)
		if err != nil {
			return nil, err
		}
		if len(files) >= maxFiles {
			return nil, fmt.Errorf("%w: archive exceeds max file count (%d)", ErrUploadTooLarge, maxFiles)
		}
		raw, err := io.ReadAll(io.LimitReader(tr, maxBytes-total+1))
		if err != nil {
			return nil, err
		}
		total += int64(len(raw))
		if total > maxBytes {
			return nil, fmt.Errorf("%w: uncompressed skill exceeds %d bytes", ErrUploadTooLarge, maxBytes)
		}
		files[filepath.ToSlash(rel)] = raw
	}
	return files, nil
}

// stripCommonPrefix normalizes archives where all files sit under a single top folder (e.g. my-skill/SKILL.md -> SKILL.md).
func stripCommonPrefix(files map[string][]byte) (map[string][]byte, string) {
	if _, ok := files["SKILL.md"]; ok {
		return files, ""
	}
	var prefix string
	for path := range files {
		idx := strings.IndexByte(path, '/')
		if idx <= 0 {
			return files, ""
		}
		top := path[:idx]
		if prefix == "" {
			prefix = top
		} else if prefix != top {
			return files, ""
		}
	}
	if prefix == "" {
		return files, ""
	}
	out := make(map[string][]byte, len(files))
	for path, raw := range files {
		out[strings.TrimPrefix(path, prefix+"/")] = raw
	}
	return out, prefix
}

func materializeUploadedSkillFiles(destDir string, rawFiles map[string][]byte) (SkillMeta, error) {
	files, folderHint := stripCommonPrefix(rawFiles)
	skillMD, hasSkillMD := files["SKILL.md"]
	if !hasSkillMD {
		// Allow single uploaded .md file to be normalized into SKILL.md.
		if len(files) == 1 {
			for k, v := range files {
				if strings.HasSuffix(strings.ToLower(k), ".md") {
					skillMD = v
					hasSkillMD = true
					if folderHint == "" {
						folderHint = strings.TrimSuffix(filepath.Base(k), filepath.Ext(k))
					}
					files = map[string][]byte{"SKILL.md": v}
				}
			}
		}
	}
	if !hasSkillMD || len(bytes.TrimSpace(skillMD)) == 0 {
		return SkillMeta{}, fmt.Errorf("%w: SKILL.md is required at the root of an uploaded skill", ErrInvalidSkillConfig)
	}

	name, desc := parseFrontmatter(string(skillMD))
	if name == "" {
		name = SafePathSegment(folderHint)
	}
	if !ValidateName(name) {
		return SkillMeta{}, fmt.Errorf("%w: invalid skill name %q (must match [a-zA-Z0-9][a-zA-Z0-9._-]{0,63})", ErrInvalidSkillConfig, name)
	}

	if err := os.RemoveAll(destDir); err != nil {
		return SkillMeta{}, err
	}
	if err := os.MkdirAll(destDir, 0o700); err != nil {
		return SkillMeta{}, err
	}
	var total int64
	for rel, data := range files {
		cleanRel, err := SanitizeVirtualPath(rel)
		if err != nil {
			return SkillMeta{}, err
		}
		full := filepath.Join(destDir, cleanRel)
		if err := os.MkdirAll(filepath.Dir(full), 0o700); err != nil {
			return SkillMeta{}, err
		}
		if err := os.WriteFile(full, data, 0o600); err != nil {
			return SkillMeta{}, err
		}
		total += int64(len(data))
	}
	return SkillMeta{
		Name:        name,
		Description: desc,
		FileCount:   len(files),
		TotalBytes:  total,
	}, nil
}

func parseFrontmatter(md string) (name, desc string) {
	trimmed := strings.TrimSpace(md)
	if !strings.HasPrefix(trimmed, "---") {
		return "", ""
	}
	rest := trimmed[3:]
	end := strings.Index(rest, "\n---")
	if end < 0 {
		return "", ""
	}
	block := rest[:end]
	for _, line := range strings.Split(block, "\n") {
		k, v, ok := strings.Cut(line, ":")
		if !ok {
			continue
		}
		key := strings.ToLower(strings.TrimSpace(k))
		val := strings.Trim(strings.TrimSpace(v), `"'`)
		switch key {
		case "name":
			name = val
		case "description":
			desc = val
		}
	}
	return name, desc
}

// ParseMCPImportJSON parses standard {"mcpServers": {...}} or {"servers": [...]} JSON into validated MCPServerInput items.
func ParseMCPImportJSON(raw []byte, policy Policy) ([]MCPServerInput, []MCPImportRejection, error) {
	trimmed := bytes.TrimSpace(raw)
	if len(trimmed) == 0 {
		return nil, nil, fmt.Errorf("%w: empty MCP configuration", ErrInvalidMCPConfig)
	}
	var wrapper struct {
		MCPServers map[string]struct {
			Type             string            `json:"type"`
			Transport        string            `json:"transport"`
			URL              string            `json:"url"`
			Command          string            `json:"command"`
			Args             []string          `json:"args"`
			TemplateID       string            `json:"templateId"`
			Headers          map[string]string `json:"headers"`
			HeaderSecretRefs map[string]string `json:"headerSecretRefs"`
		} `json:"mcpServers"`
		Servers []MCPServerInput `json:"servers"`
	}
	if err := json.Unmarshal(trimmed, &wrapper); err != nil {
		return nil, nil, fmt.Errorf("%w: invalid JSON: %v", ErrInvalidMCPConfig, err)
	}

	candidates := make([]MCPServerInput, 0)
	if len(wrapper.MCPServers) > 0 {
		for name, entry := range wrapper.MCPServers {
			transport := strings.TrimSpace(entry.Transport)
			if transport == "" {
				transport = strings.TrimSpace(entry.Type)
			}
			if transport == "" {
				if strings.TrimSpace(entry.Command) != "" {
					transport = "stdio"
				} else if strings.TrimSpace(entry.TemplateID) != "" {
					transport = "stdio_template"
				} else {
					transport = "streamable_http"
				}
			}
			// Normalize common aliases ("http" -> "streamable_http").
			if strings.EqualFold(transport, "http") {
				transport = "streamable_http"
			}
			candidates = append(candidates, MCPServerInput{
				Name:             strings.TrimSpace(name),
				Transport:        transport,
				URL:              strings.TrimSpace(entry.URL),
				Command:          strings.TrimSpace(entry.Command),
				TemplateID:       strings.TrimSpace(entry.TemplateID),
				Headers:          entry.Headers,
				HeaderSecretRefs: entry.HeaderSecretRefs,
			})
		}
	}
	candidates = append(candidates, wrapper.Servers...)
	if len(candidates) == 0 {
		return nil, nil, fmt.Errorf("%w: no mcpServers entries found in JSON", ErrInvalidMCPConfig)
	}

	var accepted []MCPServerInput
	var rejected []MCPImportRejection
	for _, item := range candidates {
		if err := ValidateMCP(item, policy); err != nil {
			code := "INVALID_MCP_CONFIG"
			switch {
			case strings.Contains(err.Error(), ErrMCPStdioForbidden.Error()):
				code = "MCP_STDIO_FORBIDDEN"
			case strings.Contains(err.Error(), ErrMCPHostForbidden.Error()):
				code = "MCP_HOST_FORBIDDEN"
			}
			rejected = append(rejected, MCPImportRejection{
				Name:   item.Name,
				Code:   code,
				Reason: err.Error(),
			})
			continue
		}
		accepted = append(accepted, item)
	}
	return accepted, rejected, nil
}

// MergeOverlayCapabilities merges capabilities with deterministic priority:
// Host Locked > Session Explicit > User Library Enabled Default.
func MergeOverlayCapabilities(
	sessionSkills []SkillInput,
	userSkills []*UserSkillRecord,
	sessionMCPs []MCPServerInput,
	userMCPs []*UserMCPRecord,
) ([]SkillInput, []MCPServerInput) {
	skillOrder := make([]string, 0, len(sessionSkills)+len(userSkills))
	skillMap := make(map[string]SkillInput)

	putSkill := func(s SkillInput, locked bool) {
		key := strings.ToLower(strings.TrimSpace(s.Name))
		if key == "" {
			return
		}
		if prev, exists := skillMap[key]; exists {
			if prev.Locked && !locked {
				return
			}
		} else {
			skillOrder = append(skillOrder, key)
		}
		skillMap[key] = s
	}

	// Lowest priority first: user library enabled defaults.
	for _, u := range userSkills {
		if !u.EnabledDefault {
			continue
		}
		en := true
		putSkill(SkillInput{
			ID:          u.ID,
			Source:      "path",
			Name:        u.Name,
			Description: u.Description,
			Path:        u.StorageDir,
			Enabled:     &en,
		}, false)
	}
	// Session explicit (non-locked), then host locked (highest priority).
	for _, s := range sessionSkills {
		if !s.Locked {
			putSkill(s, false)
		}
	}
	for _, s := range sessionSkills {
		if s.Locked {
			putSkill(s, true)
		}
	}

	mergedSkills := make([]SkillInput, 0, len(skillOrder))
	for _, k := range skillOrder {
		mergedSkills = append(mergedSkills, skillMap[k])
	}

	mcpOrder := make([]string, 0, len(sessionMCPs)+len(userMCPs))
	mcpMap := make(map[string]MCPServerInput)
	putMCP := func(m MCPServerInput, locked bool) {
		key := strings.ToLower(strings.TrimSpace(m.Name))
		if key == "" {
			return
		}
		if prev, exists := mcpMap[key]; exists {
			if prev.Locked && !locked {
				return
			}
		} else {
			mcpOrder = append(mcpOrder, key)
		}
		mcpMap[key] = m
	}

	for _, u := range userMCPs {
		if !u.EnabledDefault {
			continue
		}
		en := true
		putMCP(MCPServerInput{
			ID:               u.ID,
			Name:             u.Name,
			Transport:        u.Transport,
			URL:              u.URL,
			TemplateID:       u.TemplateID,
			Headers:          u.Headers,
			HeaderSecretRefs: u.HeaderSecretRefs,
			Enabled:          &en,
		}, false)
	}
	for _, m := range sessionMCPs {
		if !m.Locked {
			putMCP(m, false)
		}
	}
	for _, m := range sessionMCPs {
		if m.Locked {
			putMCP(m, true)
		}
	}

	mergedMCPs := make([]MCPServerInput, 0, len(mcpOrder))
	for _, k := range mcpOrder {
		mergedMCPs = append(mergedMCPs, mcpMap[k])
	}
	return mergedSkills, mergedMCPs
}
