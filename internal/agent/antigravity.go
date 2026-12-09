package agent

import (
	"os"
	"path/filepath"
	"strings"

	"github.com/google/uuid"
)

const (
	AntigravityAPIKeySettings   = `{"modelProvider":"gemini"}`
	antigravityOAuthTokenFile   = "antigravity-oauth-token"
	maxAntigravityOAuthFileSize = 1 << 20
)

// AntigravityUserHomeDir returns the canonical user home directory used by agy.
// agy 1.5.x always anchors its state at <user-home>/.gemini/antigravity-cli.
func AntigravityUserHomeDir() (string, error) {
	home, err := os.UserHomeDir()
	if err != nil || home == "" || !filepath.IsAbs(home) {
		return "", os.ErrNotExist
	}
	resolved, err := filepath.EvalSymlinks(home)
	if err != nil || !filepath.IsAbs(resolved) {
		return "", os.ErrNotExist
	}
	return filepath.Clean(resolved), nil
}

// AntigravityHomeDir returns the canonical Antigravity CLI home directory (<home>/.gemini/antigravity-cli).
func AntigravityHomeDir() string {
	userHome, err := AntigravityUserHomeDir()
	if err != nil {
		return ""
	}
	dir := filepath.Join(userHome, ".gemini", "antigravity-cli")
	if resolved, err := filepath.EvalSymlinks(dir); err == nil && filepath.IsAbs(resolved) {
		return filepath.Clean(resolved)
	}
	return dir
}

// AntigravityHasAPIKey reports whether GEMINI_API_KEY is configured in the environment.
func AntigravityHasAPIKey() bool {
	return strings.TrimSpace(os.Getenv("GEMINI_API_KEY")) != ""
}

// AntigravityHasOAuthToken reports whether a non-empty local OAuth token file is present.
func AntigravityHasOAuthToken() bool {
	home := AntigravityHomeDir()
	if home == "" {
		return false
	}
	path := filepath.Join(home, antigravityOAuthTokenFile)
	info, err := os.Stat(path)
	if err != nil || !info.Mode().IsRegular() || info.Size() == 0 || info.Size() > maxAntigravityOAuthFileSize {
		return false
	}
	data, err := os.ReadFile(path)
	return err == nil && strings.TrimSpace(string(data)) != ""
}

// AntigravityUseAPIKey reports whether managed launches should route through GEMINI_API_KEY
// instead of preserving the user's OAuth login state.
func AntigravityUseAPIKey() bool {
	return AntigravityHasAPIKey()
}

func AntigravityManagedConfigured() bool {
	return AntigravityHasAPIKey() || AntigravityHasOAuthToken()
}

func init() { Register(antigravity{}) }

type antigravity struct{}

func (antigravity) Kind() string             { return "antigravity" }
func (antigravity) DisplayName() string      { return "Antigravity CLI" }
func (antigravity) Bin() string              { return "agy" }
func (antigravity) PinsConversationID() bool { return false }
func (antigravity) PromptFlag() string       { return "--prompt-interactive" }
func (antigravity) OneShotPromptArg() bool   { return true }

func (a antigravity) Descriptor() Descriptor {
	return Descriptor{Command: a.Bin(), Interactive: true, CanInstall: true}
}

func (a antigravity) InteractiveArgs(opt StartOpts) []string {
	return append(AntigravityOptions(opt), a.PromptFlag())
}

func (antigravity) OneShotArgs(opt StartOpts) []string {
	return append(AntigravityOptions(opt), "--print")
}

func AntigravityOptions(opt StartOpts) []string {
	var args []string
	if opt.Model != "" {
		args = append(args, "--model", opt.Model)
	}
	switch opt.Permission {
	case "auto":
		args = append(args, "--mode", "accept-edits")
	case "dangerously-skip-permissions":
		args = append(args, "--dangerously-skip-permissions")
	case "plan":
		args = append(args, "--mode", "plan")
	}
	return args
}

func (antigravity) ResumeCommand(id string) string {
	if !ValidAntigravityConversationID(id) {
		return ""
	}
	return "agy --conversation " + id
}

func (antigravity) DetectConversationID(string) string { return "" }
func (antigravity) ConversationDir(string) string      { return "" }

func ValidAntigravityConversationID(id string) bool {
	parsed, err := uuid.Parse(id)
	return err == nil && parsed.String() == id
}
