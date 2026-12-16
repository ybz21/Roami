package httpapi

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func TestWriteJSONAndRejectContract(t *testing.T) {
	rr := httptest.NewRecorder()
	WriteJSON(rr, http.StatusCreated, map[string]string{"ok": "yes"})
	if rr.Code != http.StatusCreated {
		t.Fatalf("status = %d, want 201", rr.Code)
	}
	if got := rr.Header().Get("Content-Type"); got != "application/json" {
		t.Fatalf("Content-Type = %q, want application/json", got)
	}
	if got := rr.Header().Get("Cache-Control"); got != "no-store" {
		t.Fatalf("Cache-Control = %q, want no-store", got)
	}
	var payload map[string]string
	if err := json.Unmarshal(rr.Body.Bytes(), &payload); err != nil || payload["ok"] != "yes" {
		t.Fatalf("body = %q, err=%v", rr.Body.String(), err)
	}

	rr = httptest.NewRecorder()
	Reject(rr, http.StatusUnprocessableEntity, "BAD_REQUEST")
	if rr.Code != http.StatusUnprocessableEntity {
		t.Fatalf("Reject status = %d, want 422", rr.Code)
	}
	if got := rr.Header().Get("X-Roami-Model-Error"); got != "BAD_REQUEST" {
		t.Fatalf("X-Roami-Model-Error = %q, want BAD_REQUEST", got)
	}
	if got := rr.Header().Get("Content-Type"); got != "application/json" {
		t.Fatalf("Reject Content-Type = %q", got)
	}
	if got := rr.Header().Get("Cache-Control"); got != "no-store" {
		t.Fatalf("Reject Cache-Control = %q", got)
	}
	var errPayload struct {
		Error struct {
			Code string `json:"code"`
		} `json:"error"`
	}
	if err := json.Unmarshal(rr.Body.Bytes(), &errPayload); err != nil || errPayload.Error.Code != "BAD_REQUEST" {
		t.Fatalf("Reject body = %q, err=%v", rr.Body.String(), err)
	}
}

func TestDecodeJSONStrictnessAndSizeLimit(t *testing.T) {
	type sample struct {
		Known int `json:"known"`
	}

	req := httptest.NewRequest(http.MethodPost, "/", strings.NewReader("{\"known\":42}\n"))
	var got sample
	if err := DecodeJSON(httptest.NewRecorder(), req, &got); err != nil || got.Known != 42 {
		t.Fatalf("valid DecodeJSON = %+v, err=%v", got, err)
	}

	rejectCases := []struct {
		name string
		body string
		want string
	}{
		{name: "empty body", body: ""},
		{name: "malformed json", body: `{`},
		{name: "unknown field", body: `{"unknown":1}`},
		{name: "trailing json object", body: `{"known":1} {}`, want: "trailing JSON"},
		{name: "trailing json scalar", body: `{"known":1} 2`, want: "trailing JSON"},
		{name: "oversized body", body: strings.Repeat(" ", 65<<10) + `{"known":1}`},
	}
	for _, tc := range rejectCases {
		t.Run(tc.name, func(t *testing.T) {
			req := httptest.NewRequest(http.MethodPost, "/", strings.NewReader(tc.body))
			var v sample
			err := DecodeJSON(httptest.NewRecorder(), req, &v)
			if err == nil {
				t.Fatalf("DecodeJSON accepted %s", tc.name)
			}
			if tc.want != "" && err.Error() != tc.want {
				t.Fatalf("err = %q, want %q", err.Error(), tc.want)
			}
		})
	}
}

func TestUpgradeAndClaudeRouteContracts(t *testing.T) {
	if UpgradePath != "/internal/installation/quiesce" {
		t.Fatalf("UpgradePath = %q", UpgradePath)
	}
	if ClaudeFreeOnlyPath != "/claude/free-only" {
		t.Fatalf("ClaudeFreeOnlyPath = %q", ClaudeFreeOnlyPath)
	}

	withLease, err := json.Marshal(UpgradeRequest{Action: "prepare", Lease: "lease-1"})
	if err != nil || string(withLease) != `{"action":"prepare","lease":"lease-1"}` {
		t.Fatalf("UpgradeRequest with lease = %s, err=%v", withLease, err)
	}
	withoutLease, err := json.Marshal(UpgradeRequest{Action: "status"})
	if err != nil || string(withoutLease) != `{"action":"status"}` {
		t.Fatalf("UpgradeRequest without lease = %s, err=%v", withoutLease, err)
	}

	var state UpgradeState
	if err := json.Unmarshal([]byte(`{"active":3}`), &state); err != nil || state.Active != 3 {
		t.Fatalf("UpgradeState = %+v, err=%v", state, err)
	}
}
