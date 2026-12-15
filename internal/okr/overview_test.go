package okr

import "testing"

func TestOverviewKeepsSourceDatesAndFirstBaseline(t *testing.T) {
	t.Parallel()
	w := Workspace{Config: Config{StartDate: "2026-11-01", Metrics: []Metric{{ID: "stars", Source: "github", SourceKey: "github:7:stars"}}, KeyResults: []KeyResult{{ID: "growth", MetricID: "stars", DueDate: "2026-11-03"}}}}
	for i, o := range []Observation{
		{Date: "2026-11-01", Value: 10}, {Date: "2026-11-01", Value: 12},
		{Date: "2026-11-03", Value: 18}, {Date: "2026-11-02", Value: 16},
		{Date: "2026-11-03", Value: 17}, {Date: "2026-11-04", Value: 100},
	} {
		o.MetricID, o.Source, o.SourceKey = "stars", "github", "github:7:stars"
		if i == 5 {
			o.SourceKey = "github:old:stars"
		}
		w.Observations = append(w.Observations, o)
	}
	r := overview(w).KeyResults[0]
	if r.Baseline.Value != 10 || r.Latest.Value != 17 || r.Delta == nil || *r.Delta != 1 {
		t.Fatal(r)
	}
	w.Observations = append(w.Observations, Observation{MetricID: "stars", Source: "github", SourceKey: "github:7:stars", Date: "2026-11-04", Value: 200})
	if overview(w).KeyResults[0].Latest.Value != 17 {
		t.Fatal("post-deadline data changed the KR")
	}
	w.Observations = w.Observations[:2]
	if overview(w).KeyResults[0].Delta != nil {
		t.Fatal("first-day baseline became daily zero")
	}
}

func TestOverviewOrdersDailyCorrectionsByCaptureTimeAndID(t *testing.T) {
	t.Parallel()
	w := Workspace{Config: Config{StartDate: "2026-11-01",
		Metrics:    []Metric{{ID: "users", Source: "manual"}},
		KeyResults: []KeyResult{{ID: "reach", MetricID: "users", DueDate: "2026-11-03"}},
	}}
	for _, o := range []Observation{
		{ID: "z", Date: "2026-11-03", CapturedAt: "2026-11-03T01:00:00Z", Value: 17},
		{ID: "a", Date: "2026-11-01", CapturedAt: "2026-11-04T01:00:00Z", Value: 15},
		{ID: "b", Date: "2026-11-02", CapturedAt: "2026-11-02T23:00:00Z", Value: 12},
		{ID: "a", Date: "2026-11-03", CapturedAt: "2026-11-03T09:00:00+08:00", Value: 16},
		{ID: "b", Date: "2026-11-01", CapturedAt: "2026-11-01T01:00:00Z", Value: 10},
		{ID: "a", Date: "2026-11-02", CapturedAt: "2026-11-02T01:00:00Z", Value: 11},
	} {
		o.MetricID, o.Source, o.SourceKey = "users", "manual", "manual:users"
		w.Observations = append(w.Observations, o)
	}
	for i, j := 0, len(w.Observations)-1; i < j; i, j = i+1, j-1 {
		w.Observations[i], w.Observations[j] = w.Observations[j], w.Observations[i]
		r := overview(w).KeyResults[0]
		if r.Baseline.Value != 10 || r.Latest.Value != 17 || r.Delta == nil || *r.Delta != 5 {
			t.Fatal(r)
		}
	}
}
