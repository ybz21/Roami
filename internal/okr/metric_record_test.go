package okr

import (
	"errors"
	"os"
	"path/filepath"
	"testing"
)

func TestRecordMetricIdempotentEvidenceAndDashboardSnapshot(t *testing.T) {
	t.Parallel()
	s, project := fileStore(t)
	w, err := s.Save("project", testConfig())
	if err != nil {
		t.Fatal(err)
	}
	evidenceRel := "materials/daily-stats.json"
	evidenceAbs := filepath.Join(project, evidenceRel)
	if err := os.MkdirAll(filepath.Dir(evidenceAbs), 0700); err != nil {
		t.Fatal(err)
	}
	evidenceBody := []byte(`{"users":42,"source":"dashboard-export"}`)
	if err := os.WriteFile(evidenceAbs, evidenceBody, 0600); err != nil {
		t.Fatal(err)
	}

	first, err := s.RecordMetric("project", RecordMetricRequest{
		MetricID: "users",
		Value:    42,
		Evidence: "./" + evidenceRel,
		Note:     "daily snapshot",
	})
	if err != nil {
		t.Fatal(err)
	}
	if first.Deduplicated {
		t.Fatal("first write should not be deduplicated")
	}
	if first.Revision != w.Revision+1 {
		t.Fatalf("revision = %d, want %d", first.Revision, w.Revision+1)
	}
	if first.Observation.Date != "2026-11-03" {
		t.Fatalf("default date = %q, want 2026-11-03", first.Observation.Date)
	}
	if first.Observation.EvidencePath != evidenceRel || first.Observation.EvidenceSHA256 != hashText(evidenceBody) {
		t.Fatalf("unexpected evidence receipt: %+v", first.Observation)
	}

	// Identical retry is idempotent and does not bump revision.
	retry, err := s.RecordMetric("project", RecordMetricRequest{
		MetricID: "users",
		Date:     "2026-11-03",
		Value:    42,
		Evidence: evidenceRel,
		Note:     "daily snapshot",
	})
	if err != nil {
		t.Fatal(err)
	}
	if !retry.Deduplicated || retry.Revision != first.Revision || retry.Observation.ID != first.Observation.ID {
		t.Fatalf("expected deduplicated retry, got %+v", retry)
	}

	// Updated value on the same date appends a new confirmed observation.
	updated, err := s.RecordMetric("project", RecordMetricRequest{
		MetricID: "users",
		Date:     "2026-11-03",
		Value:    48,
		Evidence: evidenceRel,
		Note:     "recounted",
	})
	if err != nil {
		t.Fatal(err)
	}
	if updated.Deduplicated || updated.Revision != first.Revision+1 {
		t.Fatalf("expected new revision for changed value, got %+v", updated)
	}

	confirmed, err := s.Get("project")
	if err != nil {
		t.Fatal(err)
	}
	if len(confirmed.Observations) != 2 || confirmed.Observations[1].Value != 48 || confirmed.Observations[1].EvidenceSHA256 != hashText(evidenceBody) {
		t.Fatalf("confirmed snapshot did not reflect observations: %+v", confirmed.Observations)
	}
}

func TestRecordMetricWorksWithConnectorBoundMetricAndRejectsBadEvidence(t *testing.T) {
	t.Parallel()
	s, project, before, _ := connectorFixture(t, false)
	result, err := s.RecordMetric("project", RecordMetricRequest{
		MetricID: "users",
		Date:     "2026-11-03",
		Value:    0,
		Evidence: "evidence/source-response.json",
		Note:     "verified zero",
	})
	if err != nil {
		t.Fatalf("connector-bound metric record failed: %v", err)
	}
	if result.Revision != before.Revision+1 || result.Observation.Value != 0 || result.Observation.SourceKey != before.Metrics[0].SourceKey {
		t.Fatalf("unexpected result: %+v", result)
	}

	// Missing evidence file or path traversal must be rejected as ErrInvalid.
	for _, bad := range []string{"../outside.txt", "/etc/passwd", "materials/does-not-exist.json", `a\b.json`} {
		if _, err := s.RecordMetric("project", RecordMetricRequest{
			MetricID: "users",
			Date:     "2026-11-03",
			Value:    10,
			Evidence: bad,
		}); !errors.Is(err, ErrInvalid) {
			t.Errorf("evidence %q: got err=%v, want ErrInvalid", bad, err)
		}
	}

	// Symlink evidence file must be rejected.
	outside := filepath.Join(t.TempDir(), "secret.txt")
	if err := os.WriteFile(outside, []byte("secret"), 0600); err != nil {
		t.Fatal(err)
	}
	link := filepath.Join(project, "evidence", "link.txt")
	if err := os.Symlink(outside, link); err == nil {
		if _, err := s.RecordMetric("project", RecordMetricRequest{
			MetricID: "users",
			Date:     "2026-11-03",
			Value:    10,
			Evidence: "evidence/link.txt",
		}); !errors.Is(err, ErrInvalid) {
			t.Fatalf("symlink evidence should fail with ErrInvalid, got %v", err)
		}
	}

	// Unknown metric or future date fails with ErrInvalid.
	if _, err := s.RecordMetric("project", RecordMetricRequest{MetricID: "unknown", Date: "2026-11-03", Value: 1}); !errors.Is(err, ErrInvalid) {
		t.Fatalf("unknown metric err=%v, want ErrInvalid", err)
	}
	if _, err := s.RecordMetric("project", RecordMetricRequest{MetricID: "users", Date: "2026-11-04", Value: 1}); !errors.Is(err, ErrInvalid) {
		t.Fatalf("future date err=%v, want ErrInvalid", err)
	}
}

func TestRecordMetricSQLiteStore(t *testing.T) {
	t.Parallel()
	s, _ := testStore(t)
	if _, err := s.RecordMetric("missing", RecordMetricRequest{MetricID: "users", Date: "2026-11-03", Value: 5}); !errors.Is(err, ErrNotFound) {
		t.Fatalf("missing workspace err=%v, want ErrNotFound", err)
	}
	if _, err := s.Save("project", testConfig()); err != nil {
		t.Fatal(err)
	}
	first, err := s.RecordMetric("project", RecordMetricRequest{MetricID: "users", Date: "2026-11-03", Value: 5, Note: "manual"})
	if err != nil || first.Deduplicated || first.Revision != 2 {
		t.Fatalf("first=%+v err=%v", first, err)
	}
	second, err := s.RecordMetric("project", RecordMetricRequest{MetricID: "users", Date: "2026-11-03", Value: 5, Note: "manual"})
	if err != nil || !second.Deduplicated || second.Revision != 2 {
		t.Fatalf("second=%+v err=%v", second, err)
	}
}
