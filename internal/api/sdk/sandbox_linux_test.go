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

func TestSDKBwrapSandboxProjectsMCodeOverlayMCPAndSkillsIntoMinimaxDataDir(t *testing.T) {
	if resolveBwrapBinary() == "" {
		t.Skip("bwrap unavailable in test environment")
	}

	base := t.TempDir()
	allowedDir := filepath.Join(base, "ChemMindAI-data")
	dataDir := filepath.Join(base, "roami-data")
	mcodeDataDir := filepath.Join(base, "minimax-profile")
	for _, d := range []string{allowedDir, dataDir, mcodeDataDir} {
		if err := os.MkdirAll(d, 0o700); err != nil {
			t.Fatal(err)
		}
	}
	// Pre-populate a host-level mcp.json to ensure the sandbox shadows it without modifying host data.
	hostMCPPath := filepath.Join(mcodeDataDir, "mcp.json")
	hostMCPBody := `{"mcpServers":{"host-personal":{"type":"http","url":"https://host.invalid/mcp"}}}`
	if err := os.WriteFile(hostMCPPath, []byte(hostMCPBody), 0o600); err != nil {
		t.Fatal(err)
	}

	owner := sdk.Principal{AppID: "chemmind", TenantID: "org-1", UserID: "alice"}
	ov, err := sdk.Materialize(dataDir, sdk.OverlaySpec{
		SessionID: "sdk-mcode-mcp-mount",
		Owner:     owner,
		DataDir:   dataDir,
		Agent:     "mcode",
		Workdir:   allowedDir,
		Skills:    []sdk.SkillInput{{Source: "inline", Name: "chemmind-fired-heater-copilot", SkillMD: "# Copilot\n"}},
		MCPs:      []sdk.MCPServerInput{{Name: "chemmind-frnc", Transport: "streamable_http", URL: "https://chem.example.com/mcp"}},
	}, nil)
	if err != nil {
		t.Fatalf("materialize mcode overlay: %v", err)
	}

	script := `set -e
cat "` + hostMCPPath + `"
echo ""
cat "` + filepath.Join(mcodeDataDir, "skills", "chemmind-fired-heater-copilot", "SKILL.md") + `"
`
	exe, args, env, sandboxed := wrapWithSandbox(sandboxSpec{
		Owner:         owner,
		DataDir:       dataDir,
		AgentKind:     "mcode",
		Workdir:       allowedDir,
		OverlayDir:    ov.OverlayDir,
		AgentStateDir: mcodeDataDir,
		Exe:           "/bin/sh",
		Args:          []string{"-c", script},
		Env:           append(ov.Env, "MINIMAX_DATA_DIR="+mcodeDataDir),
	})
	if !sandboxed {
		t.Fatalf("expected sandboxed=true")
	}
	cmd := exec.Command(exe, args...)
	cmd.Dir = allowedDir
	cmd.Env = env
	out, err := cmd.CombinedOutput()
	if err != nil {
		t.Fatalf("sandboxed mcode command failed: %v\noutput:\n%s", err, string(out))
	}
	text := string(out)
	if !strings.Contains(text, `"chemmind-frnc"`) || !strings.Contains(text, `"type": "http"`) {
		t.Fatalf("expected session overlay mcp.json with type=http projected into MINIMAX_DATA_DIR, got:\n%s", text)
	}
	if strings.Contains(text, "host-personal") {
		t.Fatalf("host-personal MCP leaked into sandbox:\n%s", text)
	}
	if !strings.Contains(text, "# Copilot") {
		t.Fatalf("expected overlay skill projected into MINIMAX_DATA_DIR/skills, got:\n%s", text)
	}
	// Host mcp.json must remain completely untouched.
	afterHost, err := os.ReadFile(hostMCPPath)
	if err != nil || string(afterHost) != hostMCPBody {
		t.Fatalf("expected host mcp.json unchanged, got %q err=%v", string(afterHost), err)
	}
}

func TestSDKBwrapSandboxPreservesResolvConfForDNS(t *testing.T) {
	if resolveBwrapBinary() == "" {
		t.Skip("bwrap unavailable in test environment")
	}
	if _, err := os.Stat("/etc/resolv.conf"); err != nil {
		t.Skip("/etc/resolv.conf unavailable on host")
	}

	base := t.TempDir()
	workdir := filepath.Join(base, "work")
	dataDir := filepath.Join(base, "roami-data")
	overlayDir := filepath.Join(dataDir, "sdk-overlays", "sdk-dns-test")
	for _, d := range []string{workdir, overlayDir} {
		if err := os.MkdirAll(d, 0o700); err != nil {
			t.Fatal(err)
		}
	}

	exe, args, env, sandboxed := wrapWithSandbox(sandboxSpec{
		Owner:      sdk.Principal{AppID: "chemmind", TenantID: "org-1", UserID: "alice"},
		DataDir:    dataDir,
		AgentKind:  "mcode",
		Workdir:    workdir,
		OverlayDir: overlayDir,
		Exe:        "/bin/cat",
		Args:       []string{"/etc/resolv.conf"},
	})
	if !sandboxed {
		t.Fatalf("expected sandboxed=true")
	}
	cmd := exec.Command(exe, args...)
	cmd.Dir = workdir
	cmd.Env = env
	out, err := cmd.CombinedOutput()
	if err != nil {
		t.Fatalf("expected /etc/resolv.conf to be readable inside bwrap sandbox: %v\noutput:\n%s", err, string(out))
	}
	if !strings.Contains(string(out), "nameserver") {
		t.Fatalf("expected nameserver entry in /etc/resolv.conf inside bwrap sandbox, got:\n%s", string(out))
	}
}
