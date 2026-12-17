//go:build linux

package sdkapi

import (
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"github.com/ybz21/Roami/internal/sdk"
)

type sandboxSpec struct {
	Owner         sdk.Principal
	DataDir       string
	AgentKind     string
	Workdir       string
	ReadOnly      bool
	Folders       []sdk.FolderMount
	OverlayDir    string
	AgentStateDir string
	Exe           string
	Args          []string
	Env           []string
}

var (
	bwrapOnce   sync.Once
	bwrapBinary string
)

func resolveBwrapBinary() string {
	bwrapOnce.Do(func() {
		bin, err := exec.LookPath("bwrap")
		if err != nil || strings.TrimSpace(bin) == "" {
			return
		}
		ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
		defer cancel()
		cmd := exec.CommandContext(ctx, bin,
			"--ro-bind", "/usr", "/usr",
			"--ro-bind-try", "/bin", "/bin",
			"--ro-bind-try", "/lib", "/lib",
			"--ro-bind-try", "/lib64", "/lib64",
			"/bin/true",
		)
		if cmd.Run() == nil {
			bwrapBinary = bin
		}
	})
	return bwrapBinary
}

func allowsAllRoots(roots []string) bool {
	for _, r := range roots {
		if strings.TrimSpace(r) == "*" {
			return true
		}
	}
	return false
}

// shouldSandboxSDKProcess enables kernel mount-namespace isolation whenever a session
// is constrained by allowedRoots (without "*") or belongs to a named third-party app.
func shouldSandboxSDKProcess(owner sdk.Principal, policy sdk.Policy) bool {
	if len(policy.AllowedRoots) > 0 && !allowsAllRoots(policy.AllowedRoots) {
		return true
	}
	norm := owner.Normalize()
	return norm.AppID != "" && norm.AppID != "default"
}

func buildSanitizedSandboxEnv(overlayEnv []string, tenantHome, exe string) []string {
	merged := make(map[string]string, 24+len(overlayEnv))
	order := make([]string, 0, 24+len(overlayEnv))
	set := func(k, v string) {
		if k == "" {
			return
		}
		if _, exists := merged[k]; !exists {
			order = append(order, k)
		}
		merged[k] = v
	}

	safeHostKeys := []string{
		"PATH", "TERM", "COLORTERM", "LANG", "LC_ALL", "LC_CTYPE", "TZ",
		"SSL_CERT_FILE", "SSL_CERT_DIR", "NO_COLOR",
		"HTTP_PROXY", "HTTPS_PROXY", "NO_PROXY",
		"http_proxy", "https_proxy", "no_proxy",
	}
	for _, k := range safeHostKeys {
		if v, ok := os.LookupEnv(k); ok && v != "" {
			set(k, v)
		}
	}
	if merged["TERM"] == "" {
		set("TERM", "xterm-256color")
	}
	if merged["LANG"] == "" {
		set("LANG", "C.UTF-8")
	}
	if tenantHome != "" {
		set("HOME", tenantHome)
	}
	for _, entry := range overlayEnv {
		if k, v, ok := strings.Cut(entry, "="); ok {
			set(k, v)
		}
	}

	out := make([]string, 0, len(order))
	for _, k := range order {
		out = append(out, k+"="+merged[k])
	}
	return ensureBinaryDirInEnv(out, exe)
}

func pathExists(p string) bool {
	if strings.TrimSpace(p) == "" {
		return false
	}
	_, err := os.Stat(p)
	return err == nil
}

// wrapWithSandbox wraps an SDK agent launch in bubblewrap (bwrap) with an empty root
// filesystem and explicit bind mounts limited to the session's authorized workspace,
// mounted folders, overlay, isolated tenant HOME, and read-only agent runtime binaries.
// Host source trees outside allowedRoots (e.g. sibling repositories, ~/.ssh, ~/.roami)
// are physically invisible to the agent process and all tools/commands it runs.
func wrapWithSandbox(spec sandboxSpec) (string, []string, []string, bool) {
	bwrap := resolveBwrapBinary()
	if bwrap == "" {
		return spec.Exe, spec.Args, spec.Env, false
	}

	tenantHome := spec.Owner.HomeDir(spec.DataDir)
	if tenantHome != "" {
		_ = os.MkdirAll(tenantHome, 0o700)
	}
	cleanEnv := buildSanitizedSandboxEnv(spec.Env, tenantHome, spec.Exe)

	args := []string{
		"--die-with-parent",
		"--unshare-ipc",
		"--ro-bind", "/usr", "/usr",
		"--ro-bind-try", "/bin", "/bin",
		"--ro-bind-try", "/sbin", "/sbin",
		"--ro-bind-try", "/lib", "/lib",
		"--ro-bind-try", "/lib64", "/lib64",
		"--ro-bind-try", "/etc", "/etc",
		"--ro-bind-try", "/opt", "/opt",
		"--dev", "/dev",
		"--proc", "/proc",
		"--tmpfs", "/tmp",
	}

	bound := map[string]bool{}
	bindDir := func(flag, p string) {
		p = filepath.Clean(strings.TrimSpace(p))
		if p == "" || !filepath.IsAbs(p) || bound[p] {
			return
		}
		if !pathExists(p) {
			return
		}
		bound[p] = true
		args = append(args, flag, p, p)
	}

	// Preserve DNS resolution when /etc/resolv.conf symlinks outside /etc
	// (e.g. Ubuntu systemd-resolved's ../run/systemd/resolve/stub-resolv.conf)
	// without exposing the rest of /run.
	if resolvedResolv, err := filepath.EvalSymlinks("/etc/resolv.conf"); err == nil &&
		filepath.IsAbs(resolvedResolv) &&
		resolvedResolv != "/etc/resolv.conf" &&
		!strings.HasPrefix(resolvedResolv, "/etc/") {
		if rawTarget, linkErr := os.Readlink("/etc/resolv.conf"); linkErr == nil {
			rawAbs := rawTarget
			if !filepath.IsAbs(rawAbs) {
				rawAbs = filepath.Clean(filepath.Join("/etc", rawTarget))
			}
			if strings.HasPrefix(rawAbs, "/var/run/") {
				args = append(args, "--symlink", "/run", "/var/run")
			}
		}
		resolvDir := filepath.Dir(resolvedResolv)
		switch resolvDir {
		case "/run/systemd/resolve", "/run/NetworkManager", "/run/resolvconf", "/run/connman":
			bindDir("--ro-bind", resolvDir)
		default:
			bindDir("--ro-bind", resolvedResolv)
		}
	}

	// Authorized workspace & explicitly mounted folders only.
	if spec.ReadOnly {
		bindDir("--ro-bind", spec.Workdir)
	} else {
		bindDir("--bind", spec.Workdir)
	}
	for _, f := range spec.Folders {
		if strings.TrimSpace(f.RealDir) == "" {
			continue
		}
		if strings.EqualFold(f.Access, "rw") && !spec.ReadOnly {
			bindDir("--bind", f.RealDir)
		} else {
			bindDir("--ro-bind", f.RealDir)
		}
	}

	// Session overlay, isolated tenant HOME, and agent state directory.
	bindDir("--bind", spec.OverlayDir)
	bindDir("--bind", tenantHome)
	if spec.AgentStateDir != "" {
		bindDir("--bind", spec.AgentStateDir)
	}

	// Minimal read-only tool runtime mounts under host $HOME (never mounting ~/codes, ~/.ssh, or ~/.roami).
	if hostHome, err := os.UserHomeDir(); err == nil && filepath.IsAbs(hostHome) {
		for _, sub := range []string{
			".local/bin",
			".local/lib",
			".local/share/claude",
			".local/share/opencode",
			".nvm",
			".npm-global",
			".opencode",
			".pi",
		} {
			bindDir("--ro-bind", filepath.Join(hostHome, sub))
		}
		switch normalizeAgentKind(spec.AgentKind) {
		case "claude":
			for _, f := range []string{
				filepath.Join(hostHome, ".claude", ".credentials.json"),
				filepath.Join(hostHome, ".claude", "settings.json"),
				filepath.Join(hostHome, ".claude", ".claude.json"),
				filepath.Join(hostHome, ".claude.json"),
			} {
				bindDir("--ro-bind", f)
			}
		case "codex":
			bindDir("--ro-bind", filepath.Join(hostHome, ".codex", "auth.json"))
		case "mcode":
			mcInstall := filepath.Join(hostHome, ".minimax-code")
			if pathExists(mcInstall) {
				bindDir("--ro-bind", mcInstall)
				// MCode writes PID lock files under .mcode-active; back it with a private writable tmpfs.
				args = append(args, "--tmpfs", filepath.Join(mcInstall, ".mcode-active"))
			}
			// Project the session's isolated overlay mcp.json and skills/ into MINIMAX_DATA_DIR
			// inside the mount namespace so MCode auto-mounts per-session MCP tools and skills
			// without mutating host ~/.minimax or leaking host-global MCPs across sessions.
			if spec.AgentStateDir != "" && spec.OverlayDir != "" {
				overlayMCP := filepath.Join(spec.OverlayDir, "mcp.json")
				if pathExists(overlayMCP) {
					args = append(args, "--ro-bind", overlayMCP, filepath.Join(spec.AgentStateDir, "mcp.json"))
				}
				overlaySkills := filepath.Join(spec.OverlayDir, "skills")
				if pathExists(overlaySkills) {
					args = append(args, "--ro-bind", overlaySkills, filepath.Join(spec.AgentStateDir, "skills"))
				}
			}
		}
	}

	// Ensure the resolved agent binary directory (e.g. custom prefix or test temp dir) is executable read-only.
	if filepath.IsAbs(spec.Exe) {
		exeDir := filepath.Dir(spec.Exe)
		if !strings.HasPrefix(exeDir, "/usr") && !strings.HasPrefix(exeDir, "/bin") && !strings.HasPrefix(exeDir, "/sbin") && !strings.HasPrefix(exeDir, "/opt") {
			bindDir("--ro-bind", exeDir)
		}
	}
	// Allow Roami lifecycle hook executable read-only without exposing surrounding directories.
	if roamiExe, err := os.Executable(); err == nil && filepath.IsAbs(roamiExe) {
		if !strings.HasPrefix(roamiExe, "/usr") && !strings.HasPrefix(roamiExe, "/bin") {
			bindDir("--ro-bind", roamiExe)
		}
	}

	// Clear all inherited host environment variables inside the sandbox and apply the sanitized whitelist.
	args = append(args, "--clearenv")
	for _, entry := range cleanEnv {
		if k, v, ok := strings.Cut(entry, "="); ok && k != "" {
			args = append(args, "--setenv", k, v)
		}
	}
	args = append(args, "--chdir", spec.Workdir, "--", spec.Exe)
	args = append(args, spec.Args...)
	return bwrap, args, cleanEnv, true
}
