package swarmapi

import (
	"bytes"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/gin-gonic/gin"
	"github.com/ybz21/Roami/internal/storage"
	"github.com/ybz21/Roami/internal/swarm"
)

func TestGovernanceRoutesSlugArtifactsAndMemory(t *testing.T) {
	gin.SetMode(gin.TestMode)
	tmp := t.TempDir()
	projectDir := filepath.Join(tmp, "proj")
	if err := os.MkdirAll(projectDir, 0755); err != nil {
		t.Fatalf("mkdir projectDir: %v", err)
	}
	store, err := swarm.OpenStore(storage.Paths{
		Home:     tmp,
		Data:     tmp,
		Database: filepath.Join(tmp, "database"),
	})
	if err != nil {
		t.Fatalf("OpenStore: %v", err)
	}
	defer store.Close()

	svc := swarm.NewService(swarm.ServiceOptions{Store: store})
	r := gin.New()
	MountLocal(r, svc)

	doReq := func(method, path string, headers map[string]string, body any) *httptest.ResponseRecorder {
		t.Helper()
		var buf bytes.Buffer
		if body != nil {
			if err := json.NewEncoder(&buf).Encode(body); err != nil {
				t.Fatalf("encode body: %v", err)
			}
		}
		req := httptest.NewRequest(method, path, &buf)
		if body != nil {
			req.Header.Set("Content-Type", "application/json")
		}
		for k, v := range headers {
			req.Header.Set(k, v)
		}
		w := httptest.NewRecorder()
		r.ServeHTTP(w, req)
		return w
	}

	// 1. Create swarm with explicit slug and members.
	w := doReq(http.MethodPost, "/api/v2/swarms", nil, map[string]any{
		"name":       "宣传团队",
		"slug":       "promo",
		"projectDir": projectDir,
		"members": []map[string]any{
			{"name": "Main", "role": "main", "executor": "claude"},
			{"name": "Data", "slug": "data", "role": "member", "executor": "codex"},
		},
	})
	if w.Code != http.StatusCreated {
		t.Fatalf("create swarm status=%d body=%s", w.Code, w.Body.String())
	}
	var createResp struct {
		Data swarm.SwarmSnapshot `json:"data"`
	}
	if err := json.Unmarshal(w.Body.Bytes(), &createResp); err != nil {
		t.Fatalf("decode createResp: %v", err)
	}
	swarmID := createResp.Data.Swarm.ID
	var mainID, dataID string
	for _, m := range createResp.Data.Members {
		if m.Role == swarm.RoleMain {
			mainID = m.ID
		} else {
			dataID = m.ID
		}
	}

	// 2. PATCH slug rejected with 400 ERR_SLUG_IMMUTABLE; POST slug-rename succeeds.
	w = doReq(http.MethodPatch, "/api/v2/swarms/"+swarmID, nil, map[string]any{"slug": "bad"})
	if w.Code != http.StatusBadRequest || !strings.Contains(w.Body.String(), "ERR_SLUG_IMMUTABLE") {
		t.Fatalf("PATCH slug expected 400 ERR_SLUG_IMMUTABLE, got %d %s", w.Code, w.Body.String())
	}
	w = doReq(http.MethodPost, "/api/v2/swarms/"+swarmID+"/slug-rename", nil, map[string]any{"slug": "growth"})
	if w.Code != http.StatusOK || !strings.Contains(w.Body.String(), `"slug":"growth"`) {
		t.Fatalf("POST slug-rename = %d %s", w.Code, w.Body.String())
	}
	w = doReq(http.MethodPost, "/api/v2/swarms/"+swarmID+"/members/data/slug-rename", nil, map[string]any{"slug": "metrics"})
	if w.Code != http.StatusOK || !strings.Contains(w.Body.String(), `"slug":"metrics"`) {
		t.Fatalf("POST member slug-rename = %d %s", w.Code, w.Body.String())
	}

	// 3. Submit artifact (with kind + flat JSON + warnings), list, archive, delete.
	artFile := filepath.Join(projectDir, "reports", "weekly.md")
	if err := os.MkdirAll(filepath.Dir(artFile), 0755); err != nil {
		t.Fatalf("mkdir reports: %v", err)
	}
	if err := os.WriteFile(artFile, []byte("# Weekly"), 0644); err != nil {
		t.Fatalf("write weekly: %v", err)
	}
	w = doReq(http.MethodPost, "/api/v2/swarms/"+swarmID+"/artifacts", map[string]string{
		HeaderMemberID: dataID,
	}, map[string]any{
		"path":    "reports/weekly.md",
		"summary": "周报",
		"kind":    "evidence",
	})
	if w.Code != http.StatusCreated {
		t.Fatalf("submit artifact = %d %s", w.Code, w.Body.String())
	}
	var artResp struct {
		Data swarm.SubmitArtifactResult `json:"data"`
	}
	if err := json.Unmarshal(w.Body.Bytes(), &artResp); err != nil {
		t.Fatalf("decode artResp: %v", err)
	}
	if artResp.Data.Kind != "evidence" || artResp.Data.Revision != 1 || len(artResp.Data.Warnings) == 0 {
		t.Fatalf("unexpected artResp: %+v", artResp.Data)
	}
	artID := artResp.Data.ID

	w = doReq(http.MethodGet, "/api/v2/swarms/"+swarmID+"/artifacts?kind=evidence&archived=active", nil, nil)
	if w.Code != http.StatusOK || !strings.Contains(w.Body.String(), artID) {
		t.Fatalf("list artifacts = %d %s", w.Code, w.Body.String())
	}
	w = doReq(http.MethodPatch, "/api/v2/swarms/"+swarmID+"/artifacts/"+artID, nil, map[string]any{"archived": true})
	if w.Code != http.StatusOK || !strings.Contains(w.Body.String(), `"archived":true`) {
		t.Fatalf("archive artifact = %d %s", w.Code, w.Body.String())
	}
	w = doReq(http.MethodDelete, "/api/v2/swarms/"+swarmID+"/artifacts/"+artID, nil, nil)
	if w.Code != http.StatusOK {
		t.Fatalf("delete artifact = %d %s", w.Code, w.Body.String())
	}

	// 4. Managed memory routes: forbidden for member on team, allowed for main, append, compact, status.
	w = doReq(http.MethodPut, "/api/v2/swarms/"+swarmID+"/memory", map[string]string{
		HeaderMemberID: dataID,
	}, map[string]any{"scope": "team", "content": "# denied"})
	if w.Code != http.StatusForbidden || !strings.Contains(w.Body.String(), "ERR_MEMORY_FORBIDDEN") {
		t.Fatalf("member PUT team memory = %d %s", w.Code, w.Body.String())
	}

	w = doReq(http.MethodPut, "/api/v2/swarms/"+swarmID+"/memory", map[string]string{
		HeaderMemberID: mainID,
	}, map[string]any{"scope": "team", "content": "# Team\n- [2026-12-21] rule 1\n"})
	if w.Code != http.StatusOK {
		t.Fatalf("main PUT team memory = %d %s", w.Code, w.Body.String())
	}

	w = doReq(http.MethodPost, "/api/v2/swarms/"+swarmID+"/memory/append", map[string]string{
		HeaderMemberID: dataID,
	}, map[string]any{"scope": "member", "entry": "[2026-12-21] learned tip"})
	if w.Code != http.StatusOK || !strings.Contains(w.Body.String(), "learned tip") {
		t.Fatalf("member POST memory append = %d %s", w.Code, w.Body.String())
	}

	w = doReq(http.MethodGet, "/api/v2/swarms/"+swarmID+"/memory?scope=team", nil, nil)
	if w.Code != http.StatusOK || !strings.Contains(w.Body.String(), "rule 1") {
		t.Fatalf("GET team memory = %d %s", w.Code, w.Body.String())
	}

	w = doReq(http.MethodPost, "/api/v2/swarms/"+swarmID+"/memory/compact", map[string]string{
		HeaderMemberID: mainID,
	}, map[string]any{"scope": "team"})
	if w.Code != http.StatusOK {
		t.Fatalf("POST memory compact = %d %s", w.Code, w.Body.String())
	}

	w = doReq(http.MethodGet, "/api/v2/swarms/"+swarmID+"/memory/status", nil, nil)
	if w.Code != http.StatusOK || !strings.Contains(w.Body.String(), `"teamSlug":"growth"`) {
		t.Fatalf("GET memory status = %d %s", w.Code, w.Body.String())
	}
	// P1-1 cross-track contract check: items[], limitBytes, limitLines, overLimit must be present.
	var statusResp struct {
		Data struct {
			Items  []map[string]any `json:"items"`
			Scopes []map[string]any `json:"scopes"`
		} `json:"data"`
	}
	if err := json.Unmarshal(w.Body.Bytes(), &statusResp); err != nil {
		t.Fatalf("decode memory status: %v", err)
	}
	if len(statusResp.Data.Items) == 0 || len(statusResp.Data.Items) != len(statusResp.Data.Scopes) {
		t.Fatalf("expected non-empty items matching scopes, got items=%d scopes=%d", len(statusResp.Data.Items), len(statusResp.Data.Scopes))
	}
	first := statusResp.Data.Items[0]
	for _, field := range []string{"limitBytes", "limitLines", "overLimit", "drifted", "bytes", "lines", "path"} {
		if _, ok := first[field]; !ok {
			t.Errorf("memory status item missing Track C contract field %q: %#v", field, first)
		}
	}

	// P2-3: non-main member forbidden from renaming team slug via HTTP route.
	w = doReq(http.MethodPost, "/api/v2/swarms/"+swarmID+"/slug-rename", map[string]string{
		HeaderMemberID: dataID,
	}, map[string]any{"slug": "hijacked"})
	if w.Code != http.StatusForbidden {
		t.Fatalf("non-main POST slug-rename = %d %s, want 403", w.Code, w.Body.String())
	}

	// P2-8: conflicting member headers rejected with 403 SWARM_SCOPE_MISMATCH.
	w = doReq(http.MethodGet, "/api/v2/swarms/"+swarmID+"/memory?scope=team", map[string]string{
		HeaderMemberID:    mainID,
		HeaderSwarmMember: dataID,
	}, nil)
	if w.Code != http.StatusForbidden || !strings.Contains(w.Body.String(), "SWARM_SCOPE_MISMATCH") {
		t.Fatalf("conflicting headers GET memory = %d %s, want 403 SWARM_SCOPE_MISMATCH", w.Code, w.Body.String())
	}
}
