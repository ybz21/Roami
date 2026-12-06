package swarm

import (
	"net/http"
	"strings"
	"testing"
)

func TestRecoverUsesAuthenticatedWebMutationAndReturnsReceipt(t *testing.T) {
	rt := fixtureRuntime(t, func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodPost || r.URL.Path != "/v1/swarms/"+fixtureID+"/recovery/run" ||
			r.Header.Get("X-Roami-Owner") != "" || r.Header.Get(memberCredentialHeader) != "" {
			t.Errorf("unexpected recovery request: %s %s", r.Method, r.URL.Path)
		}
		apiReply(w, map[string]any{"status": "blocked", "fenceToken": "fixture-fence", "steps": []map[string]string{
			{"step": "evidence", "status": "blocked", "code": "SWARM_RECOVERY_EVIDENCE_PENDING"},
		}})
	})
	out := commandResult(t, rt, "recover", fixtureID, "--json")
	if !strings.Contains(out, `"fenceToken":"fixture-fence"`) || !strings.Contains(out, "SWARM_RECOVERY_EVIDENCE_PENDING") {
		t.Fatalf("missing recovery receipt: %s", out)
	}
	help := commandResult(t, rt, "recover", "--help")
	for _, text := range []string{"用法", "roami swarm recover SWARM_ID [--json]", "示例", "Roami Web 登录"} {
		if !strings.Contains(help, text) {
			t.Errorf("missing %q in %s", text, help)
		}
	}
}
