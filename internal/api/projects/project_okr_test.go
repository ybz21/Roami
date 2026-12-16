package projects

import (
	"context"
	"database/sql"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/gin-gonic/gin"
	"github.com/ybz21/Roami/internal/api/internal/apitest"
	"github.com/ybz21/Roami/internal/metadb"
	"github.com/ybz21/Roami/internal/okr"
	"github.com/ybz21/Roami/internal/project"

	"github.com/ybz21/Roami/internal/storage"
)

type testLegacyMetaReader struct {
	meta *metadb.DB
}

func (r testLegacyMetaReader) OK() bool { return r.meta.OK() }

func (r testLegacyMetaReader) QueryContext(ctx context.Context, query string, args ...any) (*sql.Rows, error) {
	return r.meta.SQL().QueryContext(ctx, query, args...)
}

func (r testLegacyMetaReader) QueryRowContext(ctx context.Context, query string, args ...any) *sql.Row {
	return r.meta.SQL().QueryRowContext(ctx, query, args...)
}

func (r testLegacyMetaReader) DBPath() string { return r.meta.Info().Path }

func init() {
	gin.SetMode(gin.TestMode)
}

func fastTempDir(t *testing.T) string {
	t.Helper()
	if dir, err := os.MkdirTemp("/dev/shm", "roami-projects-test-*"); err == nil {
		t.Cleanup(func() { _ = os.RemoveAll(dir) })
		return dir
	}
	return t.TempDir()
}

func projectOKRFixture(t *testing.T) (*OKRHandler, *gin.Engine, string) {
	t.Helper()
	a, r, projectID, _ := projectOKRFixtureWithMeta(t)
	return a, r, projectID
}

func projectOKRFixtureWithMeta(t *testing.T) (*OKRHandler, *gin.Engine, string, *metadb.DB) {
	t.Helper()
	root := fastTempDir(t)
	paths := storage.Paths{Home: root, Data: root, Database: filepath.Join(root, "database"), Backup: filepath.Join(root, "backups")}
	store, err := okr.Open(paths)
	if err != nil {
		t.Fatal(err)
	}
	meta := apitest.OpenDB(t, root)
	projects := project.NewStore(root, meta)
	if err := os.Mkdir(filepath.Join(root, "repo"), 0700); err != nil {
		t.Fatal(err)
	}
	projectID, _ := projects.Add(filepath.Join(root, "repo"), "Test")
	store.SetProjects(func() map[string]string {
		result := map[string]string{}
		for id, entry := range projects.Entries() {
			result[id] = entry.Dir
		}
		return result
	})
	a := &OKRHandler{Projects: projects, ProjectOKR: store, Meta: testLegacyMetaReader{meta: meta}}
	r := gin.New()
	r.GET("/okr", a.ProjectOKROverview)
	r.GET("/projects/:key/okr", a.ProjectOKRGet)
	r.GET("/projects/:key/okr/roster", a.ProjectOKRSwarmRoster)
	r.PUT("/projects/:key/okr", a.ProjectOKRSave)
	r.POST("/projects/:key/okr/sync", a.ProjectOKRSync)
	r.PUT("/projects/:key/okr/memory", a.ProjectOKRMemory)
	r.POST("/projects/:key/okr/observations", a.ProjectOKRObserve)
	r.POST("/projects/:key/okr/collect", a.ProjectOKRCollect)
	r.POST("/projects/:key/okr/reviews", a.ProjectOKRReview)
	r.GET("/projects/:key/okr/reviews/:reviewID/evidence", a.ProjectOKREvidence)
	return a, r, projectID, meta
}

func TestProjectOKROverviewOnlyListsSavedObjectives(t *testing.T) {
	t.Parallel()
	a, router, id := projectOKRFixture(t)
	other, _ := a.Projects.Add(t.TempDir(), "No objective")
	response := projectOKRRequest(t, router, "GET", "/okr", "", 200)
	if response.Body.String() != `{"data":[]}` {
		t.Fatal(response.Body.String())
	}
	projectOKRRequest(t, router, "PUT", "/projects/"+id+"/okr", projectOKRConfigJSON(), 200)
	response = projectOKRRequest(t, router, "GET", "/okr", "", 200)
	var body struct {
		Data []okr.Overview `json:"data"`
	}
	if err := json.Unmarshal(response.Body.Bytes(), &body); err != nil || len(body.Data) != 1 || body.Data[0].ProjectID != id {
		t.Fatal(response.Body.String(), err)
	}
	if w, err := a.ProjectOKR.Get(other); err != nil || w != nil {
		t.Fatal("overview created a workspace", w, err)
	}
	a.Projects.Remove(id)
	response = projectOKRRequest(t, router, "GET", "/okr", "", 200)
	if response.Body.String() != `{"data":[]}` {
		t.Fatal(response.Body.String())
	}
}

func projectOKRRequest(t *testing.T, router *gin.Engine, method, path, body string, status int) *httptest.ResponseRecorder {
	t.Helper()
	w := httptest.NewRecorder()
	r := httptest.NewRequest(method, path, strings.NewReader(body))
	r.Header.Set("Content-Type", "application/json")
	router.ServeHTTP(w, r)
	if w.Code != status {
		t.Fatalf("%s %s: status=%d want=%d body=%s", method, path, w.Code, status, w.Body.String())
	}
	return w
}

func projectOKRConfigJSON() string {
	return `{"revision":0,"objective":"Grow adoption","startDate":"2000-01-01","endDate":"2999-12-31","keyResults":[{"id":"reach","title":"Reach users","horizon":"long","metricId":"users","target":100,"mode":"atLeast","dueDate":"2999-12-31"}],"metrics":[{"id":"users","name":"Users","unit":"people","source":"manual"}],"swarm":"","autoCollect":false}`
}

func decodeProjectOKR(t *testing.T, response *httptest.ResponseRecorder) *okr.Workspace {
	t.Helper()
	var body struct {
		Data *okr.Workspace `json:"data"`
	}
	if err := json.Unmarshal(response.Body.Bytes(), &body); err != nil {
		t.Fatal(err)
	}
	return body.Data
}

func TestProjectOKRAPISavesDesiredTeamWithoutLaunchingSwarm(t *testing.T) {
	t.Parallel()
	a, router, projectID := projectOKRFixture(t)
	var config okr.Config
	if err := json.Unmarshal([]byte(projectOKRConfigJSON()), &config); err != nil {
		t.Fatal(err)
	}
	config.Team = &okr.TeamDefinition{SchemaVersion: 1, Roles: []okr.TeamRole{{ID: "editor", Name: "Editor", Executor: "codex", Duty: "Prepare verified drafts"}}}
	body, err := json.Marshal(config)
	if err != nil {
		t.Fatal(err)
	}
	path := "/projects/" + projectID + "/okr"
	w := decodeProjectOKR(t, projectOKRRequest(t, router, "PUT", path, string(body), 200))
	if w.Team == nil || len(w.Team.Roles) != 1 || w.Team.Roles[0].ID != "editor" || w.Swarm != "" || w.ProjectFiles == nil || !w.ProjectFiles.TeamRoleBindings {
		t.Fatal("desired team was not preserved independently of a live Swarm", w)
	}
	entry, _ := a.Projects.Entry(projectID)
	file, err := os.ReadFile(filepath.Join(entry.Dir, ".roami/okr/agents/team.json"))
	var team okr.TeamDefinition
	if err != nil || json.Unmarshal(file, &team) != nil || len(team.Roles) != 1 || team.Roles[0].Duty != config.Team.Roles[0].Duty {
		t.Fatal("team definition was not published in the project directory", string(file), err)
	}
	w = decodeProjectOKR(t, projectOKRRequest(t, router, "GET", path, "", 200))
	if w.Team == nil || w.Team.Roles[0].Executor != "codex" {
		t.Fatal("project API did not load the confirmed file definition", w)
	}
}

func TestProjectOKRAPIHistoryRevisionsAndProjectAliases(t *testing.T) {
	t.Parallel()
	a, router, projectID := projectOKRFixture(t)
	path := "/projects/" + projectID + "/okr"
	if w := decodeProjectOKR(t, projectOKRRequest(t, router, "GET", path, "", 200)); w != nil {
		t.Fatal(w)
	}
	w := decodeProjectOKR(t, projectOKRRequest(t, router, "PUT", path, projectOKRConfigJSON(), 200))
	if w.Revision != 1 || w.ProjectID != projectID || w.Metrics[0].SourceKey != "manual:users" {
		t.Fatal(w)
	}
	projectOKRRequest(t, router, "PUT", path, projectOKRConfigJSON(), 409)
	projectOKRRequest(t, router, "POST", path+"/observations", `{"revision":1,"metricId":"users","date":"2001-01-01","value":0,"note":"first"}`, 200)
	w = decodeProjectOKR(t, projectOKRRequest(t, router, "POST", path+"/observations", `{"revision":2,"metricId":"users","date":"2001-01-01","value":-2,"note":"corrected"}`, 200))
	if len(w.Observations) != 2 || w.Observations[0].Value != 0 || w.Observations[1].Value != -2 {
		t.Fatal(w)
	}
	w = decodeProjectOKR(t, projectOKRRequest(t, router, "POST", path+"/reviews", `{"revision":3,"summary":"Reviewed evidence","actions":"Follow up"}`, 200))
	if w.Revision != 4 || len(w.Reviews) != 1 || w.Reviews[0].EvidenceRevision != 3 {
		t.Fatal(w)
	}
	snapshot := decodeProjectOKR(t, projectOKRRequest(t, router, "GET", path+"/reviews/"+w.Reviews[0].ID+"/evidence", "", 200))
	if snapshot.Revision != 3 || len(snapshot.Observations) != 2 || len(snapshot.Reviews) != 0 {
		t.Fatal(snapshot)
	}
	otherID, _ := a.Projects.Add(t.TempDir(), "Other")
	projectOKRRequest(t, router, "GET", "/projects/"+otherID+"/okr/reviews/"+w.Reviews[0].ID+"/evidence", "", 404)
	projectOKRRequest(t, router, "POST", path+"/collect", `{"revision":3}`, 409)
	projectOKRRequest(t, router, "POST", path+"/collect", `{"revision":4}`, 400)
	// Merge an older project identity into this entry, then open its old URL.
	alias, _ := a.Projects.Add(t.TempDir(), "Old")
	dir, _ := a.Projects.Dir(projectID)
	if got := a.Projects.SetDir(alias, dir); got != projectID {
		t.Fatal(got)
	}
	w = decodeProjectOKR(t, projectOKRRequest(t, router, "GET", "/projects/"+alias+"/okr", "", 200))
	if w.ProjectID != projectID || w.Revision != 4 {
		t.Fatal(w)
	}
	projectOKRRequest(t, router, "GET", "/projects/missing/okr", "", 404)
}

func TestProjectOKRAPIRejectsHistoryNullValuesAndMalformedInput(t *testing.T) {
	t.Parallel()
	_, router, projectID := projectOKRFixture(t)
	path := "/projects/" + projectID + "/okr"
	for _, body := range []string{
		strings.Replace(projectOKRConfigJSON(), `"revision":0,`, "", 1),
		strings.Replace(projectOKRConfigJSON(), `"revision":0`, `"revision":null`, 1),
		strings.Replace(projectOKRConfigJSON(), `"target":100,`, "", 1),
		strings.Replace(projectOKRConfigJSON(), `"target":100`, `"target":null`, 1),
		strings.Replace(projectOKRConfigJSON(), `"target":100`, `"target":1e309`, 1),
		strings.Replace(projectOKRConfigJSON(), `"autoCollect":false`, `"autoCollect":false,"observations":[]`, 1),
		projectOKRConfigJSON() + `{}`,
	} {
		projectOKRRequest(t, router, "PUT", path, body, 400)
	}
	if w := decodeProjectOKR(t, projectOKRRequest(t, router, "GET", path, "", 200)); w != nil {
		t.Fatal("invalid requests created workspace")
	}
	projectOKRRequest(t, router, "PUT", path, projectOKRConfigJSON(), 200)
	for _, body := range []string{
		`{"revision":1,"metricId":"users","date":"2001-01-01"}`,
		`{"revision":1,"metricId":"users","date":"2001-01-01","value":null}`,
		`{"revision":1,"metricId":"users","date":"2001-02-30","value":0}`,
		`{"revision":1,"metricId":"missing","date":"2001-01-01","value":0}`,
		`{"revision":1,"metricId":"users","date":"2001-01-01","value":"0"}`,
	} {
		projectOKRRequest(t, router, "POST", path+"/observations", body, 400)
	}
	projectOKRRequest(t, router, "POST", path+"/reviews", `{"revision":1,"summary":" "}`, 400)
	w := decodeProjectOKR(t, projectOKRRequest(t, router, "GET", path, "", 200))
	if w.Revision != 1 || len(w.Observations) != 0 || len(w.Reviews) != 0 {
		t.Fatal(w)
	}
}

func TestProjectOKRAPIBindsManagedSwarmByStableID(t *testing.T) {
	t.Parallel()
	const id = "sw-0123456789abcdef0123456789abcdef"
	const other = "sw-1123456789abcdef0123456789abcdef"
	for _, tc := range []struct {
		name, key, directory string
		status               int
	}{
		{"id", id, `{"data":[{"id":"` + id + `","name":"existing-group","target":OWN}]}`, 200},
		{"unique name within project", "existing-group", `{"data":[{"id":"` + id + `","name":"existing-group","target":OWN},{"id":"` + other + `","name":"existing-group","target":FOREIGN}]}`, 200},
		{"duplicate name within project", "existing-group", `{"data":[{"id":"` + id + `","name":"existing-group","target":OWN},{"id":"` + other + `","name":"existing-group","target":OWN}]}`, 400},
		{"exact id wins over name", id, `{"data":[{"id":"` + other + `","name":"` + id + `","target":OWN},{"id":"` + id + `","target":OWN}]}`, 200},
		{"foreign id", id, `{"data":[{"id":"` + id + `","name":"existing-group","target":FOREIGN}]}`, 400},
		{"foreign id cannot resolve as a name", id, `{"data":[{"id":"` + other + `","name":"` + id + `","target":OWN},{"id":"` + id + `","target":FOREIGN}]}`, 400},
		{"standalone", id, `{"data":[{"id":"` + id + `","target":{"kind":"new_session","directory":"/project"}}]}`, 400},
		{"archived", id, `{"data":[{"id":"` + id + `","name":"existing-group","archived":true,"target":OWN}]}`, 400},
		{"legacy only", "legacy-group", `{"data":[]}`, 400},
	} {
		t.Run(tc.name, func(t *testing.T) {
			a, router, projectID, meta := projectOKRFixtureWithMeta(t)
			if _, err := meta.Exec(`INSERT INTO swarms(id,name,goal,status,created,dir,supervisor) VALUES('legacy','legacy-group','test','running','','','')`); err != nil {
				t.Fatal(err)
			}
			directory := strings.NewReplacer("OWN", `{"kind":"project","projectId":"`+projectID+`"}`,
				"FOREIGN", `{"kind":"project","projectId":"other-project"}`).Replace(tc.directory)
			var listing struct{ Data []json.RawMessage }
			if err := json.Unmarshal([]byte(directory), &listing); err != nil {
				t.Fatal(err)
			}
			a.CLI = okrCommand(func(_ context.Context, args ...string) (string, error) {
				if slices.Equal(args, []string{"swarm", "ls", "--json"}) && tc.key != id {
					return directory, nil
				}
				if !slices.Equal(args, []string{"swarm", "status", id, "--json"}) {
					t.Fatalf("unexpected team query: %v", args)
				}
				for _, entry := range listing.Data {
					var identity struct{ ID string }
					if err := json.Unmarshal(entry, &identity); err != nil {
						t.Fatal(err)
					}
					if identity.ID == id {
						return `{"data":` + string(entry) + `}`, nil
					}
				}
				return `{"data":null}`, nil
			})
			body := strings.Replace(projectOKRConfigJSON(), `"swarm":""`, `"swarm":"`+tc.key+`"`, 1)
			response := projectOKRRequest(t, router, "PUT", "/projects/"+projectID+"/okr", body, tc.status)
			if tc.status == 200 && decodeProjectOKR(t, response).Swarm != id {
				t.Fatal(response.Body.String())
			}
			if tc.status != 200 && decodeProjectOKR(t, projectOKRRequest(t, router, "GET", "/projects/"+projectID+"/okr", "", 200)) != nil {
				t.Fatal("rejected swarm changed the confirmed OKR")
			}
		})
	}
}

func TestProjectOKRSwarmSyncChecksScopeWithoutBoundMembers(t *testing.T) {
	t.Parallel()
	_, router, id, config, snapshot, file := roleBindingFixture(t)
	config.Team = nil
	endpoint := "/projects/" + id + "/okr"
	writeBindingSnapshot(t, file, snapshot)
	projectOKRRequest(t, router, "PUT", endpoint, bindingConfigBody(t, config), 200)
	snapshot["target"] = map[string]any{"kind": "project", "projectId": "other-project"}
	writeBindingSnapshot(t, file, snapshot)
	projectOKRRequest(t, router, "POST", endpoint+"/sync", `{"revision":1}`, 400)
	current := decodeProjectOKR(t, projectOKRRequest(t, router, "GET", endpoint, "", 200))
	if current.Revision != 1 || current.Swarm != bindingSwarm {
		t.Fatal(current)
	}
}

func TestProjectOKRCollectorAllowsMissingProjects(t *testing.T) {
	t.Parallel()
	a, _, _ := projectOKRFixture(t)
	a.Projects = nil
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	cancel()
	a.ProjectOKRCollector(ctx)
	if OpenProjectOKR(t.TempDir(), nil) != nil {
		t.Fatal("opened an OKR store without a project registry")
	}
}

func TestProjectOKRMemoryChecksRevisionAndUnicode(t *testing.T) {
	t.Parallel()
	_, router, id := projectOKRFixture(t)
	endpoint := "/projects/" + id + "/okr"
	w := decodeProjectOKR(t, projectOKRRequest(t, router, "PUT", endpoint, projectOKRConfigJSON(), 200))
	sha := w.ProjectFiles.TeamMemorySha256
	body := func(extra string) string {
		return `{"expectedSha256":"` + sha + `",` + extra + `}`
	}
	for _, entry := range []string{
		`"revision":0,"content":"Replaced"`,
		`"revision":0,"mode":"append","content":"Appended"`,
		`"revision":0,"mode":"append","operationKey":"once","content":"Appended"`,
		`"revision":0,"mode":"edit","operationKey":"edit","edits":[{"oldText":"old","newText":"new"}]`,
	} {
		projectOKRRequest(t, router, "PUT", endpoint+"/memory", body(entry), 409)
	}
	for _, entry := range []string{
		`"revision":-1,"content":"Text"`,
		`"revision":1,"content":"\ud800"`,
		`"revision":1,"mode":"append","operationKey":"once","content":"\udc00"`,
		`"revision":1,"mode":"edit","operationKey":"edit","edits":[{"oldText":"\ud800","newText":"new"}]`,
		`"revision":1,"content":"` + string([]byte{0xff}) + `"`,
	} {
		projectOKRRequest(t, router, "PUT", endpoint+"/memory", body(entry), 400)
	}
	appendBody := body(`"revision":1,"mode":"append","operationKey":"once","content":"\ud83d\ude00"`)
	w = decodeProjectOKR(t, projectOKRRequest(t, router, "PUT", endpoint+"/memory", appendBody, 200))
	if w.ProjectFiles.TeamMemory != "\U0001f600" || w.ProjectFiles.OperationReceipt == nil {
		t.Fatal(w.ProjectFiles)
	}
	config := w.Config
	config.Objective = "Updated objective"
	projectOKRRequest(t, router, "PUT", endpoint, bindingConfigBody(t, config), 200)
	replay := decodeProjectOKR(t, projectOKRRequest(t, router, "PUT", endpoint+"/memory", appendBody, 200))
	if replay.ProjectFiles.TeamMemory != w.ProjectFiles.TeamMemory || *replay.ProjectFiles.OperationReceipt != *w.ProjectFiles.OperationReceipt {
		t.Fatal(replay.ProjectFiles)
	}
}

type okrAPITransport func(*http.Request) (*http.Response, error)

func (f okrAPITransport) RoundTrip(r *http.Request) (*http.Response, error) { return f(r) }

func TestProjectOKRAPICollectionFailurePreservesLastKnownValue(t *testing.T) {
	t.Parallel()
	a, router, projectID := projectOKRFixture(t)
	path := "/projects/" + projectID + "/okr"
	config := strings.Replace(projectOKRConfigJSON(), `"source":"manual"`, `"source":"github","repo":"owner/repo","field":"stars"`, 1)
	projectOKRRequest(t, router, "PUT", path, config, 200)
	status, value := 200, `{"id":42,"full_name":"owner/repo","private":false,"stargazers_count":7,"forks_count":1}`
	a.GitHub.Client = &http.Client{Transport: okrAPITransport(func(r *http.Request) (*http.Response, error) {
		if r.URL.String() != "https://api.github.com/repos/owner/repo" {
			t.Fatal(r.URL)
		}
		return &http.Response{StatusCode: status, Body: io.NopCloser(strings.NewReader(value)), Header: http.Header{}}, nil
	})}
	w := decodeProjectOKR(t, projectOKRRequest(t, router, "POST", path+"/collect", `{"revision":1}`, 200))
	if w.Revision != 2 || len(w.Observations) != 1 || w.Observations[0].Value != 7 || w.Metrics[0].SourceKey != "github:42:stars" {
		t.Fatal(w)
	}
	status = 403
	failure := projectOKRRequest(t, router, "POST", path+"/collect", `{"revision":2}`, 502)
	if !strings.Contains(failure.Body.String(), `"error":"OKR_SOURCE_FAILED"`) {
		t.Fatal(failure.Body.String())
	}
	w = decodeProjectOKR(t, projectOKRRequest(t, router, "GET", path, "", 200))
	if w.Revision != 2 || len(w.Observations) != 1 || w.Observations[0].Value != 7 {
		t.Fatal("collection failure lost evidence")
	}
	projectOKRRequest(t, router, "POST", path+"/observations", `{"revision":2,"metricId":"users","date":"2001-01-01","value":123}`, 400)
}

func TestProjectOKRSyncAndSharedMemory(t *testing.T) {
	t.Parallel()
	a, router, id := projectOKRFixture(t)
	endpoint := "/projects/" + id + "/okr"
	w := decodeProjectOKR(t, projectOKRRequest(t, router, "PUT", endpoint, projectOKRConfigJSON(), 200))
	if w.ProjectFiles == nil {
		t.Fatal("project file metadata absent")
	}
	payload, _ := json.Marshal(map[string]string{"content": "Team context", "expectedSha256": w.ProjectFiles.TeamMemorySha256})
	w = decodeProjectOKR(t, projectOKRRequest(t, router, "PUT", endpoint+"/memory", string(payload), 200))
	if w.ProjectFiles.TeamMemory != "Team context" || w.Revision != 1 {
		t.Fatal(w)
	}
	projectOKRRequest(t, router, "PUT", endpoint+"/memory", string(payload), 409)
	projectOKRRequest(t, router, "PUT", endpoint+"/memory", `{"content":"missing hash"}`, 400)
	dir, _ := a.Projects.Dir(id)
	file := filepath.Join(dir, ".roami", "okr", "okr.json")
	b, err := os.ReadFile(file)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(file, []byte(strings.Replace(string(b), "Grow adoption", "Edited locally", 1)), 0600); err != nil {
		t.Fatal(err)
	}
	pending := decodeProjectOKR(t, projectOKRRequest(t, router, "GET", endpoint, "", 200))
	if !pending.ProjectFiles.PendingChanges || pending.Objective != "Grow adoption" {
		t.Fatal(pending)
	}
	pendingSave := strings.Replace(projectOKRConfigJSON(), `"revision":0`, `"revision":1`, 1)
	response := projectOKRRequest(t, router, "PUT", endpoint, pendingSave, 409)
	if !strings.Contains(response.Body.String(), "OKR_FILES_PENDING") {
		t.Fatal(response.Body.String())
	}

	w = decodeProjectOKR(t, projectOKRRequest(t, router, "POST", endpoint+"/sync", `{"revision":1}`, 200))
	if w.Objective != "Edited locally" || w.Revision != 2 || w.ProjectFiles.PendingChanges {
		t.Fatal(w)
	}
	projectOKRRequest(t, router, "POST", endpoint+"/sync", `{"revision":1}`, 409)
}

func TestProjectOKRMemoryAppendPreservesPriorAndRejectsUnknownMode(t *testing.T) {
	t.Parallel()
	_, router, id := projectOKRFixture(t)
	endpoint := "/projects/" + id + "/okr"
	w := decodeProjectOKR(t, projectOKRRequest(t, router, "PUT", endpoint, projectOKRConfigJSON(), 200))
	memory := func(mode, content, hash string, status int) *httptest.ResponseRecorder {
		payload, _ := json.Marshal(map[string]string{"mode": mode, "content": content, "expectedSha256": hash})
		return projectOKRRequest(t, router, "PUT", endpoint+"/memory", string(payload), status)
	}
	w = decodeProjectOKR(t, memory("append", "Existing receipt", w.ProjectFiles.TeamMemorySha256, 200))
	previous := w.ProjectFiles.TeamMemorySha256
	w = decodeProjectOKR(t, memory("append", "New dated fact", previous, 200))
	if w.ProjectFiles.TeamMemory != "Existing receipt\n\nNew dated fact" {
		t.Fatal(w.ProjectFiles.TeamMemory)
	}
	memory("append", "Stale", previous, 409)
	memory("probe", "Wrong", w.ProjectFiles.TeamMemorySha256, 400)
	current := decodeProjectOKR(t, projectOKRRequest(t, router, "GET", endpoint, "", 200))
	if current.ProjectFiles.TeamMemory != w.ProjectFiles.TeamMemory {
		t.Fatal("failed write changed memory")
	}
}
