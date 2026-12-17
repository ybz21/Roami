package okrcli

import (
	"bytes"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/ybz21/Roami/internal/okr"
)

func fixedNow() time.Time {
	return time.Date(2026, 12, 17, 10, 0, 0, 0, shanghaiZone)
}

func sampleWorkspace() *okr.Workspace {
	return &okr.Workspace{
		ProjectID: "proj_demo",
		Config: okr.Config{
			Revision:  5,
			Objective: "扩大 Roami 开源社区影响力",
			StartDate: "2026-11-01",
			EndDate:   "2026-12-31",
			Metrics: []okr.Metric{
				{ID: "stars", Name: "GitHub Stars", Unit: "个", Source: "github", Repo: "ybz21/Roami", Field: "stars", SourceKey: "github:42:stars"},
				{ID: "posts", Name: "有效宣发帖", Unit: "篇", Source: "manual", SourceKey: "manual:posts"},
			},
			KeyResults: []okr.KeyResult{
				{ID: "kr1", Title: "仓库 Stars 达标", Horizon: "long", MetricID: "stars", Target: 500, Mode: "atLeast", DueDate: "2026-12-31"},
				{ID: "kr2", Title: "持续发布高质量内容", Horizon: "short", MetricID: "posts", Target: 20, Mode: "increase", DueDate: "2026-12-31"},
			},
		},
		Observations: []okr.Observation{
			{ID: "o1", MetricID: "stars", Date: "2026-11-20", Value: 90, Source: "github", SourceKey: "github:42:stars", CapturedAt: "2026-11-20T09:00:00Z"},
			{ID: "o2", MetricID: "stars", Date: "2026-12-15", Value: 120, Source: "github", SourceKey: "github:42:stars", CapturedAt: "2026-12-15T09:00:00Z"},
			{ID: "o3", MetricID: "stars", Date: "2026-12-17", Value: 136, Source: "github", SourceKey: "github:42:stars", CapturedAt: "2026-12-17T08:00:00Z", EvidencePath: "materials/github.json", Note: "晨检"},
			{ID: "o4", MetricID: "posts", Date: "2026-12-16", Value: 8, Source: "manual", SourceKey: "manual:posts", CapturedAt: "2026-12-16T10:00:00Z", Note: "已发 8 篇"},
			// Stale sourceKey observation must be ignored just like the dashboard.
			{ID: "o_stale", MetricID: "stars", Date: "2026-12-17", Value: 999, Source: "github", SourceKey: "github:999:stars", CapturedAt: "2026-12-17T09:00:00Z"},
		},
		UpdatedAt: "2026-12-17T08:00:00Z",
	}
}

func runTestCLI(t *testing.T, args []string, stdin string) (int, string, string) {
	t.Helper()
	t.Setenv("ROAMI_HOME", t.TempDir())
	var stdout, stderr bytes.Buffer
	code := run(args, strings.NewReader(stdin), &stdout, &stderr, fixedNow)
	return code, stdout.String(), stderr.String()
}

func TestShowUsesEnvProjectIDAndFormatsJSONAndText(t *testing.T) {
	ws := sampleWorkspace()
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodGet || r.URL.Path != "/api/projects/proj_demo/okr" {
			t.Errorf("unexpected request: %s %s", r.Method, r.URL.Path)
			w.WriteHeader(http.StatusNotFound)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(map[string]any{"data": ws})
	}))
	defer server.Close()

	t.Setenv("ROAMI_PROJECT_ID", "proj_demo")

	code, stdout, stderr := runTestCLI(t, []string{"show", "--server", server.URL, "--json"}, "")
	if code != 0 || stderr != "" {
		t.Fatalf("show --json failed: code=%d stderr=%q stdout=%q", code, stderr, stdout)
	}
	var view ShowView
	if err := json.Unmarshal([]byte(stdout), &view); err != nil {
		t.Fatalf("invalid json: %v\n%s", err, stdout)
	}
	if !view.Configured || view.ProjectID != "proj_demo" || view.Revision != 5 || view.Objective != ws.Objective {
		t.Fatalf("unexpected ShowView: %+v", view)
	}
	if len(view.Metrics) != 2 || view.Metrics[0].Latest == nil || view.Metrics[0].Latest.Value != 136 {
		t.Fatalf("expected stars latest=136 (ignoring stale sourceKey), got %+v", view.Metrics)
	}
	if len(view.KeyResults) != 2 || view.KeyResults[0].Latest == nil || view.KeyResults[0].Latest.Value != 136 {
		t.Fatalf("expected kr1 latest=136, got %+v", view.KeyResults)
	}

	// Text mode
	code, stdout, stderr = runTestCLI(t, []string{"show", "--server", server.URL}, "")
	if code != 0 || stderr != "" {
		t.Fatalf("show text failed: code=%d stderr=%q", code, stderr)
	}
	for _, want := range []string{"proj_demo", "r5", "扩大 Roami 开源社区影响力", "136 个", "materials/github.json"} {
		if !strings.Contains(stdout, want) {
			t.Errorf("show text missing %q:\n%s", want, stdout)
		}
	}
}

func TestMetricReadFiltersByMetricAndDays(t *testing.T) {
	ws := sampleWorkspace()
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodGet || r.URL.Path != "/api/projects/proj_override/okr" {
			t.Errorf("unexpected request: %s %s", r.Method, r.URL.Path)
			w.WriteHeader(http.StatusNotFound)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(map[string]any{"data": ws})
	}))
	defer server.Close()

	// --project overrides ROAMI_PROJECT_ID
	t.Setenv("ROAMI_PROJECT_ID", "proj_env_ignored")

	code, stdout, stderr := runTestCLI(t, []string{
		"metric", "read",
		"--project", "proj_override",
		"--metric", "stars",
		"--days", "7",
		"--server", server.URL,
		"--json",
	}, "")
	if code != 0 || stderr != "" {
		t.Fatalf("metric read failed: code=%d stderr=%q stdout=%q", code, stderr, stdout)
	}
	var view MetricReadView
	if err := json.Unmarshal([]byte(stdout), &view); err != nil {
		t.Fatalf("invalid json: %v\n%s", err, stdout)
	}
	if view.Count != 2 || len(view.Observations) != 2 {
		t.Fatalf("expected 2 observations in last 7 days, got %+v", view)
	}
	if view.Observations[0].Date != "2026-12-15" || view.Observations[1].Date != "2026-12-17" || view.Observations[1].Value != 136 {
		t.Fatalf("unexpected series order/values: %+v", view.Observations)
	}

	// Unknown metric returns clear error in --json mode
	code, stdout, _ = runTestCLI(t, []string{
		"metric", "read", "--project", "proj_override", "--metric", "nonexistent", "--server", server.URL, "--json",
	}, "")
	if code == 0 || !strings.Contains(stdout, "OKR_METRIC_NOT_FOUND") || !strings.Contains(stdout, "stars") {
		t.Fatalf("expected OKR_METRIC_NOT_FOUND with available metrics, got code=%d stdout=%q", code, stdout)
	}
}

func TestMetricRecordPostsPayloadAndValidatesInputs(t *testing.T) {
	var captured okr.RecordMetricRequest
	calls := 0
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls++
		if r.Method != http.MethodPost || r.URL.Path != "/api/projects/proj_demo/okr/metrics/record" {
			t.Errorf("unexpected request: %s %s", r.Method, r.URL.Path)
			w.WriteHeader(http.StatusNotFound)
			return
		}
		if err := json.NewDecoder(r.Body).Decode(&captured); err != nil {
			t.Fatal(err)
		}
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(map[string]any{
			"data": okr.RecordMetricResult{
				ProjectID: "proj_demo",
				Revision:  6,
				Observation: okr.Observation{
					ID:             "obs_new",
					MetricID:       captured.MetricID,
					Date:           captured.Date,
					Value:          captured.Value,
					Source:         "manual",
					SourceKey:      "manual:" + captured.MetricID,
					EvidencePath:   captured.Evidence,
					EvidenceSHA256: strings.Repeat("a", 64),
					Note:           captured.Note,
				},
				Deduplicated: calls > 1,
			},
		})
	}))
	defer server.Close()

	t.Setenv("ROAMI_PROJECT_ID", "proj_demo")

	// Default date (2026-12-17) + ./evidence normalization + numeric 0 allowed
	code, stdout, stderr := runTestCLI(t, []string{
		"metric", "record",
		"--metric", "posts",
		"--value", "0",
		"--evidence", "./materials/post-log.json",
		"--note", "首日基线",
		"--server", server.URL,
		"--json",
	}, "")
	if code != 0 || stderr != "" {
		t.Fatalf("metric record failed: code=%d stderr=%q stdout=%q", code, stderr, stdout)
	}
	if captured.MetricID != "posts" || captured.Value != 0 || captured.Date != "2026-12-17" || captured.Evidence != "materials/post-log.json" || captured.Note != "首日基线" {
		t.Fatalf("unexpected posted payload: %+v", captured)
	}
	var res okr.RecordMetricResult
	if err := json.Unmarshal([]byte(stdout), &res); err != nil || res.Revision != 6 || res.Deduplicated {
		t.Fatalf("unexpected json output: %q err=%v", stdout, err)
	}

	// Second call renders deduplicated text cleanly
	code, stdout, stderr = runTestCLI(t, []string{
		"metric", "record",
		"--metric", "posts",
		"--value", "0",
		"--date", "2026-12-17",
		"--evidence", "materials/post-log.json",
		"--server", server.URL,
	}, "")
	if code != 0 || stderr != "" || !strings.Contains(stdout, "幂等去重") || !strings.Contains(stdout, "aaaaaaaaaaaa") {
		t.Fatalf("unexpected deduplicated text: code=%d stdout=%q stderr=%q", code, stdout, stderr)
	}

	// Reject invalid local arguments before touching server
	beforeCalls := calls
	for _, badArgs := range [][]string{
		{"metric", "record", "--metric", "posts", "--server", server.URL},
		{"metric", "record", "--value", "10", "--server", server.URL},
		{"metric", "record", "--metric", "posts", "--value", "NaN", "--server", server.URL},
		{"metric", "record", "--metric", "posts", "--value", "10", "--date", "2026-99-99", "--server", server.URL},
		{"metric", "record", "--metric", "posts", "--value", "10", "--evidence", "../secret.txt", "--server", server.URL},
		{"metric", "record", "--metric", "posts", "--value", "10", "--evidence", "/etc/passwd", "--server", server.URL},
	} {
		code, _, _ := runTestCLI(t, badArgs, "")
		if code != 2 {
			t.Errorf("args %v: code=%d, want 2", badArgs, code)
		}
	}
	if calls != beforeCalls {
		t.Fatalf("invalid input reached server (%d -> %d)", beforeCalls, calls)
	}
}

func TestUpdateSyncsRevisionAndHandlesPendingWorkspaceFile(t *testing.T) {
	t.Run("normal PUT injects current confirmed revision", func(t *testing.T) {
		var savedPayload map[string]any
		server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			w.Header().Set("Content-Type", "application/json")
			switch {
			case r.Method == http.MethodGet && r.URL.Path == "/api/projects/proj_demo/okr":
				_ = json.NewEncoder(w).Encode(map[string]any{"data": sampleWorkspace()})
			case r.Method == http.MethodPut && r.URL.Path == "/api/projects/proj_demo/okr":
				if err := json.NewDecoder(r.Body).Decode(&savedPayload); err != nil {
					t.Fatal(err)
				}
				updated := sampleWorkspace()
				updated.Revision = 6
				updated.Objective = "更新后的目标"
				_ = json.NewEncoder(w).Encode(map[string]any{"data": updated})
			default:
				t.Errorf("unexpected request: %s %s", r.Method, r.URL.Path)
				w.WriteHeader(http.StatusNotFound)
			}
		}))
		defer server.Close()

		file := filepath.Join(t.TempDir(), "okr.json")
		if err := os.WriteFile(file, []byte(`{"revision":1,"objective":"更新后的目标","startDate":"2026-11-01","endDate":"2026-12-31","metrics":[],"keyResults":[]}`), 0600); err != nil {
			t.Fatal(err)
		}
		t.Setenv("ROAMI_PROJECT_ID", "proj_demo")

		code, stdout, stderr := runTestCLI(t, []string{"update", "--file", file, "--server", server.URL, "--json"}, "")
		if code != 0 || stderr != "" {
			t.Fatalf("update failed: code=%d stderr=%q stdout=%q", code, stderr, stdout)
		}
		if rev, ok := savedPayload["revision"].(float64); !ok || int64(rev) != 5 {
			t.Fatalf("expected revision=5 injected from GET, got %+v", savedPayload["revision"])
		}
		var view ShowView
		if err := json.Unmarshal([]byte(stdout), &view); err != nil || view.Revision != 6 || view.Objective != "更新后的目标" {
			t.Fatalf("unexpected update json: %q err=%v", stdout, err)
		}
	})

	t.Run("workspace .roami/okr/okr.json falls back to sync on OKR_FILES_PENDING", func(t *testing.T) {
		syncCalled := false
		server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			w.Header().Set("Content-Type", "application/json")
			switch {
			case r.Method == http.MethodGet && r.URL.Path == "/api/projects/proj_demo/okr":
				_ = json.NewEncoder(w).Encode(map[string]any{"data": sampleWorkspace()})
			case r.Method == http.MethodPut && r.URL.Path == "/api/projects/proj_demo/okr":
				w.WriteHeader(http.StatusConflict)
				_, _ = w.Write([]byte(`{"error":"OKR_FILES_PENDING"}`))
			case r.Method == http.MethodPost && r.URL.Path == "/api/projects/proj_demo/okr/sync":
				syncCalled = true
				var body struct {
					Revision int64 `json:"revision"`
				}
				if err := json.NewDecoder(r.Body).Decode(&body); err != nil || body.Revision != 5 {
					t.Errorf("unexpected sync body: %+v err=%v", body, err)
				}
				updated := sampleWorkspace()
				updated.Revision = 6
				_ = json.NewEncoder(w).Encode(map[string]any{"data": updated})
			default:
				t.Errorf("unexpected request: %s %s", r.Method, r.URL.Path)
				w.WriteHeader(http.StatusNotFound)
			}
		}))
		defer server.Close()

		root := t.TempDir()
		okrPath := filepath.Join(root, ".roami", "okr", "okr.json")
		if err := os.MkdirAll(filepath.Dir(okrPath), 0700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(okrPath, []byte(`{"objective":"工作区编辑"}`), 0600); err != nil {
			t.Fatal(err)
		}
		t.Setenv("ROAMI_PROJECT_ID", "proj_demo")

		code, stdout, stderr := runTestCLI(t, []string{"update", "--file", okrPath, "--server", server.URL, "--json"}, "")
		if code != 0 || stderr != "" || !syncCalled {
			t.Fatalf("expected sync fallback success: code=%d syncCalled=%v stderr=%q stdout=%q", code, syncCalled, stderr, stdout)
		}
		var view ShowView
		if err := json.Unmarshal([]byte(stdout), &view); err != nil || !view.Synced || view.Revision != 6 {
			t.Fatalf("unexpected sync response: %q err=%v", stdout, err)
		}
	})
}

func TestMissingProjectIDAndHelpPages(t *testing.T) {
	t.Setenv("ROAMI_PROJECT_ID", "")

	// Missing project ID in JSON mode
	code, stdout, stderr := runTestCLI(t, []string{"show", "--json"}, "")
	if code != 2 || stderr != "" || !strings.Contains(stdout, "MISSING_PROJECT_ID") {
		t.Fatalf("expected MISSING_PROJECT_ID JSON error, got code=%d stdout=%q stderr=%q", code, stdout, stderr)
	}

	// Missing project ID in text mode
	code, stdout, stderr = runTestCLI(t, []string{"metric", "read"}, "")
	if code != 2 || stdout != "" || !strings.Contains(stderr, "ROAMI_PROJECT_ID") {
		t.Fatalf("expected ROAMI_PROJECT_ID hint on stderr, got code=%d stdout=%q stderr=%q", code, stdout, stderr)
	}

	// Help pages
	for _, tc := range []struct {
		args []string
		want string
	}{
		{args: nil, want: "roami okr"},
		{args: []string{"--help"}, want: "metric record"},
		{args: []string{"help", "show"}, want: "roami okr show"},
		{args: []string{"show", "--help"}, want: "--project ID"},
		{args: []string{"metric", "--help"}, want: "roami okr metric"},
		{args: []string{"metric", "read", "--help"}, want: "--days N"},
		{args: []string{"metric", "record", "--help"}, want: "--evidence REL_PATH"},
		{args: []string{"update", "--help"}, want: "--file PATH"},
	} {
		code, stdout, stderr := runTestCLI(t, tc.args, "")
		if code != 0 || stderr != "" || !strings.Contains(stdout, tc.want) {
			t.Errorf("help %v: code=%d want=%q stdout=%q stderr=%q", tc.args, code, tc.want, stdout, stderr)
		}
	}

	// Unknown command returns exit 2
	code, _, stderr = runTestCLI(t, []string{"unknown-sub"}, "")
	if code != 2 || !strings.Contains(stderr, "未知 okr 命令") {
		t.Fatalf("unknown subcommand: code=%d stderr=%q", code, stderr)
	}
}
