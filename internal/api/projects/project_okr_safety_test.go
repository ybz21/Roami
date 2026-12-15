package projects

import (
	"encoding/json"
	"net/http"
	"os"
	"path/filepath"
	"testing"

	"github.com/ybz21/Roami/internal/okr"
)

func TestProjectOKROverviewSkipsBrokenPointerAndKeepsHealthyProject(t *testing.T) {
	t.Parallel()
	a, router, healthy := projectOKRFixture(t)
	root := t.TempDir()
	damaged, ok := a.Projects.Add(root, "Damaged")
	if !ok {
		t.Fatal("failed to register damaged project")
	}
	for _, projectID := range []string{healthy, damaged} {
		projectOKRRequest(t, router, http.MethodPut, "/projects/"+projectID+"/okr", projectOKRConfigJSON(), http.StatusOK)
	}
	pointer := filepath.Join(root, ".roami", "okr", "state", "current.json")
	if err := os.WriteFile(pointer, []byte(`{"schemaVersion":1,"revision":1,"snapshot":"state/confirmed-revisions/missing.json"}`), 0600); err != nil {
		t.Fatal(err)
	}
	response := projectOKRRequest(t, router, http.MethodGet, "/okr", "", http.StatusOK)
	var result struct {
		Data []okr.Overview `json:"data"`
	}
	if err := json.Unmarshal(response.Body.Bytes(), &result); err != nil || len(result.Data) != 1 || result.Data[0].ProjectID != healthy {
		t.Fatal(response.Body.String(), err)
	}
	projectOKRRequest(t, router, http.MethodGet, "/projects/"+damaged+"/okr", "", http.StatusBadRequest)
}
