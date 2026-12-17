//go:build linux

package sdkapi

import (
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/ybz21/Roami/internal/sdk"
)

func TestSDKBwrapSandboxBlocksHostSiblingSourceAndEnvSecrets(t *testing.T) {
	if resolveBwrapBinary() == "" {
		t.Skip("bwrap unavailable in test environment")
	}

	base := t.TempDir()
	allowedDir := filepath.Join(base, "ChemMindAI-data")
	forbiddenDir := filepath.Join(base, "ChemMindAI")
	dataDir := filepath.Join(base, "roami-data")
	overlayDir := filepath.Join(dataDir, "sdk-overlays", "sdk-sandbox-test")
	for _, d := range []string{allowedDir, forbiddenDir, overlayDir} {
		if err := os.MkdirAll(d, 0o700); err != nil {
			t.Fatal(err)
		}
	}
	if err := os.WriteFile(filepath.Join(allowedDir, "input.txt"), []byte("ALLOWED_DATA"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(forbiddenDir, "SKILL.md"), []byte("SECRET_PRIVATE_IP"), 0o600); err != nil {
		t.Fatal(err)
	}

	t.Setenv("ROAMI_SDK_API_KEY", "rsk_secret_must_not_leak")
	owner := sdk.Principal{AppID: "chemmind", TenantID: "org-1", UserID: "alice"}

	script := `set -e
cat "` + filepath.Join(allowedDir, "input.txt") + `"
echo ""
echo "WRITTEN_OK" > "` + filepath.Join(allowedDir, "out.txt") + `"
if [ -e "` + filepath.Join(forbiddenDir, "SKILL.md") + `" ]; then
  echo "LEAKED_FORBIDDEN_FILE"
  exit 2
else
  echo "FORBIDDEN_HIDDEN_OK"
fi
if [ -n "${ROAMI_SDK_API_KEY:-}" ]; then
  echo "LEAKED_ENV_SECRET"
  exit 3
else
  echo "ENV_STRIPPED_OK"
fi
`
	exe, args, env, sandboxed := wrapWithSandbox(sandboxSpec{
		Owner:      owner,
		DataDir:    dataDir,
		AgentKind:  "claude",
		Workdir:    allowedDir,
		OverlayDir: overlayDir,
		Exe:        "/bin/sh",
		Args:       []string{"-c", script},
		Env:        []string{"ROAMI_TEST_MARKER=present"},
	})
	if !sandboxed {
		t.Fatalf("expected sandboxed=true when bwrap is available")
	}
	cmd := exec.Command(exe, args...)
	cmd.Dir = allowedDir
	cmd.Env = env
	out, err := cmd.CombinedOutput()
	if err != nil {
		t.Fatalf("sandboxed command failed: %v\noutput:\n%s", err, string(out))
	}
	text := string(out)
	for _, want := range []string{"ALLOWED_DATA", "FORBIDDEN_HIDDEN_OK", "ENV_STRIPPED_OK"} {
		if !strings.Contains(text, want) {
			t.Fatalf("expected %q in sandbox output, got:\n%s", want, text)
		}
	}
	written, err := os.ReadFile(filepath.Join(allowedDir, "out.txt"))
	if err != nil || strings.TrimSpace(string(written)) != "WRITTEN_OK" {
		t.Fatalf("expected write inside allowedDir to persist, got %q err=%v", string(written), err)
	}
}
