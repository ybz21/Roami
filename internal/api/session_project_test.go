package api

import (
	"bytes"
	"context"
	"encoding/json"
	"net/http/httptest"
	"os"
	"path/filepath"
	"testing"

	"github.com/ybz21/Roami/internal/api/internal/apitest"
	"github.com/ybz21/Roami/internal/project"

	sessionbackend "github.com/ybz21/Roami/internal/session/backend"

	life "github.com/ybz21/Roami/internal/session/lifecycle"

	metadb "github.com/ybz21/Roami/internal/storage"
	"github.com/ybz21/Roami/internal/worktree"
)

func TestProjectsCatalogAndSessionProjectEnrichment(t *testing.T) {
	a, router, _ := projectFacadeFixture(t)
	root := t.TempDir()
	gitDir := filepath.Join(root, "alpha")
	plainDir := filepath.Join(root, "beta")
	if err := os.MkdirAll(filepath.Join(gitDir, ".git"), 0755); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(plainDir, 0755); err != nil {
		t.Fatal(err)
	}
	alphaKey, _ := a.Projects.Add(gitDir, "Alpha")
	betaKey, _ := a.Projects.Add(plainDir, "Beta")
	a.Projects.SetPrefs(betaKey, func(p *project.Prefs) { p.Pinned = true })

	router.GET("/projects/catalog", a.ProjectsCatalog)
	w := httptest.NewRecorder()
	router.ServeHTTP(w, httptest.NewRequest("GET", "/projects/catalog", nil))
	if w.Code != 200 {
		t.Fatalf("catalog status=%d body=%s", w.Code, w.Body)
	}
	var cat struct {
		Data struct {
			Projects []struct {
				Key string
				Git bool
			} `json:"projects"`
		} `json:"data"`
	}
	if err := json.Unmarshal(w.Body.Bytes(), &cat); err != nil {
		t.Fatal(err)
	}
	if len(cat.Data.Projects) < 2 {
		t.Fatalf("expected catalog projects, got %+v", cat.Data.Projects)
	}
	// Pinned Beta comes before Alpha.
	if cat.Data.Projects[0].Key != betaKey || cat.Data.Projects[0].Git {
		t.Fatalf("expected pinned non-git Beta first, got %+v", cat.Data.Projects[0])
	}
	var alphaFound bool
	for _, p := range cat.Data.Projects {
		if p.Key == alphaKey {
			alphaFound = true
			if !p.Git {
				t.Fatalf("expected Alpha git=true, got %+v", p)
			}
		}
	}
	if !alphaFound {
		t.Fatalf("Alpha missing from catalog: %+v", cat.Data.Projects)
	}

	// Verify /sessions enriches project_id from dir/repo and clears stale project_id.
	bin := filepath.Join(t.TempDir(), "sessions-cli")
	payload := `[{"name":"in-alpha","dir":` + jsonString(filepath.Join(gitDir, ".worktrees", "wt1")) + `},` +
		`{"name":"stale-proj","project_id":"deleted-project","dir":"/tmp/outside"},` +
		`{"name":"already-set","project_id":` + jsonString(betaKey) + `}]`
	script := "#!/bin/sh\n[ \"$*\" = 'ls --json' ] || exit 1\ncat <<'JSON'\n" + payload + "\nJSON\n"
	if err := os.WriteFile(bin, []byte(script), 0700); err != nil {
		t.Fatal(err)
	}
	a.CLI = apitest.Command{Bin: bin}
	a.WT = worktree.New(t.TempDir(), a.Meta)
	router.GET("/sessions", a.Sessions)
	sw := httptest.NewRecorder()
	router.ServeHTTP(sw, httptest.NewRequest("GET", "/sessions", nil))
	if sw.Code != 200 {
		t.Fatalf("sessions status=%d body=%s", sw.Code, sw.Body)
	}
	var sess []map[string]any
	if err := json.Unmarshal(sw.Body.Bytes(), &sess); err != nil {
		t.Fatal(err)
	}
	byName := map[string]map[string]any{}
	for _, s := range sess {
		byName[s["name"].(string)] = s
	}
	if got := byName["in-alpha"]["project_id"]; got != alphaKey {
		t.Fatalf("in-alpha project_id = %v, want %q", got, alphaKey)
	}
	if _, exists := byName["stale-proj"]["project_id"]; exists {
		t.Fatalf("stale project_id should be stripped, got %+v", byName["stale-proj"])
	}
	if got := byName["already-set"]["project_id"]; got != betaKey {
		t.Fatalf("already-set project_id = %v, want %q", got, betaKey)
	}
}

func TestLifecycleAcceptResolvesProjectID(t *testing.T) {
	a, router, _ := projectFacadeFixture(t)
	home := t.TempDir()
	db, err := metadb.Open(home, metadb.Options{DataDir: home})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = metadb.Discard(db.Path()) })
	a.Lifecycle = life.New(db, db.Path())
	projDir := filepath.Join(t.TempDir(), "myrepo")
	workDir := filepath.Join(projDir, ".worktrees", "feat")
	if err := os.MkdirAll(workDir, 0755); err != nil {
		t.Fatal(err)
	}
	projKey, _ := a.Projects.Add(projDir, "MyRepo")

	router.POST("/session-lifecycle/operations", a.LifecycleAccept)
	body, _ := json.Marshal(map[string]any{
		"kind":       "create",
		"requestKey": "req-resolve-project-id-001",
		"intent": map[string]any{
			"dir":      workDir,
			"worktree": true,
		},
	})
	w := httptest.NewRecorder()
	req := httptest.NewRequest("POST", "/session-lifecycle/operations", bytes.NewReader(body))
	req.Header.Set("Content-Type", "application/json")
	router.ServeHTTP(w, req)
	if w.Code != 202 {
		t.Fatalf("lifecycle accept status=%d body=%s", w.Code, w.Body)
	}
	var resp struct {
		Data life.Operation `json:"data"`
	}
	if err := json.Unmarshal(w.Body.Bytes(), &resp); err != nil {
		t.Fatal(err)
	}
	if resp.Data.Intent.ProjectID != projKey {
		t.Fatalf("accepted operation intent.projectId = %q, want %q", resp.Data.Intent.ProjectID, projKey)
	}
	// Retry with the same requestKey after a different/newly registered project directory must remain idempotent (202, not 409).
	subKey, _ := a.Projects.Add(workDir, "SubWorkDir")
	if subKey == projKey {
		t.Fatalf("expected distinct sub project key")
	}
	w2 := httptest.NewRecorder()
	req2 := httptest.NewRequest("POST", "/session-lifecycle/operations", bytes.NewReader(body))
	req2.Header.Set("Content-Type", "application/json")
	router.ServeHTTP(w2, req2)
	if w2.Code != 202 {
		t.Fatalf("idempotent retry after catalog change status=%d body=%s", w2.Code, w2.Body)
	}
}

func TestNativeDerivedSessionsRetainParentAndProjectInSessionsAndOverview(t *testing.T) {
	a, router, _ := projectFacadeFixture(t)
	projDir := filepath.Join(t.TempDir(), "roami")
	if err := os.MkdirAll(projDir, 0755); err != nil {
		t.Fatal(err)
	}
	projKey, _ := a.Projects.Add(projDir, "Roami")
	if _, err := a.Meta.Exec(`INSERT INTO sessions(id,parent_id,created_by,home_dir,project_id,status,backend) VALUES
		('parent-native',NULL,'lifecycle',?,?,'live','native'),
		('child-native','parent-native','lifecycle',?,?,'live','native'),
		('orphan-native','gone-parent','lifecycle',?,?,'live','native')`,
		projDir, projKey, projDir, projKey, projDir, projKey); err != nil {
		t.Fatal(err)
	}
	bin := filepath.Join(t.TempDir(), "empty-cli")
	if err := os.WriteFile(bin, []byte("#!/bin/sh\nprintf '[]\\n'\n"), 0700); err != nil {
		t.Fatal(err)
	}
	a.CLI = apitest.Command{Bin: bin}
	a.WT = worktree.New(t.TempDir(), a.Meta)
	a.NativeBackend = apitest.SessionObserver{ListSessions: func(ctx context.Context) ([]sessionbackend.SessionSummary, error) {
		return []sessionbackend.SessionSummary{
			{ID: "parent-native", Label: "Parent", Dir: projDir, Backend: sessionbackend.BackendNative, Status: sessionbackend.StatusAlive},
			{ID: "child-native", Label: "Child", Dir: projDir, Backend: sessionbackend.BackendNative, Status: sessionbackend.StatusAlive},
			{ID: "orphan-native", Label: "Orphan", Dir: projDir, Backend: sessionbackend.BackendNative, Status: sessionbackend.StatusAlive},
		}, nil
	}}
	router.GET("/sessions", a.Sessions)
	router.GET("/sessions/overview", a.SessionsOverview)

	sw := httptest.NewRecorder()
	router.ServeHTTP(sw, httptest.NewRequest("GET", "/sessions", nil))
	if sw.Code != 200 {
		t.Fatalf("/sessions status=%d body=%s", sw.Code, sw.Body)
	}
	var sess []map[string]any
	if err := json.Unmarshal(sw.Body.Bytes(), &sess); err != nil {
		t.Fatal(err)
	}
	byName := map[string]map[string]any{}
	for _, s := range sess {
		byName[s["name"].(string)] = s
	}
	if got := byName["child-native"]["parent"]; got != "parent-native" {
		t.Fatalf("/sessions child-native parent = %v, want parent-native", got)
	}
	if got := byName["child-native"]["project_id"]; got != projKey {
		t.Fatalf("/sessions child-native project_id = %v, want %q", got, projKey)
	}
	if _, hasParent := byName["orphan-native"]["parent"]; hasParent {
		t.Fatalf("/sessions orphan-native should not expose missing parent: %+v", byName["orphan-native"])
	}

	ow := httptest.NewRecorder()
	router.ServeHTTP(ow, httptest.NewRequest("GET", "/sessions/overview", nil))
	if ow.Code != 200 {
		t.Fatalf("/sessions/overview status=%d body=%s", ow.Code, ow.Body)
	}
	var ov struct {
		Data struct {
			Items []observedSession `json:"items"`
		} `json:"data"`
	}
	if err := json.Unmarshal(ow.Body.Bytes(), &ov); err != nil {
		t.Fatal(err)
	}
	ovByName := map[string]observedSession{}
	for _, it := range ov.Data.Items {
		ovByName[it.Name] = it
	}
	if ovByName["child-native"].Parent != "parent-native" || ovByName["child-native"].ProjectKey != projKey {
		t.Fatalf("/sessions/overview child-native = %+v", ovByName["child-native"])
	}
}

func jsonString(s string) string {
	b, _ := json.Marshal(s)
	return string(b)
}
