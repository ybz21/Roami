package agent

import (
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/gin-gonic/gin"
	agentinventory "github.com/ybz21/Roami/internal/agent/inventory"
	agentlifecycle "github.com/ybz21/Roami/internal/agent/lifecycle"
	agentproviders "github.com/ybz21/Roami/internal/agent/providers"
)

func TestMCodeVerificationPreparesPrivateProfileBeforeProbe(t *testing.T) {
	root := t.TempDir()
	t.Setenv("HOME", root)
	t.Setenv("MINIMAX_DATA_DIR", "")
	t.Setenv("PATH", root+string(os.PathListSeparator)+os.Getenv("PATH"))
	t.Setenv("MINIMAX_PROFILE", "global")
	binary := filepath.Join(root, "mcode")
	const script = `#!/bin/sh
set -eu
if [ "$1" = --version ]; then echo 0.8.7; exit 0; fi
test -z "$MINIMAX_PROFILE"
for dir in "$MINIMAX_DATA_DIR" "$MINIMAX_DATA_DIR/v2"; do
  test "$(find "$dir" -prune -type d -perm 0700 -print)" = "$dir"
done
touch "$MINIMAX_DATA_DIR/probed"
echo ROAMI_READY
`
	if err := os.WriteFile(binary, []byte(script), 0700); err != nil {
		t.Fatal(err)
	}
	a := &Handler{AgentVerification: NewAgentVerificationStore(root)}
	router := gin.New()
	router.POST("/verify/:kind", a.VerifyProfessionalAgent)
	verify := func() *httptest.ResponseRecorder {
		w := httptest.NewRecorder()
		router.ServeHTTP(w, httptest.NewRequest("POST", "/verify/mcode", nil))
		return w
	}
	if response := verify(); response.Code != 200 || !strings.Contains(response.Body.String(), `"verified":true`) {
		t.Fatalf("verification: %d %s", response.Code, response.Body)
	}
	profile := agentlifecycle.MCodeProfile(root)
	marker := filepath.Join(profile, "probed")
	if err := os.Remove(marker); err != nil {
		t.Fatal(err)
	}
	store := filepath.Join(profile, "v2")
	if err := os.Chmod(store, 0777); err != nil {
		t.Fatal(err)
	}
	if response := verify(); response.Code != 500 || !strings.Contains(response.Body.String(), "AGENT_VERIFICATION_FAILED") {
		t.Fatalf("unsafe profile verification: %d %s", response.Code, response.Body)
	}
	if _, err := os.Stat(marker); !os.IsNotExist(err) {
		t.Fatalf("unsafe profile launched the probe: %v", err)
	}
	if info, err := os.Stat(store); err != nil || info.Mode().Perm() != 0777 {
		t.Fatalf("unsafe profile was changed: %v %v", info, err)
	}
}

func TestAgentVerificationRequiresSuccessfulReplyAndInvalidatesChangedBinary(t *testing.T) {
	root := t.TempDir()
	t.Setenv("HOME", root)
	t.Setenv("CODEX_HOME", filepath.Join(root, "codex-home"))
	t.Setenv("PATH", root+":"+os.Getenv("PATH"))
	binary := filepath.Join(root, "codex")
	workspace := filepath.Join(root, "probe-cwd")
	script := "#!/bin/sh\nif [ \"$1\" = --version ]; then echo codex-test; exit 0; fi\ncat >/dev/null\npwd > '" + workspace + "'\necho ROAMI_READY\n"
	if err := os.WriteFile(binary, []byte(script), 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(os.Getenv("CODEX_HOME"), 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(os.Getenv("CODEX_HOME"), "config.toml"), []byte("model='fixture-alias'\n"), 0600); err != nil {
		t.Fatal(err)
	}
	a := &Handler{AgentVerification: NewAgentVerificationStore(root), AgentProviders: agentproviders.NewStore(root)}
	r := gin.New()
	r.POST("/verify/:kind", a.VerifyProfessionalAgent)
	request := func(kind string) *httptest.ResponseRecorder {
		w := httptest.NewRecorder()
		r.ServeHTTP(w, httptest.NewRequest("POST", "/verify/"+kind, nil))
		return w
	}
	response := request("codex")
	if response.Code != 200 || !strings.Contains(response.Body.String(), `"verified":true`) {
		t.Fatalf("probe: %d %s", response.Code, response.Body.String())
	}
	cwd, _ := os.ReadFile(workspace)
	if !strings.Contains(string(cwd), "roami-agent-verification-") {
		t.Fatal("probe used a project directory", string(cwd))
	}
	if _, err := os.Stat(strings.TrimSpace(string(cwd))); !os.IsNotExist(err) {
		t.Fatal("probe directory leaked")
	}
	info, _ := os.Stat(a.AgentVerification.path("codex"))
	if info.Mode().Perm() != 0600 {
		t.Fatal("evidence is not private")
	}
	rows := []agentinventory.ProfessionalAgent{{Kind: "codex", Installed: true, Binary: binary, Authentication: "required"}}
	a.annotateAgentVerification(t.Context(), rows)
	if !rows[0].Verified {
		t.Fatal("proof not recovered")
	}
	marker := filepath.Join(root, "agents", "model-catalog-revision")
	if err := os.WriteFile(marker, []byte(`{"fixture-alias":"changed-source-with-same-alias"}`), 0600); err != nil {
		t.Fatal(err)
	}
	rows[0].Verified = false
	a.annotateAgentVerification(t.Context(), rows)
	if rows[0].Verified {
		t.Fatal("changed gateway source kept old verification")
	}
	if err := os.Remove(marker); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(binary, []byte(strings.ReplaceAll(script, "echo ROAMI_READY", "echo 'Reply with exactly ROAMI_READY.'")), 0700); err != nil {
		t.Fatal(err)
	}
	rows[0].Verified = false
	a.annotateAgentVerification(t.Context(), rows)
	if rows[0].Verified {
		t.Fatal("changed binary kept old verification")
	}
	response = request("codex")
	if response.Code != 502 {
		t.Fatal("echoing the prompt counted as success", response.Body.String())
	}
	if _, err := os.Stat(a.AgentVerification.path("codex")); !os.IsNotExist(err) {
		t.Fatal("failed verification retained old proof")
	}
	if request("other").Code != 400 {
		t.Fatal("unknown executor accepted")
	}
}

func TestClaudeVerificationTracksCredentialsWithoutStartupCounters(t *testing.T) {
	root := t.TempDir()
	t.Setenv("HOME", root)
	t.Setenv("CLAUDE_CONFIG_DIR", root)
	binary := filepath.Join(root, "claude")
	if err := os.WriteFile(binary, []byte("fixture"), 0700); err != nil {
		t.Fatal(err)
	}
	a := &Handler{}
	row := agentinventory.ProfessionalAgent{Kind: "claude", Installed: true, Binary: binary}
	before, err := a.verificationSignature(t.Context(), row)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(root, ".claude.json"), []byte(`{"numStartups":1}`), 0600); err != nil {
		t.Fatal(err)
	}
	after, _ := a.verificationSignature(t.Context(), row)
	if before != after {
		t.Fatal("startup metadata invalidated the probe")
	}
	if err := os.WriteFile(filepath.Join(root, ".credentials.json"), []byte(`{"token":"changed"}`), 0600); err != nil {
		t.Fatal(err)
	}
	after, _ = a.verificationSignature(t.Context(), row)
	if before == after {
		t.Fatal("custom credential directory was ignored")
	}
}
