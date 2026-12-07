package swarm

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"slices"
	"strings"
	"testing"

	"github.com/ybz21/Roami/internal/terminal/tmux"
)

func TestPulseReadsHostSnapshot(t *testing.T) {
	const reply = `{"data":{"state":"stalled","goal":{"nextDueMs":2000},"history":[{"atMs":1000,"outcome":"blocked","reason":"WORKSPACE_BUSY"}],"members":[{"id":"main","state":"healthy"},{"id":"member","name":"Verifier","state":"degraded"}],"approvals":[{"state":"waiting_approval"},{"state":"needs_human"}],"recovery":{"breakerOpen":true,"breakerAttempts":12,"unresolvedCount":2,"blocked":true,"lastAttempt":{"status":"blocked","step":"evidence","code":"SWARM_RECOVERY_EVIDENCE_PENDING"}}}}`
	rt := fixtureRuntime(t, func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodGet || r.URL.Path != "/v1/swarms/"+fixtureID+"/pulse" {
			t.Errorf("unexpected pulse request: %s %s", r.Method, r.URL.Path)
		}
		_, _ = io.WriteString(w, reply)
	})
	human := commandResult(t, rt, "pulse", fixtureID)
	for _, expected := range []string{"团队脉搏 stalled", "最近一拍", "blocked WORKSPACE_BUSY", "下一拍", "Main  healthy", "Verifier  degraded", "待批准 1", "需人工核对的审批 1", "熔断 open", "未决对账 2", "恢复已阻断", "evidence blocked SWARM_RECOVERY_EVIDENCE_PENDING"} {
		if !strings.Contains(human, expected) {
			t.Errorf("missing %q in %s", expected, human)
		}
	}
	raw := strings.TrimSpace(commandResult(t, rt, "pulse", fixtureID, "--json"))
	if !json.Valid([]byte(raw)) || raw != reply {
		t.Fatalf("expected unprojected JSON response, got %s", raw)
	}
}

func TestPulseReusesRuntimeErrorsAndValidatesTeam(t *testing.T) {
	called := false
	rt := fixtureRuntime(t, func(w http.ResponseWriter, _ *http.Request) {
		called = true
		w.WriteHeader(http.StatusNotFound)
		_, _ = io.WriteString(w, `{"error":{"code":"SWARM_NOT_FOUND"}}`)
	})
	err := runCommand(context.Background(), rt, []string{"pulse", "broken-team"}, io.Discard, strings.NewReader(""))
	if err == nil || called {
		t.Fatalf("invalid ID reached runtime or returned no error: %v", err)
	}
	err = runCommand(context.Background(), rt, []string{"pulse", fixtureID, "--json"}, io.Discard, strings.NewReader(""))
	var rejected *runtimeError
	if !errors.As(err, &rejected) || rejected.code != "SWARM_NOT_FOUND" || rejected.status != http.StatusNotFound {
		t.Fatalf("unexpected error: %v", err)
	}
}

func TestPulseHelpUsesNativeStructure(t *testing.T) {
	rt := runtime.Runtime{}
	for _, args := range [][]string{{"pulse", "--help"}, {"pulse", "-h"}, {"pulse", "help"}, {"help", "pulse"}} {
		help := commandResult(t, rt, args...)
		for _, heading := range []string{"用法", "通用选项", "示例"} {
			if !slices.Contains(strings.Split(help, "\n"), heading) {
				t.Errorf("missing heading %q: %s", heading, help)
			}
		}
		if !strings.Contains(help, "roami swarm pulse SWARM_ID [--json]") {
			t.Errorf("missing usage: %s", help)
		}
	}
}
