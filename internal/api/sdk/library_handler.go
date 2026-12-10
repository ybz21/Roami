package sdkapi

import (
	"crypto/rand"
	"encoding/hex"
	"errors"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/gin-gonic/gin"
	"github.com/ybz21/Roami/internal/sdk"
)

func newLibraryID(prefix string) string {
	b := make([]byte, 6)
	_, _ = rand.Read(b)
	return prefix + "_" + hex.EncodeToString(b)
}

// UploadSkill POST /api/sdk/skills/upload — uploads a .zip/.tar.gz skill archive,
// multi-file skill folder, standalone SKILL.md, or inline JSON skill into the user's isolated library.
func (h *Handler) UploadSkill(c *gin.Context) {
	if h.Store == nil {
		c.JSON(http.StatusServiceUnavailable, gin.H{"error": gin.H{"code": "STORE_UNAVAILABLE", "message": "SDK persistent store unavailable"}})
		return
	}
	owner := h.requestPrincipal(c)
	policy := h.effectivePolicy(c)
	if !policy.AllowInlineSkills {
		c.JSON(http.StatusForbidden, gin.H{"error": gin.H{"code": "FORBIDDEN_BY_POLICY", "message": "uploading custom skills is disabled by policy"}})
		return
	}

	skillID := newLibraryID("skl")
	destDir := filepath.Join(owner.LibrarySkillsDir(h.DataDir), skillID)
	var meta sdk.SkillMeta
	var source string
	var err error
	enabledDefault := true

	ct := strings.ToLower(c.GetHeader("Content-Type"))
	if strings.HasPrefix(ct, "multipart/form-data") {
		if err := c.Request.ParseMultipartForm(16 << 20); err != nil {
			c.JSON(http.StatusBadRequest, gin.H{"error": gin.H{"code": "BAD_REQUEST", "message": err.Error()}})
			return
		}
		if v := strings.TrimSpace(c.PostForm("enabledDefault")); v == "false" || v == "0" {
			enabledDefault = false
		}

		// Case 1: archive field (.zip / .tar.gz / .tgz)
		if fh, fhErr := c.FormFile("archive"); fhErr == nil && fh != nil {
			f, openErr := fh.Open()
			if openErr != nil {
				c.JSON(http.StatusBadRequest, gin.H{"error": gin.H{"code": "BAD_REQUEST", "message": openErr.Error()}})
				return
			}
			raw, readErr := io.ReadAll(io.LimitReader(f, sdk.DefaultMaxSkillArchiveBytes+1))
			_ = f.Close()
			if readErr != nil {
				c.JSON(http.StatusBadRequest, gin.H{"error": gin.H{"code": "BAD_REQUEST", "message": readErr.Error()}})
				return
			}
			lowerName := strings.ToLower(fh.Filename)
			if strings.HasSuffix(lowerName, ".zip") || strings.HasSuffix(lowerName, ".tar.gz") || strings.HasSuffix(lowerName, ".tgz") {
				source = "upload_archive"
				meta, err = sdk.ExtractSkillArchive(destDir, fh.Filename, raw, sdk.DefaultMaxSkillArchiveBytes, sdk.DefaultMaxSkillFiles)
			} else {
				source = "upload_dir"
				meta, err = sdk.WriteUploadedSkillFiles(destDir, []sdk.VirtualFileEntry{
					{Path: fh.Filename, Content: string(raw)},
				}, sdk.DefaultMaxSkillArchiveBytes, sdk.DefaultMaxSkillFiles)
			}
		} else {
			// Case 2: files[] + optional paths[] (folder upload or single SKILL.md)
			form := c.Request.MultipartForm
			fileHeaders := form.File["files"]
			if len(fileHeaders) == 0 {
				fileHeaders = form.File["file"]
			}
			paths := form.Value["paths"]
			if len(fileHeaders) == 0 {
				c.JSON(http.StatusBadRequest, gin.H{"error": gin.H{"code": "BAD_REQUEST", "message": "archive or files field is required"}})
				return
			}
			if len(fileHeaders) == 1 {
				lowerName := strings.ToLower(fileHeaders[0].Filename)
				if strings.HasSuffix(lowerName, ".zip") || strings.HasSuffix(lowerName, ".tar.gz") || strings.HasSuffix(lowerName, ".tgz") {
					f, openErr := fileHeaders[0].Open()
					if openErr != nil {
						c.JSON(http.StatusBadRequest, gin.H{"error": gin.H{"code": "BAD_REQUEST", "message": openErr.Error()}})
						return
					}
					raw, _ := io.ReadAll(io.LimitReader(f, sdk.DefaultMaxSkillArchiveBytes+1))
					_ = f.Close()
					source = "upload_archive"
					meta, err = sdk.ExtractSkillArchive(destDir, fileHeaders[0].Filename, raw, sdk.DefaultMaxSkillArchiveBytes, sdk.DefaultMaxSkillFiles)
				}
			}
			if source == "" {
				source = "upload_dir"
				entries := make([]sdk.VirtualFileEntry, 0, len(fileHeaders))
				for idx, fh := range fileHeaders {
					f, openErr := fh.Open()
					if openErr != nil {
						c.JSON(http.StatusBadRequest, gin.H{"error": gin.H{"code": "BAD_REQUEST", "message": openErr.Error()}})
						return
					}
					raw, _ := io.ReadAll(io.LimitReader(f, sdk.DefaultMaxSkillArchiveBytes+1))
					_ = f.Close()
					rel := fh.Filename
					if idx < len(paths) && strings.TrimSpace(paths[idx]) != "" {
						rel = strings.TrimSpace(paths[idx])
					}
					entries = append(entries, sdk.VirtualFileEntry{Path: rel, Content: string(raw)})
				}
				meta, err = sdk.WriteUploadedSkillFiles(destDir, entries, sdk.DefaultMaxSkillArchiveBytes, sdk.DefaultMaxSkillFiles)
			}
		}
	} else {
		// JSON upload: { name, description, skillMd, files, enabledDefault }
		var req struct {
			Name           string                 `json:"name"`
			Description    string                 `json:"description"`
			SkillMD        string                 `json:"skillMd"`
			Files          []sdk.VirtualFileEntry `json:"files"`
			EnabledDefault *bool                  `json:"enabledDefault"`
		}
		if bindErr := c.ShouldBindJSON(&req); bindErr != nil {
			c.JSON(http.StatusBadRequest, gin.H{"error": gin.H{"code": "BAD_REQUEST", "message": bindErr.Error()}})
			return
		}
		if req.EnabledDefault != nil {
			enabledDefault = *req.EnabledDefault
		}
		entries := append([]sdk.VirtualFileEntry(nil), req.Files...)
		if strings.TrimSpace(req.SkillMD) != "" {
			md := req.SkillMD
			if !strings.HasPrefix(strings.TrimSpace(md), "---") && strings.TrimSpace(req.Name) != "" {
				md = "---\nname: " + strings.TrimSpace(req.Name) + "\ndescription: " + strings.TrimSpace(req.Description) + "\n---\n\n" + md
			}
			entries = append(entries, sdk.VirtualFileEntry{Path: "SKILL.md", Content: md})
		}
		source = "inline"
		meta, err = sdk.WriteUploadedSkillFiles(destDir, entries, sdk.DefaultMaxSkillArchiveBytes, sdk.DefaultMaxSkillFiles)
	}

	if err != nil {
		_ = os.RemoveAll(destDir)
		writePolicyError(c, err)
		return
	}

	now := time.Now().UTC()
	rec := &sdk.UserSkillRecord{
		ID:             skillID,
		Owner:          owner,
		Name:           meta.Name,
		Description:    meta.Description,
		Source:         source,
		StorageDir:     destDir,
		FileCount:      meta.FileCount,
		TotalBytes:     meta.TotalBytes,
		EnabledDefault: enabledDefault,
		CreatedAt:      now,
		UpdatedAt:      now,
	}
	if err := h.Store.UpsertUserSkill(rec); err != nil {
		_ = os.RemoveAll(destDir)
		c.JSON(http.StatusInternalServerError, gin.H{"error": gin.H{"code": "SKILL_SAVE_FAILED", "message": err.Error()}})
		return
	}
	c.JSON(http.StatusOK, gin.H{"data": rec})
}

// ListSkills GET /api/sdk/skills — lists uploaded skills owned by the caller.
func (h *Handler) ListSkills(c *gin.Context) {
	if h.Store == nil {
		c.JSON(http.StatusOK, gin.H{"data": gin.H{"skills": []any{}}})
		return
	}
	owner := h.requestPrincipal(c)
	rows, err := h.Store.ListUserSkills(owner)
	if err != nil {
		c.JSON(http.StatusInternalServerError, gin.H{"error": gin.H{"code": "LIST_FAILED", "message": err.Error()}})
		return
	}
	c.JSON(http.StatusOK, gin.H{"data": gin.H{"skills": rows}})
}

// PatchSkill PATCH /api/sdk/skills/:id — toggles default enabled state on a user's uploaded skill.
func (h *Handler) PatchSkill(c *gin.Context) {
	if h.Store == nil {
		c.JSON(http.StatusNotFound, gin.H{"error": gin.H{"code": "SKILL_NOT_FOUND"}})
		return
	}
	owner := h.requestPrincipal(c)
	var req struct {
		EnabledDefault *bool `json:"enabledDefault"`
	}
	if err := c.ShouldBindJSON(&req); err != nil || req.EnabledDefault == nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": gin.H{"code": "BAD_REQUEST", "message": "enabledDefault is required"}})
		return
	}
	rec, err := h.Store.SetUserSkillEnabled(owner, c.Param("id"), *req.EnabledDefault)
	if errors.Is(err, sdk.ErrSkillNotFound) {
		c.JSON(http.StatusNotFound, gin.H{"error": gin.H{"code": "SKILL_NOT_FOUND"}})
		return
	}
	if err != nil {
		c.JSON(http.StatusInternalServerError, gin.H{"error": gin.H{"code": "UPDATE_FAILED", "message": err.Error()}})
		return
	}
	c.JSON(http.StatusOK, gin.H{"data": rec})
}

// DeleteSkill DELETE /api/sdk/skills/:id — removes a user's uploaded skill and its isolated storage dir.
func (h *Handler) DeleteSkill(c *gin.Context) {
	if h.Store == nil {
		c.JSON(http.StatusNotFound, gin.H{"error": gin.H{"code": "SKILL_NOT_FOUND"}})
		return
	}
	owner := h.requestPrincipal(c)
	storageDir, err := h.Store.DeleteUserSkill(owner, c.Param("id"))
	if errors.Is(err, sdk.ErrSkillNotFound) {
		c.JSON(http.StatusNotFound, gin.H{"error": gin.H{"code": "SKILL_NOT_FOUND"}})
		return
	}
	if err != nil {
		c.JSON(http.StatusInternalServerError, gin.H{"error": gin.H{"code": "DELETE_FAILED", "message": err.Error()}})
		return
	}
	if storageDir != "" {
		_ = os.RemoveAll(storageDir)
	}
	c.JSON(http.StatusOK, gin.H{"data": gin.H{"deleted": true, "id": c.Param("id")}})
}

// ImportMCPs POST /api/sdk/mcps/import — imports an uploaded mcp.json file or JSON mcpServers map
// into the user's isolated MCP library with strict host & stdio policy validation.
func (h *Handler) ImportMCPs(c *gin.Context) {
	if h.Store == nil {
		c.JSON(http.StatusServiceUnavailable, gin.H{"error": gin.H{"code": "STORE_UNAVAILABLE", "message": "SDK persistent store unavailable"}})
		return
	}
	owner := h.requestPrincipal(c)
	policy := h.effectivePolicy(c)

	var raw []byte
	var err error
	ct := strings.ToLower(c.GetHeader("Content-Type"))
	if strings.HasPrefix(ct, "multipart/form-data") {
		fh, fhErr := c.FormFile("file")
		if fhErr != nil || fh == nil {
			c.JSON(http.StatusBadRequest, gin.H{"error": gin.H{"code": "BAD_REQUEST", "message": "file field (mcp.json) is required"}})
			return
		}
		f, openErr := fh.Open()
		if openErr != nil {
			c.JSON(http.StatusBadRequest, gin.H{"error": gin.H{"code": "BAD_REQUEST", "message": openErr.Error()}})
			return
		}
		raw, err = io.ReadAll(io.LimitReader(f, 2<<20))
		_ = f.Close()
	} else {
		raw, err = io.ReadAll(io.LimitReader(c.Request.Body, 2<<20))
	}
	if err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": gin.H{"code": "BAD_REQUEST", "message": err.Error()}})
		return
	}

	accepted, rejected, parseErr := sdk.ParseMCPImportJSON(raw, policy)
	if parseErr != nil {
		writePolicyError(c, parseErr)
		return
	}

	imported := make([]*sdk.UserMCPRecord, 0, len(accepted))
	now := time.Now().UTC()
	for _, m := range accepted {
		rec := &sdk.UserMCPRecord{
			ID:               newLibraryID("mcp"),
			Owner:            owner,
			Name:             m.Name,
			Transport:        m.Transport,
			URL:              m.URL,
			TemplateID:       m.TemplateID,
			Headers:          m.Headers,
			HeaderSecretRefs: m.HeaderSecretRefs,
			EnabledDefault:   true,
			CreatedAt:        now,
			UpdatedAt:        now,
		}
		if err := h.Store.UpsertUserMCP(rec); err != nil {
			rejected = append(rejected, sdk.MCPImportRejection{Name: m.Name, Code: "SAVE_FAILED", Reason: err.Error()})
			continue
		}
		imported = append(imported, rec)
	}

	c.JSON(http.StatusOK, gin.H{"data": gin.H{
		"imported": imported,
		"rejected": rejected,
	}})
}

// ListMCPs GET /api/sdk/mcps — lists persisted MCP servers owned by the caller (headers redacted).
func (h *Handler) ListMCPs(c *gin.Context) {
	if h.Store == nil {
		c.JSON(http.StatusOK, gin.H{"data": gin.H{"mcps": []any{}}})
		return
	}
	owner := h.requestPrincipal(c)
	rows, err := h.Store.ListUserMCPs(owner)
	if err != nil {
		c.JSON(http.StatusInternalServerError, gin.H{"error": gin.H{"code": "LIST_FAILED", "message": err.Error()}})
		return
	}
	c.JSON(http.StatusOK, gin.H{"data": gin.H{"mcps": rows}})
}

// PatchMCP PATCH /api/sdk/mcps/:id — toggles default enabled state on a user's MCP.
func (h *Handler) PatchMCP(c *gin.Context) {
	if h.Store == nil {
		c.JSON(http.StatusNotFound, gin.H{"error": gin.H{"code": "MCP_NOT_FOUND"}})
		return
	}
	owner := h.requestPrincipal(c)
	var req struct {
		EnabledDefault *bool `json:"enabledDefault"`
	}
	if err := c.ShouldBindJSON(&req); err != nil || req.EnabledDefault == nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": gin.H{"code": "BAD_REQUEST", "message": "enabledDefault is required"}})
		return
	}
	rec, err := h.Store.SetUserMCPEnabled(owner, c.Param("id"), *req.EnabledDefault)
	if errors.Is(err, sdk.ErrMCPNotFound) {
		c.JSON(http.StatusNotFound, gin.H{"error": gin.H{"code": "MCP_NOT_FOUND"}})
		return
	}
	if err != nil {
		c.JSON(http.StatusInternalServerError, gin.H{"error": gin.H{"code": "UPDATE_FAILED", "message": err.Error()}})
		return
	}
	c.JSON(http.StatusOK, gin.H{"data": rec})
}

// DeleteMCP DELETE /api/sdk/mcps/:id — deletes a user's persisted MCP server.
func (h *Handler) DeleteMCP(c *gin.Context) {
	if h.Store == nil {
		c.JSON(http.StatusNotFound, gin.H{"error": gin.H{"code": "MCP_NOT_FOUND"}})
		return
	}
	owner := h.requestPrincipal(c)
	err := h.Store.DeleteUserMCP(owner, c.Param("id"))
	if errors.Is(err, sdk.ErrMCPNotFound) {
		c.JSON(http.StatusNotFound, gin.H{"error": gin.H{"code": "MCP_NOT_FOUND"}})
		return
	}
	if err != nil {
		c.JSON(http.StatusInternalServerError, gin.H{"error": gin.H{"code": "DELETE_FAILED", "message": err.Error()}})
		return
	}
	c.JSON(http.StatusOK, gin.H{"data": gin.H{"deleted": true, "id": c.Param("id")}})
}
