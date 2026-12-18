package projects

import (
	"encoding/json"
	"net/http"
	"os"
	"path/filepath"
	"testing"

	"github.com/ybz21/Roami/internal/okr"
)

func TestProjectOKRMetricRecordEndpoint(t *testing.T) {
	t.Parallel()
	a, router, projectID := projectOKRFixture(t)
	router.POST("/projects/:key/okr/metrics/record", a.ProjectOKRMetricRecord)

	base := "/projects/" + projectID + "/okr"
	projectOKRRequest(t, router, http.MethodPut, base, projectOKRConfigJSON(), http.StatusOK)

	entry, ok := a.Projects.Entry(projectID)
	if !ok {
		t.Fatal("missing fixture project")
	}
	evidenceRel := "materials/metrics.json"
	evidenceAbs := filepath.Join(entry.Dir, evidenceRel)
	if err := os.MkdirAll(filepath.Dir(evidenceAbs), 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(evidenceAbs, []byte(`{"users":25}`), 0600); err != nil {
		t.Fatal(err)
	}

	payload := `{"metricId":"users","date":"2001-01-01","value":25,"evidence":"materials/metrics.json","note":"verified"}`
	resp := projectOKRRequest(t, router, http.MethodPost, base+"/metrics/record", payload, http.StatusOK)
	var first struct {
		Data okr.RecordMetricResult `json:"data"`
	}
	if err := json.Unmarshal(resp.Body.Bytes(), &first); err != nil {
		t.Fatal(err)
	}
	if first.Data.Deduplicated || first.Data.Revision != 2 || first.Data.Observation.Value != 25 || first.Data.Observation.EvidencePath != evidenceRel || first.Data.Observation.EvidenceSHA256 == "" {
		t.Fatalf("unexpected first record result: %+v", first.Data)
	}

	// Retry with identical payload is idempotent.
	resp = projectOKRRequest(t, router, http.MethodPost, base+"/metrics/record", payload, http.StatusOK)
	var retry struct {
		Data okr.RecordMetricResult `json:"data"`
	}
	if err := json.Unmarshal(resp.Body.Bytes(), &retry); err != nil {
		t.Fatal(err)
	}
	if !retry.Data.Deduplicated || retry.Data.Revision != 2 || retry.Data.Observation.ID != first.Data.Observation.ID {
		t.Fatalf("expected deduplicated retry, got %+v", retry.Data)
	}

	// Confirmed GET immediately includes the observation for the dashboard.
	w := decodeProjectOKR(t, projectOKRRequest(t, router, http.MethodGet, base, "", http.StatusOK))
	if len(w.Observations) != 1 || w.Observations[0].Value != 25 || w.Observations[0].EvidencePath != evidenceRel {
		t.Fatalf("dashboard workspace missing observation: %+v", w.Observations)
	}

	// Reject malformed / missing value / unknown fields / missing evidence.
	for _, bad := range []string{
		`{"metricId":"users","date":"2001-01-01"}`,
		`{"metricId":"users","date":"2001-01-01","value":null}`,
		`{"metricId":"users","date":"2001-01-01","value":1,"unknown":true}`,
		`{"metricId":"users","date":"2001-01-01","value":1,"evidence":"missing.json"}`,
	} {
		projectOKRRequest(t, router, http.MethodPost, base+"/metrics/record", bad, http.StatusBadRequest)
	}
	projectOKRRequest(t, router, http.MethodPost, "/projects/no-such-project/okr/metrics/record", payload, http.StatusNotFound)
}
