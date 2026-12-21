package agentproviders

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/ybz21/Roami/internal/agent"
)

const (
	maxInjectScriptSize = 256 << 10
	maxInjectLogBytes   = 64 << 10
	injectRunTimeout    = 15 * time.Second
)

type GatewayInjectLastRun struct {
	RunAt      string `json:"runAt,omitempty"`
	Status     string `json:"status,omitempty"`
	Trigger    string `json:"trigger,omitempty"`
	Changed    bool   `json:"changed"`
	DurationMs int64  `json:"durationMs,omitempty"`
	Summary    string `json:"summary,omitempty"`
	Error      string `json:"error,omitempty"`
}

type gatewayInjectEntry struct {
	Enabled      *bool                 `json:"enabled,omitempty"`
	AutoSync     *bool                 `json:"autoSync,omitempty"`
	AutoOnLaunch *bool                 `json:"autoOnLaunch,omitempty"`
	LastRun      *GatewayInjectLastRun `json:"lastRun,omitempty"`
}

type gatewayInjectState struct {
	Kinds map[string]*gatewayInjectEntry `json:"kinds"`
}

type GatewayInjectView struct {
	Kind         string                `json:"kind"`
	Script       string                `json:"script"`
	IsDefault    bool                  `json:"isDefault"`
	Enabled      bool                  `json:"enabled"`
	AutoSync     bool                  `json:"autoSync"`
	AutoOnLaunch bool                  `json:"autoOnLaunch"`
	Revision     string                `json:"revision"`
	TargetPaths  []string              `json:"targetPaths"`
	LastRun      *GatewayInjectLastRun `json:"lastRun,omitempty"`
}

type GatewayInjectUpdate struct {
	Script       *string `json:"script,omitempty"`
	Reset        bool    `json:"reset,omitempty"`
	Enabled      *bool   `json:"enabled,omitempty"`
	AutoSync     *bool   `json:"autoSync,omitempty"`
	AutoOnLaunch *bool   `json:"autoOnLaunch,omitempty"`
}

type GatewayInjectEnv struct {
	Origin          string
	BaseURL         string
	ModelsURL       string
	APIKey          string
	ProviderID      string
	DefaultModel    string
	Protocol        string
	AuthMode        string
	ReasoningEffort string
	OpenCodeMajor   int
	SyncMode        string
}

// GatewayInjectKinds dynamically returns every registered agent kind that exposes
// native settings files and can participate in gateway injection.
func GatewayInjectKinds() []string {
	var kinds []string
	for _, kind := range agent.Kinds() {
		if HasNativeSettings(kind) {
			kinds = append(kinds, kind)
		}
	}
	return kinds
}

// HasGatewayProvider reports whether any configured provider/endpoint in the agent's
// native settings targets the local model gateway (baseOrigin or baseOrigin+"/v1"),
// even when the agent's currently active defaultModel points elsewhere (e.g. Official mode).
func (s *Store) HasGatewayProvider(_ context.Context, kind, baseOrigin string) bool {
	baseOrigin = strings.TrimRight(strings.TrimSpace(baseOrigin), "/")
	if baseOrigin == "" || !HasNativeSettings(kind) {
		return false
	}
	_, docs, err := s.nativeSettingsDocuments(kind)
	if err != nil {
		return false
	}
	matches := func(raw string) bool {
		ep := currentEndpoint(raw)
		return ep != "" && (ep == baseOrigin || ep == baseOrigin+"/v1")
	}
	for _, doc := range docs {
		if !doc.Exists {
			continue
		}
		values, err := doc.values()
		if err != nil || values == nil {
			continue
		}
		switch kind {
		case "claude":
			if matches(textAt(values, "env", "ANTHROPIC_BASE_URL")) {
				return true
			}
		case "codex":
			if providers, ok := values["model_providers"].(map[string]any); ok {
				for id := range providers {
					if matches(textAt(values, "model_providers", id, "base_url")) {
						return true
					}
				}
			}
		case "mcode":
			if providers, ok := values["custom_provider"].(map[string]any); ok {
				for id := range providers {
					if !mcodeProviderDisabled(values, id) && matches(textAt(values, "custom_provider", id, "options", "baseURL")) {
						return true
					}
				}
			}
		case "opencode":
			if providers, ok := values["providers"].(map[string]any); ok {
				for id := range providers {
					if matches(textAt(values, "providers", id, "settings", "baseURL")) {
						return true
					}
				}
			}
			if providers, ok := values["provider"].(map[string]any); ok {
				for id := range providers {
					if matches(textAt(values, "provider", id, "options", "baseURL")) {
						return true
					}
				}
			}
		case "pi":
			if providers, ok := values["providers"].(map[string]any); ok {
				for id := range providers {
					if matches(textAt(values, "providers", id, "baseUrl")) {
						return true
					}
				}
			}
		default:
			if containsGatewayEndpoint(values, matches) {
				return true
			}
		}
	}
	return false
}

func containsGatewayEndpoint(v any, matches func(string) bool) bool {
	switch typed := v.(type) {
	case string:
		return matches(typed)
	case map[string]any:
		for _, child := range typed {
			if containsGatewayEndpoint(child, matches) {
				return true
			}
		}
	case []any:
		for _, child := range typed {
			if containsGatewayEndpoint(child, matches) {
				return true
			}
		}
	}
	return false
}

type GatewayInjectRunRequest struct {
	ScriptOverride string
	DryRun         bool
	Trigger        string
}

type GatewayInjectFileDiff struct {
	Name    string `json:"name"`
	Path    string `json:"path"`
	Format  string `json:"format"`
	Changed bool   `json:"changed"`
	Diff    string `json:"diff"`
}

type GatewayInjectResult struct {
	Kind             string                  `json:"kind"`
	DryRun           bool                    `json:"dryRun"`
	Applied          bool                    `json:"applied"`
	Changed          bool                    `json:"changed"`
	ExitCode         int                     `json:"exitCode"`
	DurationMs       int64                   `json:"durationMs"`
	Stdout           string                  `json:"stdout"`
	Stderr           string                  `json:"stderr"`
	Files            []GatewayInjectFileDiff `json:"files"`
	ErrorCode        string                  `json:"errorCode,omitempty"`
	ErrorDetail      string                  `json:"errorDetail,omitempty"`
	SettingsRevision string                  `json:"settingsRevision,omitempty"`
}

func (s *Store) injectDir() string {
	return filepath.Join(s.dataRoot, "agents", "gateway-inject")
}

func (s *Store) injectStatePath() string {
	return filepath.Join(s.injectDir(), "state.json")
}

func (s *Store) injectScriptPath(kind string) string {
	return filepath.Join(s.injectDir(), kind+".sh")
}

func defaultInjectPolicy(kind string) (enabled, autoSync, autoOnLaunch bool) {
	if kind == "antigravity" {
		return false, false, false
	}
	return true, true, true
}

func (s *Store) loadInjectState() (gatewayInjectState, error) {
	raw, err := os.ReadFile(s.injectStatePath())
	if os.IsNotExist(err) {
		return gatewayInjectState{Kinds: map[string]*gatewayInjectEntry{}}, nil
	}
	if err != nil {
		return gatewayInjectState{}, err
	}
	var st gatewayInjectState
	if err := json.Unmarshal(raw, &st); err != nil {
		return gatewayInjectState{Kinds: map[string]*gatewayInjectEntry{}}, nil
	}
	if st.Kinds == nil {
		st.Kinds = map[string]*gatewayInjectEntry{}
	}
	return st, nil
}

func (s *Store) saveInjectState(st gatewayInjectState) error {
	if st.Kinds == nil {
		st.Kinds = map[string]*gatewayInjectEntry{}
	}
	encoded, err := json.MarshalIndent(st, "", "  ")
	if err != nil {
		return err
	}
	encoded = append(encoded, '\n')
	return writePrivate(s.injectStatePath(), encoded)
}

func (s *Store) readInjectScript(kind string) (script string, isDefault bool, err error) {
	path := s.injectScriptPath(kind)
	if info, lerr := os.Lstat(path); lerr == nil {
		if info.Mode()&os.ModeSymlink != 0 || !info.Mode().IsRegular() {
			return "", false, errConfigPathInvalid
		}
		raw, rerr := os.ReadFile(path)
		if rerr != nil {
			return "", false, rerr
		}
		return string(raw), false, nil
	} else if !os.IsNotExist(lerr) {
		return "", false, lerr
	}
	return DefaultGatewayInjectScript(kind), true, nil
}

func (s *Store) resolveInjectEntry(st gatewayInjectState, kind string) (enabled, autoSync, autoOnLaunch bool, lastRun *GatewayInjectLastRun) {
	enabled, autoSync, autoOnLaunch = defaultInjectPolicy(kind)
	entry := st.Kinds[kind]
	if entry == nil {
		return
	}
	if entry.Enabled != nil {
		enabled = *entry.Enabled
	}
	if entry.AutoSync != nil {
		autoSync = *entry.AutoSync
	}
	if entry.AutoOnLaunch != nil {
		autoOnLaunch = *entry.AutoOnLaunch
	}
	if entry.LastRun != nil {
		copyRun := *entry.LastRun
		lastRun = &copyRun
	}
	return
}

func injectViewRevision(script string, isDefault, enabled, autoSync, autoOnLaunch bool) string {
	sum := sha256.Sum256([]byte(fmt.Sprintf("%t|%t|%t|%t|%s", isDefault, enabled, autoSync, autoOnLaunch, script)))
	return hex.EncodeToString(sum[:12])
}

// GatewayInject returns the gateway injection script configuration for an agent.
func (s *Store) GatewayInject(ctx context.Context, kind string) (GatewayInjectView, error) {
	if !HasNativeSettings(kind) {
		return GatewayInjectView{}, fmt.Errorf("INVALID_AGENT_KIND")
	}
	var view GatewayInjectView
	err := s.locked(func(state *catalog) error {
		st, err := s.loadInjectState()
		if err != nil {
			return err
		}
		script, isDefault, err := s.readInjectScript(kind)
		if err != nil {
			return err
		}
		enabled, autoSync, autoOnLaunch, lastRun := s.resolveInjectEntry(st, kind)
		home, docs, docErr := s.nativeSettingsDocuments(kind)
		targets := []string{}
		if docErr == nil {
			for _, doc := range docs {
				targets = append(targets, displaySettingPath(home, doc.Path))
			}
		}
		view = GatewayInjectView{
			Kind:         kind,
			Script:       script,
			IsDefault:    isDefault,
			Enabled:      enabled,
			AutoSync:     autoSync,
			AutoOnLaunch: autoOnLaunch,
			Revision:     injectViewRevision(script, isDefault, enabled, autoSync, autoOnLaunch),
			TargetPaths:  targets,
			LastRun:      lastRun,
		}
		return nil
	})
	return view, err
}

// SaveGatewayInject saves or resets the custom gateway injection script and auto-trigger flags.
func (s *Store) SaveGatewayInject(ctx context.Context, kind string, update GatewayInjectUpdate) (GatewayInjectView, error) {
	if !HasNativeSettings(kind) {
		return GatewayInjectView{}, fmt.Errorf("INVALID_AGENT_KIND")
	}
	err := s.locked(func(state *catalog) error {
		st, err := s.loadInjectState()
		if err != nil {
			return err
		}
		entry := st.Kinds[kind]
		if entry == nil {
			entry = &gatewayInjectEntry{}
			st.Kinds[kind] = entry
		}
		if update.Reset {
			if err := os.Remove(s.injectScriptPath(kind)); err != nil && !os.IsNotExist(err) {
				return err
			}
		} else if update.Script != nil {
			raw := []byte(*update.Script)
			if len(raw) > maxInjectScriptSize {
				return fmt.Errorf("AGENT_CONFIG_TOO_LARGE")
			}
			if !utf8.Valid(raw) || strings.TrimSpace(*update.Script) == "" {
				return &ConfigValidationError{Detail: "injection script must be non-empty UTF-8 text"}
			}
			if strings.TrimSpace(*update.Script) == strings.TrimSpace(DefaultGatewayInjectScript(kind)) {
				_ = os.Remove(s.injectScriptPath(kind))
			} else {
				if err := writePrivateExecutable(s.injectScriptPath(kind), raw); err != nil {
					return err
				}
			}
		}
		if update.Enabled != nil {
			v := *update.Enabled
			entry.Enabled = &v
		}
		if update.AutoSync != nil {
			v := *update.AutoSync
			entry.AutoSync = &v
		}
		if update.AutoOnLaunch != nil {
			v := *update.AutoOnLaunch
			entry.AutoOnLaunch = &v
		}
		return s.saveInjectState(st)
	})
	if err != nil {
		return GatewayInjectView{}, err
	}
	return s.GatewayInject(ctx, kind)
}

// RunGatewayInject executes the agent's gateway injection script in a private temp stage,
// validates the produced native config(s), and either returns a diff preview (DryRun=true)
// or atomically commits the updated config(s) to disk (DryRun=false).
func (s *Store) RunGatewayInject(ctx context.Context, kind string, env GatewayInjectEnv, req GatewayInjectRunRequest) (GatewayInjectResult, error) {
	if !HasNativeSettings(kind) {
		return GatewayInjectResult{}, fmt.Errorf("INVALID_AGENT_KIND")
	}
	if req.Trigger == "" {
		if req.DryRun {
			req.Trigger = "preview"
		} else {
			req.Trigger = "manual"
		}
	}
	var result GatewayInjectResult
	err := s.locked(func(state *catalog) error {
		if !req.DryRun {
			if err := s.prepareNativeWrite(kind); err != nil {
				return err
			}
		}
		if kind == "mcode" && !req.DryRun {
			_ = s.migrateLegacyMCodeLocked(ctx, state)
		}
		script := req.ScriptOverride
		if strings.TrimSpace(script) == "" {
			var err error
			script, _, err = s.readInjectScript(kind)
			if err != nil {
				return err
			}
		}
		if len(script) > maxInjectScriptSize {
			return fmt.Errorf("AGENT_CONFIG_TOO_LARGE")
		}
		if !utf8.ValidString(script) || strings.TrimSpace(script) == "" {
			return &ConfigValidationError{Detail: "injection script must be non-empty UTF-8 text"}
		}

		home, docs, err := s.nativeSettingsDocuments(kind)
		if err != nil {
			return err
		}
		before := nativeConfig{Documents: docs}

		stageDir, err := os.MkdirTemp("", "roami-gateway-inject-*")
		if err != nil {
			return err
		}
		defer os.RemoveAll(stageDir)
		if err := os.Chmod(stageDir, 0700); err != nil {
			return err
		}

		stagedPaths := make([]string, len(docs))
		for i, doc := range docs {
			stagePath := filepath.Join(stageDir, fmt.Sprintf("%d-%s", i, filepath.Base(doc.Path)))
			stagedPaths[i] = stagePath
			if doc.Exists {
				if err := os.WriteFile(stagePath, doc.Data, 0600); err != nil {
					return err
				}
			}
		}

		scriptFile := filepath.Join(stageDir, "inject-script")
		if err := os.WriteFile(scriptFile, normalizeScriptNewlines(script), 0700); err != nil {
			return err
		}

		execCtx, cancel := context.WithTimeout(ctx, injectRunTimeout)
		defer cancel()
		cmd := exec.CommandContext(execCtx, scriptFile)
		cmd.Dir = stageDir
		cmd.Env = buildInjectEnv(kind, home, docs, stagedPaths, env, req.DryRun)
		var stdoutBuf, stderrBuf boundedBuffer
		stdoutBuf.limit = maxInjectLogBytes
		stderrBuf.limit = maxInjectLogBytes
		cmd.Stdout = &stdoutBuf
		cmd.Stderr = &stderrBuf

		started := time.Now()
		runErr := cmd.Run()
		elapsed := time.Since(started).Milliseconds()

		stdout := redactSecret(stdoutBuf.String(), env.APIKey)
		stderr := redactSecret(stderrBuf.String(), env.APIKey)

		res := GatewayInjectResult{
			Kind:       kind,
			DryRun:     req.DryRun,
			DurationMs: elapsed,
			Stdout:     stdout,
			Stderr:     stderr,
			Files:      []GatewayInjectFileDiff{},
		}

		if runErr != nil {
			exitCode := 1
			var exitErr *exec.ExitError
			if errors.As(runErr, &exitErr) {
				exitCode = exitErr.ExitCode()
			} else if errors.Is(execCtx.Err(), context.DeadlineExceeded) {
				exitCode = 124
				res.ErrorDetail = "script execution timed out"
			} else {
				res.ErrorDetail = runErr.Error()
			}
			res.ExitCode = exitCode
			res.ErrorCode = "GATEWAY_INJECT_FAILED"
			if res.ErrorDetail == "" {
				res.ErrorDetail = firstLine(stderr)
			}
			if res.ErrorDetail == "" {
				res.ErrorDetail = fmt.Sprintf("script exited with code %d", exitCode)
			}
			result = res
			if !req.DryRun {
				s.recordInjectRun(kind, GatewayInjectLastRun{
					RunAt:      time.Now().UTC().Format(time.RFC3339),
					Status:     "error",
					Trigger:    req.Trigger,
					DurationMs: elapsed,
					Error:      res.ErrorDetail,
				})
			}
			return nil
		}

		afterDocs := append([]document{}, docs...)
		anyChanged := false
		for i, doc := range docs {
			nextData, readErr := os.ReadFile(stagedPaths[i])
			existsAfter := readErr == nil
			if readErr != nil && !os.IsNotExist(readErr) {
				return readErr
			}
			changed := existsAfter != doc.Exists || (existsAfter && !bytes.Equal(nextData, doc.Data))
			if changed {
				if err := validateNativeSettingContent(kind, doc, nextData); err != nil {
					res.ErrorCode = "AGENT_CONFIG_INVALID"
					var valErr *ConfigValidationError
					if errors.As(err, &valErr) {
						res.ErrorDetail = fmt.Sprintf("%s: %s", displaySettingPath(home, doc.Path), valErr.Detail)
					} else {
						res.ErrorDetail = err.Error()
					}
					result = res
					if !req.DryRun {
						s.recordInjectRun(kind, GatewayInjectLastRun{
							RunAt:      time.Now().UTC().Format(time.RFC3339),
							Status:     "error",
							Trigger:    req.Trigger,
							DurationMs: elapsed,
							Error:      res.ErrorDetail,
						})
					}
					return nil
				}
				afterDocs[i].Data = nextData
				afterDocs[i].Exists = true
				anyChanged = true
			}
			beforeText := redactSecret(string(doc.Data), env.APIKey)
			afterText := beforeText
			if existsAfter {
				afterText = redactSecret(string(nextData), env.APIKey)
			}
			diffText := ""
			if changed {
				diffText = unifiedDiff(displaySettingPath(home, doc.Path), beforeText, afterText)
			}
			res.Files = append(res.Files, GatewayInjectFileDiff{
				Name:    doc.Name,
				Path:    displaySettingPath(home, doc.Path),
				Format:  settingFormat(kind, doc),
				Changed: changed,
				Diff:    diffText,
			})
		}

		res.Changed = anyChanged
		after := nativeConfig{Documents: afterDocs}
		if !req.DryRun && anyChanged {
			if err := s.commitNative(ctx, state, before, after); err != nil {
				return err
			}
			res.Applied = true
		}
		res.SettingsRevision = after.revision()
		result = res

		if !req.DryRun {
			s.recordInjectRun(kind, GatewayInjectLastRun{
				RunAt:      time.Now().UTC().Format(time.RFC3339),
				Status:     "ok",
				Trigger:    req.Trigger,
				Changed:    anyChanged,
				DurationMs: elapsed,
				Summary:    firstLine(stdout),
			})
		}
		return nil
	})
	return result, err
}

func (s *Store) recordInjectRun(kind string, run GatewayInjectLastRun) {
	st, err := s.loadInjectState()
	if err != nil {
		return
	}
	entry := st.Kinds[kind]
	if entry == nil {
		entry = &gatewayInjectEntry{}
		st.Kinds[kind] = entry
	}
	entry.LastRun = &run
	_ = s.saveInjectState(st)
}

func buildInjectEnv(kind, home string, docs []document, stagedPaths []string, env GatewayInjectEnv, dryRun bool) []string {
	out := append([]string{}, os.Environ()...)
	set := func(k, v string) {
		out = append(out, k+"="+v)
	}
	set("ROAMI_AGENT_KIND", kind)
	set("ROAMI_GATEWAY_ORIGIN", env.Origin)
	set("ROAMI_GATEWAY_BASE_URL", env.BaseURL)
	set("ROAMI_GATEWAY_MODELS_URL", env.ModelsURL)
	set("ROAMI_GATEWAY_API_KEY", env.APIKey)
	set("ROAMI_GATEWAY_PROVIDER_ID", env.ProviderID)
	set("ROAMI_GATEWAY_DEFAULT_MODEL", env.DefaultModel)
	set("ROAMI_GATEWAY_PROTOCOL", env.Protocol)
	set("ROAMI_GATEWAY_AUTH_MODE", env.AuthMode)
	set("ROAMI_GATEWAY_REASONING_EFFORT", env.ReasoningEffort)
	syncMode := env.SyncMode
	if syncMode == "" {
		syncMode = "full"
	}
	set("ROAMI_GATEWAY_SYNC_MODE", syncMode)
	if env.OpenCodeMajor > 0 {
		set("ROAMI_OPENCODE_MAJOR", fmt.Sprintf("%d", env.OpenCodeMajor))
	}
	if dryRun {
		set("ROAMI_INJECT_DRY_RUN", "1")
	} else {
		set("ROAMI_INJECT_DRY_RUN", "0")
	}
	if len(stagedPaths) > 0 {
		set("ROAMI_AGENT_CONFIG_PATH", stagedPaths[0])
		set("ROAMI_AGENT_TARGET_PATH", displaySettingPath(home, docs[0].Path))
	}
	if len(stagedPaths) > 1 {
		set("ROAMI_AGENT_MODELS_PATH", stagedPaths[1])
		set("ROAMI_AGENT_TARGET_MODELS_PATH", displaySettingPath(home, docs[1].Path))
	}
	return out
}

func normalizeScriptNewlines(script string) []byte {
	return []byte(strings.ReplaceAll(script, "\r\n", "\n"))
}

func writePrivateExecutable(path string, data []byte) error {
	if err := os.MkdirAll(filepath.Dir(path), 0700); err != nil {
		return err
	}
	f, err := os.CreateTemp(filepath.Dir(path), ".roami-inject-*")
	if err != nil {
		return err
	}
	temp := f.Name()
	defer os.Remove(temp)
	if err := f.Chmod(0700); err != nil {
		_ = f.Close()
		return err
	}
	if _, err := f.Write(data); err != nil {
		_ = f.Close()
		return err
	}
	if err := f.Sync(); err != nil {
		_ = f.Close()
		return err
	}
	if err := f.Close(); err != nil {
		return err
	}
	return os.Rename(temp, path)
}

type boundedBuffer struct {
	buf       bytes.Buffer
	limit     int
	truncated bool
}

func (b *boundedBuffer) Write(p []byte) (int, error) {
	if b.limit <= 0 {
		return len(p), nil
	}
	rem := b.limit - b.buf.Len()
	if rem > 0 {
		if len(p) <= rem {
			_, _ = b.buf.Write(p)
		} else {
			_, _ = b.buf.Write(p[:rem])
			b.truncated = true
		}
	} else {
		b.truncated = true
	}
	return len(p), nil
}

func (b *boundedBuffer) String() string {
	text := b.buf.String()
	if b.truncated {
		return text + "\n...[truncated]"
	}
	return text
}

func redactSecret(text, secret string) string {
	if secret == "" || text == "" {
		return text
	}
	return strings.ReplaceAll(text, secret, "[REDACTED]")
}

func firstLine(s string) string {
	for _, line := range strings.Split(s, "\n") {
		if trimmed := strings.TrimSpace(line); trimmed != "" {
			if len(trimmed) > 240 {
				return trimmed[:240]
			}
			return trimmed
		}
	}
	return ""
}

// unifiedDiff produces a compact unified diff (3 context lines) between before and after.
func unifiedDiff(label, before, after string) string {
	a := splitLinesKeep(before)
	b := splitLinesKeep(after)
	ops := diffLineOps(a, b)
	type hunk struct {
		startA, countA, startB, countB int
		lines                          []string
	}
	const ctxLines = 3
	changedIdx := []int{}
	for i, op := range ops {
		if op.kind != '=' {
			changedIdx = append(changedIdx, i)
		}
	}
	if len(changedIdx) == 0 {
		return ""
	}
	var out strings.Builder
	fmt.Fprintf(&out, "--- %s\n+++ %s\n", label, label)

	// Group changed op indices into contiguous hunks within 2*ctxLines distance.
	groups := [][2]int{}
	lo := maxInt(0, changedIdx[0]-ctxLines)
	hi := minInt(len(ops)-1, changedIdx[0]+ctxLines)
	for _, idx := range changedIdx[1:] {
		nextLo := maxInt(0, idx-ctxLines)
		nextHi := minInt(len(ops)-1, idx+ctxLines)
		if nextLo <= hi+1 {
			hi = nextHi
		} else {
			groups = append(groups, [2]int{lo, hi})
			lo, hi = nextLo, nextHi
		}
	}
	groups = append(groups, [2]int{lo, hi})

	for _, g := range groups {
		startA, startB := 1, 1
		for i := 0; i < g[0]; i++ {
			if ops[i].kind != '+' {
				startA++
			}
			if ops[i].kind != '-' {
				startB++
			}
		}
		countA, countB := 0, 0
		var body strings.Builder
		for i := g[0]; i <= g[1]; i++ {
			op := ops[i]
			switch op.kind {
			case '=':
				countA++
				countB++
				body.WriteByte(' ')
			case '-':
				countA++
				body.WriteByte('-')
			case '+':
				countB++
				body.WriteByte('+')
			}
			body.WriteString(op.text)
			body.WriteByte('\n')
		}
		fmt.Fprintf(&out, "@@ -%d,%d +%d,%d @@\n", startA, countA, startB, countB)
		out.WriteString(body.String())
	}
	return strings.TrimRight(out.String(), "\n")
}

type diffOp struct {
	kind byte
	text string
}

func splitLinesKeep(s string) []string {
	if s == "" {
		return nil
	}
	s = strings.TrimSuffix(s, "\n")
	return strings.Split(s, "\n")
}

func diffLineOps(a, b []string) []diffOp {
	// Trim common prefix/suffix first to keep DP fast even for large config files.
	prefix := 0
	for prefix < len(a) && prefix < len(b) && a[prefix] == b[prefix] {
		prefix++
	}
	suffix := 0
	for suffix < len(a)-prefix && suffix < len(b)-prefix && a[len(a)-1-suffix] == b[len(b)-1-suffix] {
		suffix++
	}
	midA := a[prefix : len(a)-suffix]
	midB := b[prefix : len(b)-suffix]

	ops := make([]diffOp, 0, len(a)+len(b))
	for i := 0; i < prefix; i++ {
		ops = append(ops, diffOp{kind: '=', text: a[i]})
	}
	if len(midA)*len(midB) <= 250_000 {
		m, n := len(midA), len(midB)
		dp := make([][]int, m+1)
		for i := range dp {
			dp[i] = make([]int, n+1)
		}
		for i := m - 1; i >= 0; i-- {
			for j := n - 1; j >= 0; j-- {
				if midA[i] == midB[j] {
					dp[i][j] = dp[i+1][j+1] + 1
				} else if dp[i+1][j] >= dp[i][j+1] {
					dp[i][j] = dp[i+1][j]
				} else {
					dp[i][j] = dp[i][j+1]
				}
			}
		}
		i, j := 0, 0
		for i < m || j < n {
			if i < m && j < n && midA[i] == midB[j] {
				ops = append(ops, diffOp{kind: '=', text: midA[i]})
				i++
				j++
			} else if i < m && (j == n || dp[i+1][j] >= dp[i][j+1]) {
				ops = append(ops, diffOp{kind: '-', text: midA[i]})
				i++
			} else {
				ops = append(ops, diffOp{kind: '+', text: midB[j]})
				j++
			}
		}
	} else {
		for _, line := range midA {
			ops = append(ops, diffOp{kind: '-', text: line})
		}
		for _, line := range midB {
			ops = append(ops, diffOp{kind: '+', text: line})
		}
	}
	for i := len(a) - suffix; i < len(a); i++ {
		ops = append(ops, diffOp{kind: '=', text: a[i]})
	}
	return ops
}

func minInt(a, b int) int {
	if a < b {
		return a
	}
	return b
}

func maxInt(a, b int) int {
	if a > b {
		return a
	}
	return b
}
