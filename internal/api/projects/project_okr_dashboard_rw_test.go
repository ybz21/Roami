package projects

import (
	"encoding/json"
	"net/http"
	"os"
	"path/filepath"
	"testing"

	"github.com/ybz21/Roami/internal/okr"
)

func TestProjectOKRDashboardRWEndpointsEndToEnd(t *testing.T) {
	t.Parallel()
	a, router, id := projectOKRFixture(t)
	router.GET("/projects/:key/okr/dashboard", a.ProjectOKRDashboard)
	router.GET("/projects/:key/okr/dashboard/spec", a.ProjectOKRDashboardSpec)
	router.POST("/projects/:key/okr/dashboard/widgets", a.ProjectOKRDashboardWidgetUpsert)
	router.PUT("/projects/:key/okr/dashboard/widgets/:widgetID", a.ProjectOKRDashboardWidgetUpsert)
	router.DELETE("/projects/:key/okr/dashboard/widgets/:widgetID", a.ProjectOKRDashboardWidgetDelete)
	router.PATCH("/projects/:key/okr/dashboard/html/metrics", a.ProjectOKRDashboardHTMLMetrics)
	router.POST("/projects/:key/okr/metrics", a.ProjectOKRMetricUpsert)
	router.PUT("/projects/:key/okr/metrics/:metricID", a.ProjectOKRMetricUpsert)
	router.DELETE("/projects/:key/okr/metrics/:metricID", a.ProjectOKRMetricDelete)
	router.POST("/projects/:key/okr/metrics/batch", a.ProjectOKRMetricRecordBatch)
	router.GET("/projects/:key/okr/validate", a.ProjectOKRValidate)

	base := "/projects/" + id + "/okr"
	projectOKRRequest(t, router, http.MethodPut, base, projectOKRConfigJSON(), http.StatusOK)

	// Create a new metric with target, direction, and custom bar widget.
	res := projectOKRRequest(t, router, http.MethodPost, base+"/metrics",
		`{"id":"impressions","name":"Impressions","unit":"views","target":5000,"direction":"up","description":"Daily impressions","widgetId":"imp-bar","chartType":"bar","group":"reach"}`,
		http.StatusOK)
	var metricEnv struct {
		Data okr.MetricMutationResult `json:"data"`
	}
	if err := json.Unmarshal(res.Body.Bytes(), &metricEnv); err != nil {
		t.Fatal(err)
	}
	if !metricEnv.Data.Created || metricEnv.Data.Metric.ID != "impressions" || metricEnv.Data.Metric.Target == nil || *metricEnv.Data.Metric.Target != 5000 {
		t.Fatalf("unexpected metric create response: %+v", metricEnv.Data)
	}

	// Update widget order and title.
	projectOKRRequest(t, router, http.MethodPut, base+"/dashboard/widgets/imp-bar",
		`{"type":"metricTrend","title":"Reach Impressions","metricIds":["impressions"],"chartType":"bar","group":"reach","order":-1}`,
		http.StatusOK)

	// Write evidence file and batch record time-series observations.
	entry, _ := a.Projects.Entry(id)
	evPath := filepath.Join(entry.Dir, "materials", "reach.json")
	if err := os.MkdirAll(filepath.Dir(evPath), 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(evPath, []byte(`{"impressions":[1200,1850]}`), 0600); err != nil {
		t.Fatal(err)
	}
	batchRes := projectOKRRequest(t, router, http.MethodPost, base+"/metrics/batch",
		`{"items":[{"metricId":"impressions","date":"2026-11-02","value":1200,"evidence":"materials/reach.json","note":"d1"},{"metricId":"impressions","date":"2026-11-03","value":1850,"evidence":"materials/reach.json","note":"d2"}]}`,
		http.StatusOK)
	var batchEnv struct {
		Data okr.RecordMetricsBatchResult `json:"data"`
	}
	if err := json.Unmarshal(batchRes.Body.Bytes(), &batchEnv); err != nil {
		t.Fatal(err)
	}
	if batchEnv.Data.RecordedCount != 2 || batchEnv.Data.DeduplicatedCount != 0 {
		t.Fatalf("unexpected batch response: %+v", batchEnv.Data)
	}

	// Query dashboard spec and verify widget, metric, and time-series data.
	specRes := projectOKRRequest(t, router, http.MethodGet, base+"/dashboard/spec", "", http.StatusOK)
	var specEnv struct {
		Data okr.DashboardView `json:"data"`
	}
	if err := json.Unmarshal(specRes.Body.Bytes(), &specEnv); err != nil {
		t.Fatal(err)
	}
	if len(specEnv.Data.Dashboard.Widgets) == 0 || specEnv.Data.Dashboard.Widgets[0].ID != "imp-bar" {
		t.Fatalf("expected imp-bar first in dashboard widgets, got %+v", specEnv.Data.Dashboard.Widgets)
	}
	var foundSeries *okr.MetricSeries
	for i := range specEnv.Data.Metrics {
		if specEnv.Data.Metrics[i].Metric.ID == "impressions" {
			foundSeries = &specEnv.Data.Metrics[i]
		}
	}
	if foundSeries == nil || len(foundSeries.Points) != 2 || foundSeries.Latest == nil || foundSeries.Latest.Value != 1850 {
		t.Fatalf("expected 2 points and latest 1850, got %+v", foundSeries)
	}

	// Reopen a fresh okr.Store against the same data dir and verify persistence across reload.
	reopened := OpenProjectOKR(t.TempDir(), a.Projects)
	if reopened == nil {
		t.Fatal("failed to open fresh OKR store")
	}
	reloadedView, err := reopened.DashboardView(id)
	if err != nil {
		t.Fatalf("reloaded DashboardView: %v", err)
	}
	if reloadedView.Revision != specEnv.Data.Revision || len(reloadedView.Metrics) != 2 {
		t.Fatalf("reloaded state mismatch: got rev=%d metrics=%d", reloadedView.Revision, len(reloadedView.Metrics))
	}

	// Validate endpoint returns healthy report.
	valRes := projectOKRRequest(t, router, http.MethodGet, base+"/validate", "", http.StatusOK)
	var valEnv struct {
		Data okr.ValidationReport `json:"data"`
	}
	if err := json.Unmarshal(valRes.Body.Bytes(), &valEnv); err != nil {
		t.Fatal(err)
	}
	if !valEnv.Data.Valid || valEnv.Data.PendingChanges || valEnv.Data.MetricCount != 2 {
		t.Fatalf("unexpected validation report: %+v", valEnv.Data)
	}

	// Reject mismatched path ID vs body ID.
	projectOKRRequest(t, router, http.MethodPut, base+"/metrics/impressions", `{"id":"other","name":"Bad"}`, http.StatusBadRequest)
	projectOKRRequest(t, router, http.MethodPut, base+"/dashboard/widgets/imp-bar", `{"id":"other","type":"metricTrend"}`, http.StatusBadRequest)
	// Reject missing value in batch item.
	projectOKRRequest(t, router, http.MethodPost, base+"/metrics/batch", `{"items":[{"metricId":"impressions","date":"2026-11-03"}]}`, http.StatusBadRequest)

	// Delete widget and metric cleanly.
	projectOKRRequest(t, router, http.MethodDelete, base+"/dashboard/widgets/imp-bar", "", http.StatusOK)
	projectOKRRequest(t, router, http.MethodDelete, base+"/metrics/impressions", "", http.StatusOK)
	// Deleting non-existent metric returns 404.
	projectOKRRequest(t, router, http.MethodDelete, base+"/metrics/impressions", "", http.StatusNotFound)
}

func TestProjectOKRHTMLDashboardAllowlistAPI(t *testing.T) {
	t.Parallel()
	a, router, id := projectOKRFixture(t)
	router.GET("/projects/:key/okr/dashboard", a.ProjectOKRDashboard)
	router.PATCH("/projects/:key/okr/dashboard/html/metrics", a.ProjectOKRDashboardHTMLMetrics)
	router.POST("/projects/:key/okr/metrics", a.ProjectOKRMetricUpsert)

	entry, _ := a.Projects.Entry(id)
	dashDir := filepath.Join(entry.Dir, ".roami", "okr", "dashboard")
	if err := os.MkdirAll(dashDir, 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dashDir, "index.html"), []byte(`<main>HTML board</main>`), 0600); err != nil {
		t.Fatal(err)
	}
	var cfg okr.Config
	if err := json.Unmarshal([]byte(projectOKRConfigJSON()), &cfg); err != nil {
		t.Fatal(err)
	}
	cfg.Dashboard = &okr.Dashboard{
		SchemaVersion: 2,
		HTML: &okr.HTMLDashboard{
			Entry:     "dashboard/index.html",
			Assets:    []string{"dashboard/index.html"},
			MetricIDs: []string{"users"},
		},
	}
	raw, _ := json.Marshal(cfg)
	base := "/projects/" + id + "/okr"
	projectOKRRequest(t, router, http.MethodPut, base, string(raw), http.StatusOK)

	// Add a metric without putting it on HTML dashboard yet, then add via PATCH /dashboard/html/metrics.
	projectOKRRequest(t, router, http.MethodPost, base+"/metrics",
		`{"id":"clicks","name":"Clicks","unit":"count","includeInDashboard":false}`,
		http.StatusOK)
	projectOKRRequest(t, router, http.MethodPatch, base+"/dashboard/html/metrics",
		`{"add":["clicks"]}`,
		http.StatusOK)

	dashRes := projectOKRRequest(t, router, http.MethodGet, base+"/dashboard", "", http.StatusOK)
	var dashEnv struct {
		Data struct {
			MetricIDs []string `json:"metricIds"`
		} `json:"data"`
	}
	if err := json.Unmarshal(dashRes.Body.Bytes(), &dashEnv); err != nil {
		t.Fatal(err)
	}
	if len(dashEnv.Data.MetricIDs) != 2 || dashEnv.Data.MetricIDs[1] != "clicks" {
		t.Fatalf("expected clicks in HTML dashboard metricIds, got %+v", dashEnv.Data.MetricIDs)
	}
}
