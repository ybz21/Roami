package swarm

import (
	"encoding/json"
	"io"
	"net/http"
	"strings"
	"testing"

	"github.com/ybz21/Roami/internal/terminal/tmux"
)

func TestGoalWakeCarriesOnlyExistingGoalIdentity(t *testing.T) {
	rt := fixtureRuntime(t, func(w http.ResponseWriter, r *http.Request) {
		if r.Method != "POST" || r.URL.Path != "/v1/swarms/"+fixtureID+"/goal/wake" {
			t.Fatalf("unexpected scheduled wake %s %s", r.Method, r.URL)
		}
		var body map[string]any
		if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
			t.Fatal(err)
		}
		if len(body) != 3 || body["delegationId"] != "original-goal" || body["key"] != "occurrence-1" || body["dryRun"] != true {
			t.Fatal(body)
		}
		apiReply(w, map[string]any{"state": "prepared", "delivered": false})
	})
	output := commandResult(t, rt, "wake", fixtureID, "--delegation", "original-goal", "--key", "occurrence-1", "--dry-run", "--json")
	if !strings.Contains(output, `"prepared"`) || strings.Contains(output, `"messageId"`) {
		t.Fatal(output)
	}
}

func TestGoalWakeRejectsAgentShellBeforeOpeningClient(t *testing.T) {
	for _, key := range []string{"ROAMI_AGENT_CALLER_ROLE", "ROAMI_AGENT_TURN_ID"} {
		t.Run(key, func(t *testing.T) {
			t.Setenv(key, "worker")
			err := Run(runtime.Runtime{}, []string{"wake", fixtureID}, io.Discard)
			if err == nil || !strings.Contains(err.Error(), "EXTERNAL_TRIGGER_REQUIRED") {
				t.Fatal(err)
			}
		})
	}
}

func TestGoalWakeDoesNotAcceptNewMessageOrIncompleteIdentity(t *testing.T) {
	for _, args := range [][]string{
		{"wake", fixtureID, "--prompt", "publish something new"},
		{"wake", fixtureID, "--project", "project-a"},
	} {
		if err := Run(runtime.Runtime{}, args, io.Discard); err == nil {
			t.Fatal("accepted incomplete identity or new user text", args)
		}
	}
}
