package okr

import (
	"errors"
	"os"
	"path/filepath"
	"slices"
	"testing"
)

func strPtr(v string) *string     { return &v }
func floatPtr(v float64) *float64 { return &v }
func boolPtr(v bool) *bool        { return &v }

func TestDashboardCRUDAndBatchRecordEndToEnd(t *testing.T) {
	t.Parallel()
	s, project := fileStore(t)
	w, err := s.Save("project", testConfig())
	if err != nil {
		t.Fatal(err)
	}

	// 1. Add a new metric with target, direction, description, and bar chart widget.
	res, err := s.UpsertMetric("project", UpsertMetricRequest{
		ID:          "daily-views",
		Name:        "Daily Views",
		Unit:        strPtr("views"),
		Target:      floatPtr(500),
		Direction:   strPtr("up"),
		Description: strPtr("Confirmed daily video views"),
		WidgetID:    "views-bar",
		ChartType:   "bar",
		Group:       "engagement",
	})
	if err != nil {
		t.Fatalf("UpsertMetric create: %v", err)
	}
	if !res.Created || res.Revision != w.Revision+1 || res.Metric.Target == nil || *res.Metric.Target != 500 || res.Metric.Direction != "up" {
		t.Fatalf("unexpected UpsertMetric result: %+v", res)
	}

	// 2. Update the metric name and target.
	updated, err := s.UpsertMetric("project", UpsertMetricRequest{
		ID:     "daily-views",
		Name:   "Daily Verified Views",
		Target: floatPtr(1000),
	})
	if err != nil {
		t.Fatalf("UpsertMetric update: %v", err)
	}
	if updated.Created || updated.Metric.Name != "Daily Verified Views" || *updated.Metric.Target != 1000 || updated.Metric.Unit != "views" {
		t.Fatalf("unexpected updated metric: %+v", updated)
	}

	// 3. Upsert a custom dashboard widget with explicit order.
	wRes, err := s.UpsertDashboardWidget("project", DashboardWidget{
		ID:          "views-bar",
		Type:        "metricTrend",
		Title:       "Engagement Views",
		MetricIDs:   []string{"daily-views"},
		ChartType:   "bar",
		Group:       "engagement",
		Order:       -1,
		Description: "Daily verified bar chart",
	})
	if err != nil {
		t.Fatalf("UpsertDashboardWidget: %v", err)
	}
	if wRes.Created || wRes.Dashboard.Widgets[0].ID != "views-bar" || wRes.Dashboard.Widgets[0].ChartType != "bar" {
		t.Fatalf("expected ordered updated widget first, got %+v", wRes.Dashboard.Widgets)
	}

	// 4. Write evidence file and batch-record observations for multiple metrics.
	evidenceRel := "materials/2026-11-03/report.json"
	evidenceAbs := filepath.Join(project, evidenceRel)
	if err := os.MkdirAll(filepath.Dir(evidenceAbs), 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(evidenceAbs, []byte(`{"views":420,"users":18}`), 0600); err != nil {
		t.Fatal(err)
	}
	batch, err := s.RecordMetricsBatch("project", []RecordMetricRequest{
		{MetricID: "daily-views", Date: "2026-11-02", Value: 310, Evidence: evidenceRel, Note: "day 1"},
		{MetricID: "daily-views", Date: "2026-11-03", Value: 420, Evidence: evidenceRel, Note: "day 2"},
		{MetricID: "users", Date: "2026-11-03", Value: 18, Evidence: evidenceRel, Note: "day 2"},
	})
	if err != nil {
		t.Fatalf("RecordMetricsBatch: %v", err)
	}
	if batch.RecordedCount != 3 || batch.DeduplicatedCount != 0 || batch.Revision != wRes.Revision+1 {
		t.Fatalf("unexpected batch result: %+v", batch)
	}

	// Identical batch retry is 100% deduplicated with no revision bump.
	retry, err := s.RecordMetricsBatch("project", []RecordMetricRequest{
		{MetricID: "daily-views", Date: "2026-11-02", Value: 310, Evidence: evidenceRel, Note: "day 1"},
		{MetricID: "daily-views", Date: "2026-11-03", Value: 420, Evidence: evidenceRel, Note: "day 2"},
		{MetricID: "users", Date: "2026-11-03", Value: 18, Evidence: evidenceRel, Note: "day 2"},
	})
	if err != nil {
		t.Fatalf("RecordMetricsBatch retry: %v", err)
	}
	if retry.RecordedCount != 0 || retry.DeduplicatedCount != 3 || retry.Revision != batch.Revision {
		t.Fatalf("expected deduplicated batch retry, got %+v", retry)
	}

	// Partial invalid batch must fail atomically without mutating state.
	if _, err := s.RecordMetricsBatch("project", []RecordMetricRequest{
		{MetricID: "daily-views", Date: "2026-11-03", Value: 999},
		{MetricID: "nonexistent", Date: "2026-11-03", Value: 1},
	}); !errors.Is(err, ErrInvalid) {
		t.Fatalf("expected ErrInvalid for bad batch item, got %v", err)
	}

	// 5. Query DashboardView and verify metric, widget, and time-series points survive reload.
	view, err := s.DashboardView("project")
	if err != nil {
		t.Fatalf("DashboardView: %v", err)
	}
	if view.Revision != batch.Revision || len(view.Metrics) != 2 {
		t.Fatalf("unexpected DashboardView: %+v", view)
	}
	var dv *MetricSeries
	for i := range view.Metrics {
		if view.Metrics[i].Metric.ID == "daily-views" {
			dv = &view.Metrics[i]
		}
	}
	if dv == nil || len(dv.Points) != 2 || dv.Latest == nil || dv.Latest.Value != 420 {
		t.Fatalf("expected 2 points with latest 420 for daily-views, got %+v", dv)
	}

	// 6. Validate reports healthy, no pending changes.
	report, err := s.Validate("project")
	if err != nil {
		t.Fatalf("Validate: %v", err)
	}
	if !report.Valid || report.PendingChanges || report.DashboardMode != "widgets" || report.MetricCount != 2 {
		t.Fatalf("unexpected validation report: %+v", report)
	}

	// 7. Delete widget and delete metric (KR-referenced metric must fail; unreferenced must succeed).
	if _, err := s.DeleteMetric("project", "users"); !errors.Is(err, ErrInvalid) {
		t.Fatalf("expected ErrInvalid deleting KR-referenced metric, got %v", err)
	}
	if _, err := s.DeleteDashboardWidget("project", "views-bar"); err != nil {
		t.Fatalf("DeleteDashboardWidget: %v", err)
	}
	afterDel, err := s.DeleteMetric("project", "daily-views")
	if err != nil {
		t.Fatalf("DeleteMetric: %v", err)
	}
	if len(afterDel.Metrics) != 1 || afterDel.Metrics[0].ID != "users" {
		t.Fatalf("expected daily-views removed, got %+v", afterDel.Metrics)
	}
	// Historical observations are preserved even after metric removal.
	if len(afterDel.Observations) != 3 {
		t.Fatalf("expected 3 preserved observations, got %d", len(afterDel.Observations))
	}
}

func TestHTMLDashboardMetricAllowlistCRUDAndValidation(t *testing.T) {
	t.Parallel()
	s, project := fileStore(t)
	dashDir := filepath.Join(project, bundleRoot, "dashboard")
	if err := os.MkdirAll(dashDir, 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dashDir, "index.html"), []byte(`<main>Dashboard</main>`), 0600); err != nil {
		t.Fatal(err)
	}
	cfg := testConfig()
	cfg.Dashboard = &Dashboard{
		SchemaVersion: 2,
		HTML: &HTMLDashboard{
			Entry:     "dashboard/index.html",
			Assets:    []string{"dashboard/index.html"},
			MetricIDs: []string{"users"},
		},
	}
	w, err := s.Save("project", cfg)
	if err != nil {
		t.Fatal(err)
	}
	initialDigest := w.ProjectFiles.DashboardDigest

	// Adding a metric with includeInDashboard=true automatically adds it to html.metricIds and updates digest.
	created, err := s.UpsertMetric("project", UpsertMetricRequest{
		ID:                 "clicks",
		Name:               "Clicks",
		Unit:               strPtr("count"),
		IncludeInDashboard: boolPtr(true),
	})
	if err != nil {
		t.Fatalf("UpsertMetric on HTML dashboard: %v", err)
	}
	if !slices.Contains(created.Dashboard.HTML.MetricIDs, "clicks") {
		t.Fatalf("expected clicks in html.metricIds, got %+v", created.Dashboard.HTML.MetricIDs)
	}
	bundle, _, err := s.Dashboard("project")
	if err != nil {
		t.Fatalf("Dashboard bundle reload: %v", err)
	}
	if bundle.Digest == initialDigest || !slices.Contains(bundle.MetricIDs, "clicks") {
		t.Fatalf("expected updated HTML dashboard digest and metricIds, got %+v", bundle)
	}

	// Schema1 widget CRUD must be rejected on Schema2 HTML dashboards.
	if _, err := s.UpsertDashboardWidget("project", DashboardWidget{ID: "w1", Type: "metricTrend"}); !errors.Is(err, ErrInvalid) {
		t.Fatalf("expected ErrInvalid for schema1 widget on HTML dashboard, got %v", err)
	}

	// Removing clicks from HTML allowlist succeeds and Validate flags it as a warning (not on dashboard).
	if _, err := s.UpdateHTMLDashboardMetrics("project", nil, []string{"clicks"}); err != nil {
		t.Fatalf("UpdateHTMLDashboardMetrics remove: %v", err)
	}
	report, err := s.Validate("project")
	if err != nil {
		t.Fatal(err)
	}
	if !report.Valid || report.DashboardMode != "html" || report.DashboardMetricCount != 1 {
		t.Fatalf("unexpected report: %+v", report)
	}
	foundUncovered := false
	for _, issue := range report.Issues {
		if issue.Code == "METRIC_NOT_ON_DASHBOARD" {
			foundUncovered = true
		}
	}
	if !foundUncovered {
		t.Fatalf("expected METRIC_NOT_ON_DASHBOARD warning, got %+v", report.Issues)
	}

	// Re-adding clicks back to HTML allowlist clears the warning.
	if _, err := s.UpdateHTMLDashboardMetrics("project", []string{"clicks"}, nil); err != nil {
		t.Fatalf("UpdateHTMLDashboardMetrics add: %v", err)
	}
	report, err = s.Validate("project")
	if err != nil {
		t.Fatal(err)
	}
	if len(report.Issues) != 0 {
		t.Fatalf("expected 0 issues after re-adding clicks, got %+v", report.Issues)
	}
}

func TestDashboardCRUDWorksInSQLiteMode(t *testing.T) {
	t.Parallel()
	s, _ := testStore(t)
	if _, err := s.Save("project", testConfig()); err != nil {
		t.Fatal(err)
	}
	if _, err := s.UpsertMetric("project", UpsertMetricRequest{ID: "signups", Name: "Signups", Unit: strPtr("users")}); err != nil {
		t.Fatal(err)
	}
	batch, err := s.RecordMetricsBatch("project", []RecordMetricRequest{
		{MetricID: "signups", Date: "2026-11-03", Value: 25, Note: "sqlite test"},
	})
	if err != nil || batch.RecordedCount != 1 {
		t.Fatalf("batch=%+v err=%v", batch, err)
	}
	view, err := s.DashboardView("project")
	if err != nil || len(view.Metrics) != 2 {
		t.Fatalf("view=%+v err=%v", view, err)
	}
}
