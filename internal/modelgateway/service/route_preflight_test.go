package service

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
)

func TestRoutePreflightCacheNeverSubstitutesForActualAdmission(t *testing.T) {
	var calls atomic.Int64
	var fail atomic.Bool
	upstream := func(w http.ResponseWriter, r *http.Request) {
		calls.Add(1)
		if r.URL.Path != "/v1/responses" || r.Method != "POST" {
			t.Errorf("wrong native protocol: %s %s", r.Method, r.URL.Path)
		}
		if fail.Load() {
			http.Error(w, "private upstream error", http.StatusBadGateway)
			return
		}
		responseFixture(w, r)
	}
	h := aggregateFixture(t, upstream, upstream)
	check := func(model string) []preflightReceipt {
		t.Helper()
		w := httptest.NewRecorder()
		h.ServeHTTP(w, httptest.NewRequest(http.MethodPost, routePreflightPath,
			strings.NewReader(`{"role":"main","executor":"codex","model":"`+model+`"}`)))
		var result struct{ Data []preflightReceipt }
		if w.Code != http.StatusOK || json.Unmarshal(w.Body.Bytes(), &result) != nil ||
			strings.Contains(w.Body.String(), "private upstream error") {
			t.Fatalf("invalid receipt: %d %s", w.Code, w.Body)
		}
		return result.Data
	}
	unconfigured := check("unconfigured")
	if len(unconfigured) != 1 || unconfigured[0].Code != "MODEL_NOT_CONFIGURED" || calls.Load() != 0 {
		t.Fatalf("missing configuration sent a probe: %+v", unconfigured)
	}
	cold := check("coding-main")
	if len(cold) != 3 || cold[0].Status != "ok" || cold[1].Status != "miss" ||
		cold[2].Status != "ok" || cold[2].CallID == "" || calls.Load() != 1 {
		t.Fatalf("cold admission: %+v calls=%d", cold, calls.Load())
	}
	fail.Store(true)
	warm := check("coding-main")
	if len(warm) != 3 || warm[1].Status != "hit" || warm[2].Status != "blocked" || calls.Load() < 2 {
		t.Fatalf("cache masked route failure: %+v calls=%d", warm, calls.Load())
	}
}

func TestRoutePreflightSupportsPiAndOpenCodeChatCompletions(t *testing.T) {
	for _, kind := range []string{"pi", "opencode"} {
		t.Run(kind, func(t *testing.T) {
			var calls atomic.Int64
			upstream := func(w http.ResponseWriter, r *http.Request) {
				calls.Add(1)
				responseFixture(w, r)
			}
			h := aggregateFixture(t, upstream, upstream)
			w := httptest.NewRecorder()
			h.ServeHTTP(w, httptest.NewRequest(http.MethodPost, routePreflightPath,
				strings.NewReader(`{"role":"worker","executor":"`+kind+`","model":"coding-main"}`)))
			var result struct{ Data []preflightReceipt }
			if w.Code != http.StatusOK || json.Unmarshal(w.Body.Bytes(), &result) != nil {
				t.Fatalf("invalid receipt for %s: %d %s", kind, w.Code, w.Body)
			}
			if len(result.Data) != 3 || result.Data[0].Status != "ok" || result.Data[2].Status != "ok" || calls.Load() != 1 {
				t.Fatalf("unexpected preflight for %s: %+v calls=%d", kind, result.Data, calls.Load())
			}
		})
	}
}
