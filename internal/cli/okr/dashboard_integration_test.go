package okrcli

import (
	"encoding/json"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/gin-gonic/gin"
	"github.com/ybz21/Roami/internal/api/projects"
	"github.com/ybz21/Roami/internal/okr"
	"github.com/ybz21/Roami/internal/project"
	"github.com/ybz21/Roami/internal/storage"
)

func openTestOKRStore(t *testing.T, projStore *project.Store) *okr.Store {
	t.Helper()
	root := t.TempDir()
	paths := storage.Paths{
		Home:     root,
		Data:     root,
		Database: filepath.Join(root, "database"),
		Backup:   filepath.Join(root, "backups"),
	}
	store, err := okr.Open(paths)
	if err != nil {
		t.Fatal(err)
	}
	store.SetProjects(func() map[string]string {
		result := map[string]string{}
		for id, entry := range projStore.Entries() {
			result[id] = entry.Dir
		}
		return result
	})
	return store
}

func liveOKRTestServer(t *testing.T) (*httptest.Server, *project.Store, string, string) {
	t.Helper()
	gin.SetMode(gin.TestMode)
	dataDir := t.TempDir()
	projectDir := t.TempDir()
	projStore := project.NewStore(dataDir, nil)
	projectID, ok := projStore.Add(projectDir, "Demo OKR Project")
	if !ok {
		t.Fatal("failed to register test project")
	}
	okrStore := openTestOKRStore(t, projStore)
	// Seed initial confirmed OKR workspace.
	if _, err := okrStore.Save(projectID, okr.Config{
		Objective: "Grow community adoption",
		StartDate: "2026-11-01",
		EndDate:   "2026-12-31",
		Metrics:   []okr.Metric{{ID: "users", Name: "Active Users", Unit: "users", Source: "manual"}},
		KeyResults: []okr.KeyResult{{
			ID: "kr1", Title: "Reach 100 active users", Horizon: "short",
			MetricID: "users", Target: 100, Mode: "atLeast", DueDate: "2026-12-31",
		}},
	}); err != nil {
		t.Fatal(err)
	}

	h := &projects.OKRHandler{Projects: projStore, ProjectOKR: okrStore}
	router := gin.New()
	g := router.Group("/api")
	g.GET("/projects/:key/okr", h.ProjectOKRGet)
	g.PUT("/projects/:key/okr", h.ProjectOKRSave)
	g.POST("/projects/:key/okr/sync", h.ProjectOKRSync)
	g.GET("/projects/:key/okr/dashboard", h.ProjectOKRDashboard)
	g.GET("/projects/:key/okr/dashboard/spec", h.ProjectOKRDashboardSpec)
	g.POST("/projects/:key/okr/dashboard/widgets", h.ProjectOKRDashboardWidgetUpsert)
	g.PUT("/projects/:key/okr/dashboard/widgets/:widgetID", h.ProjectOKRDashboardWidgetUpsert)
	g.DELETE("/projects/:key/okr/dashboard/widgets/:widgetID", h.ProjectOKRDashboardWidgetDelete)
	g.PATCH("/projects/:key/okr/dashboard/html/metrics", h.ProjectOKRDashboardHTMLMetrics)
	g.POST("/projects/:key/okr/metrics", h.ProjectOKRMetricUpsert)
	g.PUT("/projects/:key/okr/metrics/:metricID", h.ProjectOKRMetricUpsert)
	g.DELETE("/projects/:key/okr/metrics/:metricID", h.ProjectOKRMetricDelete)
	g.POST("/projects/:key/okr/metrics/record", h.ProjectOKRMetricRecord)
	g.POST("/projects/:key/okr/metrics/batch", h.ProjectOKRMetricRecordBatch)
	g.GET("/projects/:key/okr/validate", h.ProjectOKRValidate)

	srv := httptest.NewServer(router)
	t.Cleanup(srv.Close)
	return srv, projStore, projectID, projectDir
}

func TestEndToEndCLIDashboardMetricCRUDAndBatchRecord(t *testing.T) {
	srv, projStore, projectID, projectDir := liveOKRTestServer(t)

	// 1. Add a new metric via CLI with target, direction, description, and bar widget.
	code, stdout, stderr := runTestCLI(t, []string{
		"metric", "add",
		"--project", projectID,
		"--server", srv.URL,
		"--id", "daily-views",
		"--name", "Daily Views",
		"--unit", "views",
		"--target", "500",
		"--direction", "up",
		"--description", "Confirmed daily views",
		"--widget", "views-bar",
		"--chart", "bar",
		"--group", "engagement",
		"--json",
	}, "")
	if code != 0 || stderr != "" {
		t.Fatalf("metric add failed: code=%d stderr=%q stdout=%q", code, stderr, stdout)
	}
	var addRes okr.MetricMutationResult
	if err := json.Unmarshal([]byte(stdout), &addRes); err != nil || !addRes.Created || addRes.Metric.ID != "daily-views" {
		t.Fatalf("unexpected metric add output: %q err=%v", stdout, err)
	}

	// 2. Update widget via `roami okr dashboard update`.
	code, stdout, stderr = runTestCLI(t, []string{
		"dashboard", "update",
		"--project", projectID,
		"--server", srv.URL,
		"--id", "views-bar",
		"--type", "metricTrend",
		"--title", "Daily Engagement",
		"--metrics", "daily-views",
		"--chart", "bar",
		"--group", "engagement",
		"--order", "-1",
		"--description", "Bar chart for engagement",
		"--json",
	}, "")
	if code != 0 || stderr != "" {
		t.Fatalf("dashboard update failed: code=%d stderr=%q stdout=%q", code, stderr, stdout)
	}

	// 3. Batch record time-series observations via stdin (`--batch -`) with real evidence file.
	evRel := "materials/2026-12-17/stats.json"
	evAbs := filepath.Join(projectDir, evRel)
	if err := os.MkdirAll(filepath.Dir(evAbs), 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(evAbs, []byte(`{"views":[320,480]}`), 0600); err != nil {
		t.Fatal(err)
	}
	batchJSON := `[
		{"metricId":"daily-views","date":"2026-12-16","value":320,"evidence":"` + evRel + `","note":"day 1"},
		{"metricId":"daily-views","date":"2026-12-17","value":480,"evidence":"` + evRel + `","note":"day 2"}
	]`
	code, stdout, stderr = runTestCLI(t, []string{
		"metric", "record",
		"--project", projectID,
		"--server", srv.URL,
		"--batch", "-",
		"--json",
	}, batchJSON)
	if code != 0 || stderr != "" {
		t.Fatalf("metric record --batch failed: code=%d stderr=%q stdout=%q", code, stderr, stdout)
	}
	var batchRes okr.RecordMetricsBatchResult
	if err := json.Unmarshal([]byte(stdout), &batchRes); err != nil || batchRes.RecordedCount != 2 {
		t.Fatalf("unexpected batch output: %q err=%v", stdout, err)
	}

	// 4. Inspect via `roami okr dashboard show --json` and `roami okr metric list`.
	code, stdout, stderr = runTestCLI(t, []string{"dashboard", "show", "--project", projectID, "--server", srv.URL, "--json"}, "")
	if code != 0 || stderr != "" {
		t.Fatalf("dashboard show failed: code=%d stderr=%q", code, stderr)
	}
	var dashView okr.DashboardView
	if err := json.Unmarshal([]byte(stdout), &dashView); err != nil {
		t.Fatal(err)
	}
	if len(dashView.Dashboard.Widgets) == 0 || dashView.Dashboard.Widgets[0].ID != "views-bar" {
		t.Fatalf("expected views-bar first in dashboard, got %+v", dashView.Dashboard.Widgets)
	}
	var dv *okr.MetricSeries
	for i := range dashView.Metrics {
		if dashView.Metrics[i].Metric.ID == "daily-views" {
			dv = &dashView.Metrics[i]
		}
	}
	if dv == nil || len(dv.Points) != 2 || dv.Latest == nil || dv.Latest.Value != 480 {
		t.Fatalf("expected 2 points with latest 480, got %+v", dv)
	}

	// Verify human-readable `metric list` and `dashboard show` render cleanly.
	code, stdout, stderr = runTestCLI(t, []string{"metric", "list", "--project", projectID, "--server", srv.URL}, "")
	if code != 0 || stderr != "" || !strings.Contains(stdout, "daily-views") || !strings.Contains(stdout, "480 views") {
		t.Fatalf("metric list text failed: code=%d stderr=%q stdout=%q", code, stderr, stdout)
	}
	code, stdout, stderr = runTestCLI(t, []string{"dashboard", "show", "--project", projectID, "--server", srv.URL}, "")
	if code != 0 || stderr != "" || !strings.Contains(stdout, "views-bar") || !strings.Contains(stdout, "Daily Engagement") {
		t.Fatalf("dashboard show text failed: code=%d stderr=%q stdout=%q", code, stderr, stdout)
	}

	// 5. Validate returns exit 0 and Valid=true.
	code, stdout, stderr = runTestCLI(t, []string{"validate", "--project", projectID, "--server", srv.URL, "--strict", "--json"}, "")
	if code != 0 || stderr != "" {
		t.Fatalf("validate failed: code=%d stderr=%q stdout=%q", code, stderr, stdout)
	}
	var report okr.ValidationReport
	if err := json.Unmarshal([]byte(stdout), &report); err != nil || !report.Valid || report.PendingChanges {
		t.Fatalf("unexpected validation report: %q err=%v", stdout, err)
	}

	// 6. Reopen a brand-new Store from disk and confirm data & widget survived DB reload.
	reopened := openTestOKRStore(t, projStore)
	reloadedView, err := reopened.DashboardView(projectID)
	if err != nil {
		t.Fatalf("reloaded DashboardView failed: %v", err)
	}
	if reloadedView.Revision != dashView.Revision || reloadedView.Dashboard.Widgets[0].ID != "views-bar" {
		t.Fatalf("reloaded state mismatch: %+v", reloadedView)
	}

	// 7. Remove widget and metric cleanly via CLI.
	code, stdout, stderr = runTestCLI(t, []string{"dashboard", "remove", "--project", projectID, "--server", srv.URL, "--id", "views-bar"}, "")
	if code != 0 || stderr != "" || !strings.Contains(stdout, "views-bar") {
		t.Fatalf("dashboard remove failed: code=%d stderr=%q stdout=%q", code, stderr, stdout)
	}
	code, stdout, stderr = runTestCLI(t, []string{"metric", "remove", "--project", projectID, "--server", srv.URL, "--id", "daily-views"}, "")
	if code != 0 || stderr != "" || !strings.Contains(stdout, "daily-views") {
		t.Fatalf("metric remove failed: code=%d stderr=%q stdout=%q", code, stderr, stdout)
	}

	// 8. Sync command succeeds cleanly.
	code, stdout, stderr = runTestCLI(t, []string{"sync", "--project", projectID, "--server", srv.URL}, "")
	if code != 0 || stderr != "" || !strings.Contains(stdout, "已同步 OKR") {
		t.Fatalf("sync failed: code=%d stderr=%q stdout=%q", code, stderr, stdout)
	}
}

func TestAllNewCLISubcommandHelpTopics(t *testing.T) {
	topics := [][]string{
		{"--help"},
		{"dashboard", "--help"},
		{"dashboard", "show", "--help"},
		{"dashboard", "add", "--help"},
		{"dashboard", "update", "--help"},
		{"dashboard", "remove", "--help"},
		{"dashboard", "help"},
		{"metric", "list", "--help"},
		{"metric", "add", "--help"},
		{"metric", "update", "--help"},
		{"metric", "remove", "--help"},
		{"sync", "--help"},
		{"validate", "--help"},
		{"help", "dashboard", "add"},
		{"help", "metric", "add"},
		{"help", "validate"},
		{"validate", "help"},
	}
	for _, args := range topics {
		code, stdout, stderr := runTestCLI(t, args, "")
		if code != 0 || stderr != "" || !strings.Contains(stdout, "roami okr") {
			t.Errorf("help args %v: code=%d stderr=%q stdout=%q", args, code, stderr, stdout)
		}
	}
}
