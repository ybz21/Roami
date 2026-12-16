package httpapi

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/ybz21/Roami/internal/modelgateway/accounting"
	"github.com/ybz21/Roami/internal/modelgateway/storage"
	metadb "github.com/ybz21/Roami/internal/storage"
)

func openTestLedger(t *testing.T) (*accounting.Ledger, *metadb.DB) {
	t.Helper()
	root := t.TempDir()
	paths, err := metadb.ResolvePaths(root, root)
	if err != nil {
		t.Fatal(err)
	}
	db, err := storage.Open(paths)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = metadb.Discard(db.Path()) })
	l := accounting.New(db, func() time.Time { return time.Date(2026, 12, 16, 12, 0, 0, 0, time.UTC) })
	if err := l.Recover(); err != nil {
		t.Fatal(err)
	}
	return l, db
}

func doAccounting(l *accounting.Ledger, notified *int, method, target, body string) (*httptest.ResponseRecorder, bool) {
	rr := httptest.NewRecorder()
	req := httptest.NewRequest(method, target, strings.NewReader(body))
	handled := ServeAccounting(rr, req, l, func() { *notified++ })
	return rr, handled
}

func TestServeAccountingRouteOwnership(t *testing.T) {
	l, _ := openTestLedger(t)
	notified := 0
	unmatched := []struct {
		method string
		path   string
	}{
		{method: http.MethodPost, path: "/v1/model-gateway/allowance"},
		{method: http.MethodDelete, path: "/v1/model-gateway/settings"},
		{method: http.MethodPost, path: "/v1/model-gateway/usage"},
		{method: http.MethodGet, path: "/v1/model-gateway/calls/call-1"},
		{method: http.MethodGet, path: "/v1/unrelated"},
	}
	for _, tc := range unmatched {
		rr, ok := doAccounting(l, &notified, tc.method, tc.path, "")
		if ok || rr.Body.Len() != 0 {
			t.Errorf("%s %s claimed unexpectedly: handled=%v code=%d body=%q", tc.method, tc.path, ok, rr.Code, rr.Body.String())
		}
	}
	if notified != 0 {
		t.Fatalf("notified = %d, want 0", notified)
	}
}

func TestServeAccountingSettingsScopesAndAllowance(t *testing.T) {
	l, _ := openTestLedger(t)
	notified := 0

	rr, ok := doAccounting(l, &notified, http.MethodGet, "/v1/model-gateway/allowance", "")
	if !ok || rr.Code != http.StatusOK || !strings.Contains(rr.Body.String(), `"data"`) {
		t.Fatalf("GET allowance = %v %d %s", ok, rr.Code, rr.Body.String())
	}

	rr, ok = doAccounting(l, &notified, http.MethodGet, "/v1/model-gateway/settings", "")
	if !ok || rr.Code != http.StatusOK {
		t.Fatalf("GET settings = %v %d %s", ok, rr.Code, rr.Body.String())
	}

	// Full configuration update.
	fullBody := `{"currency":"USD","timezone":"Asia/Shanghai","dailyLimit":25,"pricing":{"default":{"input_per_million":2,"output_per_million":8,"cache_read_per_million":0.5},"models":{}}}`
	rr, ok = doAccounting(l, &notified, http.MethodPut, "/v1/model-gateway/settings", fullBody)
	if !ok || rr.Code != http.StatusOK || notified != 1 {
		t.Fatalf("PUT settings full = %v %d notified=%d body=%s", ok, rr.Code, notified, rr.Body.String())
	}

	// Pricing scope updates pricing while preserving currency/timezone/dailyLimit.
	pricingBody := `{"currency":"EUR","timezone":"UTC","dailyLimit":99,"pricing":{"default":{"input_per_million":5,"output_per_million":15,"cache_read_per_million":1},"models":{}}}`
	rr, ok = doAccounting(l, &notified, http.MethodPut, "/v1/model-gateway/settings?scope=pricing", pricingBody)
	if !ok || rr.Code != http.StatusOK || notified != 2 {
		t.Fatalf("PUT settings pricing = %v %d notified=%d body=%s", ok, rr.Code, notified, rr.Body.String())
	}
	var resp struct {
		Data accounting.Configuration `json:"data"`
	}
	if err := json.Unmarshal(rr.Body.Bytes(), &resp); err != nil {
		t.Fatal(err)
	}
	if resp.Data.Currency != "USD" || resp.Data.Timezone != "Asia/Shanghai" || resp.Data.DailyLimit == nil || *resp.Data.DailyLimit != 25 || resp.Data.Pricing.Default.InputPerMillion != 5 {
		t.Fatalf("pricing scope leaked limit/currency fields: %+v", resp.Data)
	}

	// Limits scope updates limit while preserving pricing.
	limitsBody := `{"currency":"USD","timezone":"Asia/Shanghai","dailyLimit":40,"pricing":{"default":{"input_per_million":99,"output_per_million":99,"cache_read_per_million":99},"models":{}}}`
	rr, ok = doAccounting(l, &notified, http.MethodPut, "/v1/model-gateway/settings?scope=limits", limitsBody)
	if !ok || rr.Code != http.StatusOK || notified != 3 {
		t.Fatalf("PUT settings limits = %v %d notified=%d body=%s", ok, rr.Code, notified, rr.Body.String())
	}
	resp = struct {
		Data accounting.Configuration `json:"data"`
	}{}
	if err := json.Unmarshal(rr.Body.Bytes(), &resp); err != nil {
		t.Fatal(err)
	}
	if resp.Data.DailyLimit == nil || *resp.Data.DailyLimit != 40 || resp.Data.Pricing.Default.InputPerMillion != 5 {
		t.Fatalf("limits scope mutated pricing: %+v", resp.Data)
	}

	// Invalid scope and invalid payloads must reject with 400 and never notify.
	for _, tc := range []struct {
		target string
		body   string
	}{
		{target: "/v1/model-gateway/settings?scope=bad", body: `{}`},
		{target: "/v1/model-gateway/settings", body: `{"unknownField":1}`},
		{target: "/v1/model-gateway/settings", body: `{"currency":"bad"}`},
		{target: "/v1/model-gateway/settings", body: `{"timezone":"Invalid/Zone"}`},
	} {
		rr, ok = doAccounting(l, &notified, http.MethodPut, tc.target, tc.body)
		if !ok || rr.Code != http.StatusBadRequest || rr.Header().Get("X-Roami-Model-Error") != "INVALID_MODEL_PROXY_CONFIG" {
			t.Fatalf("invalid PUT %s = %v %d %s", tc.target, ok, rr.Code, rr.Body.String())
		}
	}
	if notified != 3 {
		t.Fatalf("invalid PUT incremented notify: %d", notified)
	}

	// Changing currency after recording a recent call must fail with 409 MODEL_PROXY_CURRENCY_MISMATCH.
	call, err := l.Admit("worker", "m1", "sess-1", "req-1")
	if err != nil {
		t.Fatal(err)
	}
	if err := l.Settle(call, &accounting.Usage{Input: 100, Output: 50}, 200, "", false); err != nil {
		t.Fatal(err)
	}
	rr, ok = doAccounting(l, &notified, http.MethodPut, "/v1/model-gateway/settings", `{"currency":"EUR","timezone":"Asia/Shanghai"}`)
	if !ok || rr.Code != http.StatusConflict || rr.Header().Get("X-Roami-Model-Error") != "MODEL_PROXY_CURRENCY_MISMATCH" {
		t.Fatalf("currency conflict = %v %d %s", ok, rr.Code, rr.Body.String())
	}
	if notified != 3 {
		t.Fatalf("conflict PUT incremented notify: %d", notified)
	}
}

func TestServeAccountingUsageStandardAndWorkspaceViews(t *testing.T) {
	l, _ := openTestLedger(t)
	notified := 0

	// Standard usage queries.
	for _, target := range []string{
		"/v1/model-gateway/usage",
		"/v1/model-gateway/usage?days=0",
		"/v1/model-gateway/usage?days=90&day=2026-12-16&source=rsi&agentKind=roami&recentState=unknown",
	} {
		rr, ok := doAccounting(l, &notified, http.MethodGet, target, "")
		if !ok || rr.Code != http.StatusOK {
			t.Fatalf("GET %s = %v %d %s", target, ok, rr.Code, rr.Body.String())
		}
	}

	// Workspace usage views.
	for _, target := range []string{
		"/v1/model-gateway/usage?view=overview",
		"/v1/model-gateway/usage?view=audit&day=2026-12-16&hour=12",
	} {
		rr, ok := doAccounting(l, &notified, http.MethodGet, target, "")
		if !ok || rr.Code != http.StatusOK {
			t.Fatalf("GET %s = %v %d %s", target, ok, rr.Code, rr.Body.String())
		}
	}

	errorCases := []struct {
		target   string
		wantCode string
	}{
		{target: "/v1/model-gateway/usage?days=abc", wantCode: "INVALID_MODEL_USAGE_DAY"},
		{target: "/v1/model-gateway/usage?days=-1", wantCode: "INVALID_MODEL_USAGE_DAY"},
		{target: "/v1/model-gateway/usage?days=91", wantCode: "INVALID_MODEL_USAGE_DAY"},
		{target: "/v1/model-gateway/usage?day=2026-12-17", wantCode: "INVALID_MODEL_USAGE_DAY"},
		{target: "/v1/model-gateway/usage?source=bogus", wantCode: "INVALID_MODEL_USAGE_SOURCE"},
		{target: "/v1/model-gateway/usage?agentKind=bogus-agent", wantCode: "INVALID_AGENT_KIND"},
		{target: "/v1/model-gateway/usage?recentState=known", wantCode: "INVALID_MODEL_USAGE_STATE"},
		{target: "/v1/model-gateway/usage?view=bogus", wantCode: "INVALID_MODEL_USAGE_QUERY"},
		{target: "/v1/model-gateway/usage?view=overview&days=91", wantCode: "INVALID_MODEL_USAGE_DAY"},
		{target: "/v1/model-gateway/usage?view=overview&source=bogus", wantCode: "INVALID_MODEL_USAGE_SOURCE"},
		{target: "/v1/model-gateway/usage?view=overview&agentKind=bogus-agent", wantCode: "INVALID_AGENT_KIND"},
		{target: "/v1/model-gateway/usage?view=overview&state=bogus", wantCode: "INVALID_MODEL_USAGE_STATE"},
		{target: "/v1/model-gateway/usage?view=overview&start=not-a-date&end=2026-12-16", wantCode: "INVALID_MODEL_USAGE_DAY"},
	}
	for _, tc := range errorCases {
		rr, ok := doAccounting(l, &notified, http.MethodGet, tc.target, "")
		if !ok || rr.Code != http.StatusBadRequest || rr.Header().Get("X-Roami-Model-Error") != tc.wantCode {
			t.Errorf("GET %s = %v %d code=%q want=%q body=%s", tc.target, ok, rr.Code, rr.Header().Get("X-Roami-Model-Error"), tc.wantCode, rr.Body.String())
		}
	}
}

func TestServeAccountingReconcileCall(t *testing.T) {
	l, _ := openTestLedger(t)
	notified := 0

	// Configure non-zero pricing so settling without usage produces an "unknown" call.
	cfg := accounting.DefaultConfiguration()
	cfg.Pricing.DefaultConfigured = nil
	cfg.Pricing.Default = accounting.ModelPricing{InputPerMillion: 3, OutputPerMillion: 9}
	if err := l.Configure(cfg); err != nil {
		t.Fatal(err)
	}
	call, err := l.Admit("worker", "m1", "sess-1", "req-1")
	if err != nil {
		t.Fatal(err)
	}
	if err := l.Settle(call, nil, 502, "UPSTREAM_DROP", false); err != nil {
		t.Fatal(err)
	}

	// Invalid reconcile inputs -> 400.
	for _, tc := range []struct {
		path string
		body string
	}{
		{path: "/v1/model-gateway/calls/a/b", body: `{"amount":1,"reason":"ok"}`},
		{path: "/v1/model-gateway/calls/" + call.ID, body: `{`},
		{path: "/v1/model-gateway/calls/" + call.ID, body: `{"reason":"missing amount"}`},
		{path: "/v1/model-gateway/calls/" + call.ID, body: `{"amount":-1,"reason":"negative"}`},
		{path: "/v1/model-gateway/calls/" + call.ID, body: `{"amount":1,"reason":"   "}`},
		{path: "/v1/model-gateway/calls/" + call.ID, body: `{"amount":1,"reason":"` + strings.Repeat("r", 501) + `"}`},
	} {
		rr, ok := doAccounting(l, &notified, http.MethodPut, tc.path, tc.body)
		if !ok || rr.Code != http.StatusBadRequest || rr.Header().Get("X-Roami-Model-Error") != "INVALID_MODEL_PROXY_CONFIG" {
			t.Errorf("PUT %s = %v %d %s", tc.path, ok, rr.Code, rr.Body.String())
		}
	}

	// Reconciling an unknown call succeeds with 200.
	rr, ok := doAccounting(l, &notified, http.MethodPut, "/v1/model-gateway/calls/"+call.ID, `{"amount":1.25,"reason":"invoice verified"}`)
	if !ok || rr.Code != http.StatusOK || !strings.Contains(rr.Body.String(), call.ID) {
		t.Fatalf("reconcile valid = %v %d %s", ok, rr.Code, rr.Body.String())
	}

	// Reconciling the same call a second time (now state=known) -> 409 MODEL_GATEWAY_CALL_NOT_UNKNOWN.
	rr, ok = doAccounting(l, &notified, http.MethodPut, "/v1/model-gateway/calls/"+call.ID, `{"amount":1.25,"reason":"duplicate"}`)
	if !ok || rr.Code != http.StatusConflict || rr.Header().Get("X-Roami-Model-Error") != "MODEL_GATEWAY_CALL_NOT_UNKNOWN" {
		t.Fatalf("reconcile already known = %v %d %s", ok, rr.Code, rr.Body.String())
	}
}

func TestServeAccountingStorageFailuresReturn503(t *testing.T) {
	l, db := openTestLedger(t)
	if err := metadb.Discard(db.Path()); err != nil {
		t.Fatal(err)
	}
	notified := 0

	cases := []struct {
		method string
		target string
		body   string
	}{
		{method: http.MethodGet, target: "/v1/model-gateway/allowance"},
		{method: http.MethodGet, target: "/v1/model-gateway/settings"},
		{method: http.MethodPut, target: "/v1/model-gateway/settings", body: `{}`},
		{method: http.MethodGet, target: "/v1/model-gateway/usage"},
		{method: http.MethodGet, target: "/v1/model-gateway/usage?view=overview"},
		{method: http.MethodPut, target: "/v1/model-gateway/calls/call-1", body: `{"amount":1,"reason":"check"}`},
	}
	for _, tc := range cases {
		rr, ok := doAccounting(l, &notified, tc.method, tc.target, tc.body)
		if !ok || rr.Code != http.StatusServiceUnavailable || rr.Header().Get("X-Roami-Model-Error") != "MODEL_GATEWAY_STORAGE_FAILED" {
			t.Errorf("%s %s = %v %d code=%q body=%s", tc.method, tc.target, ok, rr.Code, rr.Header().Get("X-Roami-Model-Error"), rr.Body.String())
		}
	}
	if notified != 0 {
		t.Fatalf("storage failures must not notify: %d", notified)
	}
}
