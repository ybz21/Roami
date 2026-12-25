package agent

import (
	"database/sql"
	"net/url"
	"os"
	"path/filepath"
	"regexp"
	"strings"

	_ "modernc.org/sqlite"
)

func init() {
	Register(opencode{
		BaseAgent: NewBase("opencode", "OpenCode", "opencode", Capabilities{
			DriverMode:  DriverModeTerm,
			Interactive: true,
			Managed:     true,
			PinsConvID:  false,
			Transcript:  true,
			Models:      true,
			AllowImages: true,
			CanInstall:  true,
		}),
	})
}

// OpenCode v2 generates prefixed alphanumeric session IDs (e.g. ses_e5a376a2cffeCG8oWNy2SX8DdI).
var openCodeConversationIDPattern = regexp.MustCompile(`^ses_[A-Za-z0-9_-]{1,124}$`)

type opencode struct{ BaseAgent }

func (opencode) OneShotPromptArg() bool { return true }

// Root `opencode` rejects `--model` on CLI (passed via OPENCODE_CONFIG_CONTENT) and takes `--prompt` via PromptFlag.
func (opencode) InteractiveArgs(opt StartOpts) []string {
	return openCodePermissionArgs(opt.Permission)
}
func (opencode) OneShotArgs(opt StartOpts) []string {
	args := []string{"run"}
	if opt.Model != "" {
		args = append(args, "--model", opt.Model)
	}
	return append(args, openCodePermissionArgs(opt.Permission)...)
}

func openCodePermissionArgs(permission string) []string {
	if permission == "auto" || permission == "dangerously-skip-permissions" {
		return []string{"--auto"}
	}
	return nil
}

// ValidOpenCodeConversationID enforces OpenCode's ses_... identifier format against traversal and injection.
func ValidOpenCodeConversationID(id string) bool {
	return openCodeConversationIDPattern.MatchString(id)
}

// OpenCodeDBPath resolves OpenCode v2's local SQLite store under XDG_DATA_HOME or ~/.local/share.
func OpenCodeDBPath() string {
	if xdg := strings.TrimSpace(os.Getenv("XDG_DATA_HOME")); xdg != "" {
		return filepath.Join(xdg, "opencode", "opencode.db")
	}
	home, err := os.UserHomeDir()
	if err != nil || home == "" {
		return ""
	}
	return filepath.Join(home, ".local", "share", "opencode", "opencode.db")
}

func (c opencode) ResumeCommand(id string) string {
	if !ValidOpenCodeConversationID(id) {
		return ""
	}
	return c.Bin() + " --session " + id
}

func openCodeReadOnlyDB() (*sql.DB, error) {
	path := OpenCodeDBPath()
	if path == "" {
		return nil, os.ErrNotExist
	}
	info, err := os.Stat(path)
	if err != nil || !info.Mode().IsRegular() {
		return nil, os.ErrNotExist
	}
	u := url.URL{Scheme: "file", Path: path, RawQuery: "mode=ro&_pragma=busy_timeout(2000)&_pragma=query_only(ON)"}
	return sql.Open("sqlite", u.String())
}

func (opencode) DetectConversationID(cwd string) string {
	cwd = strings.TrimSpace(cwd)
	if cwd == "" {
		return ""
	}
	db, err := openCodeReadOnlyDB()
	if err != nil {
		return ""
	}
	defer db.Close()

	clean := filepath.Clean(cwd)
	canonical := clean
	if resolved, err := filepath.EvalSymlinks(clean); err == nil && resolved != "" {
		canonical = filepath.Clean(resolved)
	}
	var id string
	err = db.QueryRow(
		`SELECT id FROM session_v2 WHERE (directory = ? OR directory = ?) AND parent_id IS NULL ORDER BY time_updated DESC LIMIT 1`,
		canonical, clean,
	).Scan(&id)
	if err != nil || !ValidOpenCodeConversationID(id) {
		return ""
	}
	return id
}

func (opencode) ConversationDir(id string) string {
	if !ValidOpenCodeConversationID(id) {
		return ""
	}
	db, err := openCodeReadOnlyDB()
	if err != nil {
		return ""
	}
	defer db.Close()

	var dir string
	if err := db.QueryRow(`SELECT directory FROM session_v2 WHERE id = ? LIMIT 1`, id).Scan(&dir); err != nil {
		return ""
	}
	return strings.TrimSpace(dir)
}

func (opencode) InstallPackage() Package { return Package{Name: "@opencode/cli"} }
func (opencode) ModelConfiguration()     {}

func (opencode) PromptFlag() string { return "--prompt" }
