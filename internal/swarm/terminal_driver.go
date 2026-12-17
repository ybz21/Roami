package swarm

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"sync"
	"time"

	"github.com/ybz21/Roami/internal/agent"
	"github.com/ybz21/Roami/internal/cli/spawn"
	sessionbackend "github.com/ybz21/Roami/internal/session/backend"
)

const (
	DefaultIdleSilenceThreshold = 12 * time.Second
	DefaultMaxSubprocessSilence = 60 * time.Second
	DefaultPostSendGrace        = 5 * time.Second
	DefaultLaunchPermission     = "dangerously-skip-permissions"
)

var (
	_ RuntimeDriver = (*TerminalDriver)(nil)

	supportedExecutors = []string{
		"claude",
		"codex",
		"mcode",
		"opencode",
		"pi",
		"antigravity",
		"native",
	}

	sessionIDSanitizer = regexp.MustCompile(`[^A-Za-z0-9_-]+`)
	shellWordSafe      = regexp.MustCompile(`^[A-Za-z0-9_./:+,=@%-]+$`)
)

// SupportedExecutors returns the ordered list of framework kinds accepted by TerminalDriver.
func SupportedExecutors() []string {
	out := make([]string, len(supportedExecutors))
	copy(out, supportedExecutors)
	return out
}

// SupportedExecutor reports whether kind is one of the 7 supported Swarm frameworks.
func SupportedExecutor(kind string) bool {
	k := strings.ToLower(strings.TrimSpace(kind))
	for _, supported := range supportedExecutors {
		if k == supported {
			return true
		}
	}
	return false
}

// TerminalDriverConfig configures TerminalDriver behavior and dependencies.
type TerminalDriverConfig struct {
	Backend              sessionbackend.SessionBackend
	Gateway              GatewaySyncer
	NativeDriver         RuntimeDriver
	IdleSilenceThreshold time.Duration
	MaxSubprocessSilence time.Duration
	PostSendGrace        time.Duration
	SwarmSock            string
	APIBaseURL           string
	Permission           string
	PromptDir            string
	Now                  func() time.Time
}

// TerminalDriver implements RuntimeDriver directly against roami-term (SessionBackend).
// It keeps zero directory write locks and never reads provider-private databases or logs.
type TerminalDriver struct {
	backend              sessionbackend.SessionBackend
	gateway              GatewaySyncer
	nativeDriver         RuntimeDriver
	idleSilenceThreshold time.Duration
	maxSubprocessSilence time.Duration
	postSendGrace        time.Duration
	swarmSock            string
	apiBaseURL           string
	permission           string
	promptDir            string
	now                  func() time.Time

	mu              sync.Mutex
	lastSendAt      map[string]time.Time
	firstObservedAt map[string]time.Time
	promptFiles     map[string]string
	nativeSessions  map[string]bool
}

// NewTerminalDriver constructs a TerminalDriver with safe production defaults.
func NewTerminalDriver(cfg TerminalDriverConfig) *TerminalDriver {
	idle := cfg.IdleSilenceThreshold
	if idle <= 0 {
		idle = DefaultIdleSilenceThreshold
	}
	maxSubproc := cfg.MaxSubprocessSilence
	if maxSubproc <= 0 {
		maxSubproc = DefaultMaxSubprocessSilence
	}
	if maxSubproc < idle {
		maxSubproc = idle
	}
	grace := cfg.PostSendGrace
	if grace <= 0 {
		grace = DefaultPostSendGrace
	}
	perm := strings.TrimSpace(cfg.Permission)
	if perm == "" {
		perm = DefaultLaunchPermission
	}
	promptDir := strings.TrimSpace(cfg.PromptDir)
	if promptDir == "" {
		promptDir = filepath.Join(os.TempDir(), "roami-swarm-prompts")
	}
	clock := cfg.Now
	if clock == nil {
		clock = time.Now
	}
	return &TerminalDriver{
		backend:              cfg.Backend,
		gateway:              cfg.Gateway,
		nativeDriver:         cfg.NativeDriver,
		idleSilenceThreshold: idle,
		maxSubprocessSilence: maxSubproc,
		postSendGrace:        grace,
		swarmSock:            strings.TrimSpace(cfg.SwarmSock),
		apiBaseURL:           strings.TrimSpace(cfg.APIBaseURL),
		permission:           perm,
		promptDir:            promptDir,
		now:                  clock,
		lastSendAt:           make(map[string]time.Time),
		firstObservedAt:      make(map[string]time.Time),
		promptFiles:          make(map[string]string),
		nativeSessions:       make(map[string]bool),
	}
}

// Launch syncs gateway config, writes a minimal bootstrap prompt file, builds the interactive
// CLI command, injects Swarm identity env vars, and starts an isolated roami-term PTY session.
func (d *TerminalDriver) Launch(ctx context.Context, req LaunchRequest) (string, error) {
	executor := strings.ToLower(strings.TrimSpace(req.Member.Executor))
	if !SupportedExecutor(executor) {
		return "", fmt.Errorf("%w: unsupported executor %q", ErrInvalid, req.Member.Executor)
	}
	swarmID := strings.TrimSpace(req.SwarmID)
	if swarmID == "" {
		return "", fmt.Errorf("%w: swarm id is required", ErrInvalid)
	}
	memberID := strings.TrimSpace(req.Member.ID)
	if memberID == "" {
		return "", fmt.Errorf("%w: member id is required", ErrInvalid)
	}
	projectDir := strings.TrimSpace(req.ProjectDir)
	if projectDir == "" {
		return "", fmt.Errorf("%w: project dir is required", ErrInvalid)
	}

	bootstrap := strings.TrimSpace(req.BootstrapText)
	if bootstrap == "" {
		bootstrap = BuildBootstrapPrompt(req)
	}

	resolvedModel, err := d.syncGateway(ctx, executor, strings.TrimSpace(req.Member.Model))
	if err != nil {
		return "", fmt.Errorf("%w: gateway sync failed: %v", ErrLaunchFailed, err)
	}

	if executor == "native" {
		if d.nativeDriver == nil {
			return "", fmt.Errorf("%w: native executor requires an injected native driver", ErrLaunchFailed)
		}
		nativeReq := req
		nativeReq.Member.Executor = executor
		nativeReq.Member.Model = resolvedModel
		nativeReq.BootstrapText = bootstrap
		sid, launchErr := d.nativeDriver.Launch(ctx, nativeReq)
		if launchErr != nil {
			return "", fmt.Errorf("%w: %v", ErrLaunchFailed, launchErr)
		}
		d.mu.Lock()
		d.nativeSessions[sid] = true
		d.mu.Unlock()
		return sid, nil
	}

	if d.backend == nil {
		return "", fmt.Errorf("%w: session backend is nil", ErrLaunchFailed)
	}

	promptFile, err := d.writePromptFile(swarmID, memberID, bootstrap)
	if err != nil {
		return "", fmt.Errorf("%w: write bootstrap prompt: %v", ErrLaunchFailed, err)
	}

	ac := spawn.AgentConfig{
		Kind:        executor,
		Interactive: true,
		Permission:  d.permission,
		Model:       resolvedModel,
		Workdir:     projectDir,
	}
	applyResolvedBinary(&ac)

	launchCmd := buildInteractiveLaunchCommand(ac, promptFile)
	if launchCmd == "" {
		_ = os.Remove(promptFile)
		return "", fmt.Errorf("%w: could not build interactive command for executor %q", ErrLaunchFailed, executor)
	}

	env := []string{
		"ROAMI_SWARM_ID=" + swarmID,
		"ROAMI_MEMBER_ID=" + memberID,
		"ROAMI_PROJECT_ID=" + strings.TrimSpace(req.ProjectID),
		"ROAMI_SWARM_SOCK=" + d.swarmSock,
	}
	if d.apiBaseURL != "" {
		env = append(env, "ROAMI_SWARM_API="+d.apiBaseURL)
	}

	sessionID := newSwarmSessionID(swarmID, memberID)
	spec := sessionbackend.CreateSpec{
		SessionID: sessionID,
		Label:     buildSessionLabel(req.SwarmName, req.Member.Name, memberID),
		Dir:       projectDir,
		Exe:       "/bin/sh",
		Args:      []string{"-c", launchCmd},
		Env:       env,
		Cols:      220,
		Rows:      50,
	}
	ref, err := d.backend.Create(ctx, spec)
	if err != nil {
		_ = os.Remove(promptFile)
		return "", fmt.Errorf("%w: create terminal session: %v", ErrLaunchFailed, err)
	}
	actualID := strings.TrimSpace(ref.SessionID)
	if actualID == "" {
		actualID = sessionID
	}

	d.mu.Lock()
	d.promptFiles[actualID] = promptFile
	d.mu.Unlock()
	return actualID, nil
}

// SendText delivers text safely via bracketed paste + submit enter and records a post-send
// grace timestamp to protect against idle-detection races while the agent ingests input.
func (d *TerminalDriver) SendText(ctx context.Context, sessionID, requestID, text string) error {
	sessionID = strings.TrimSpace(sessionID)
	if sessionID == "" {
		return fmt.Errorf("%w: session id is required", ErrInvalid)
	}
	if d.isNativeSession(sessionID) && d.nativeDriver != nil {
		return d.nativeDriver.SendText(ctx, sessionID, requestID, text)
	}
	if d.backend == nil {
		return fmt.Errorf("%w: session backend is nil", ErrInvalid)
	}
	requestID = strings.TrimSpace(requestID)
	if requestID == "" {
		requestID = "swarm-send-" + randomHex(8)
	}
	_, err := d.backend.Submit(ctx, sessionbackend.Target{SessionID: sessionID}, sessionbackend.SubmitReq{
		RequestID:      requestID,
		Payload:        text,
		SubmitEnter:    true,
		BracketedPaste: true,
	})
	if err != nil {
		return err
	}
	d.mu.Lock()
	d.lastSendAt[sessionID] = d.now()
	d.mu.Unlock()
	return nil
}

// Observe determines lightweight offline/idle/working state solely from roami-term liveness,
// activity timestamps, Waiting flags, and PaneProcesses.
func (d *TerminalDriver) Observe(ctx context.Context, sessionID string) (RuntimeObservation, error) {
	sessionID = strings.TrimSpace(sessionID)
	if sessionID == "" {
		return RuntimeObservation{State: StateOffline}, nil
	}
	if d.isNativeSession(sessionID) && d.nativeDriver != nil {
		return d.nativeDriver.Observe(ctx, sessionID)
	}
	if d.backend == nil {
		return RuntimeObservation{State: StateOffline}, fmt.Errorf("%w: session backend is nil", ErrInvalid)
	}

	st, err := d.backend.Observe(ctx, sessionID)
	if errors.Is(err, sessionbackend.ErrSessionNotFound) {
		d.forgetSession(sessionID)
		return RuntimeObservation{State: StateOffline}, nil
	}
	if err != nil {
		return RuntimeObservation{State: StateOffline}, err
	}

	obs := RuntimeObservation{
		LastActivityAt: st.LastActivityAt,
		ExitCode:       st.ExitCode,
	}
	if st.Status != sessionbackend.StatusAlive {
		obs.State = StateOffline
		return obs, nil
	}

	now := d.now()
	if lastSent, ok := d.getLastSendAt(sessionID); ok && !lastSent.IsZero() && now.Sub(lastSent) < d.postSendGrace {
		obs.State = StateWorking
		return obs, nil
	}

	if st.Waiting {
		obs.State = StateIdle
		return obs, nil
	}

	activityAt := st.LastActivityAt
	if activityAt.IsZero() {
		activityAt = st.CreatedAt
	}
	if activityAt.IsZero() {
		// Fall back to local first-observation time so zero timestamps never pin a session in working forever.
		activityAt = d.firstObservedOrRecord(sessionID, now)
	} else {
		d.clearFirstObserved(sessionID)
	}

	silence := now.Sub(activityAt)
	if silence >= d.maxSubprocessSilence {
		obs.State = StateIdle
		return obs, nil
	}
	if silence >= d.idleSilenceThreshold && !hasActiveSubprocess(st) {
		obs.State = StateIdle
		return obs, nil
	}

	obs.State = StateWorking
	return obs, nil
}

// Stop closes the underlying roami-term session without requiring stop proofs.
// Already-missing sessions are treated as successfully stopped.
// Temporary prompt files are removed only after Close completes.
func (d *TerminalDriver) Stop(ctx context.Context, sessionID string) error {
	sessionID = strings.TrimSpace(sessionID)
	if sessionID == "" {
		return nil
	}
	if d.isNativeSession(sessionID) && d.nativeDriver != nil {
		err := d.nativeDriver.Stop(ctx, sessionID)
		if err == nil {
			d.forgetSession(sessionID)
		}
		return err
	}
	if d.backend == nil {
		d.forgetSession(sessionID)
		return nil
	}
	err := d.backend.Close(ctx, sessionID)
	if err != nil && !errors.Is(err, sessionbackend.ErrSessionNotFound) {
		return err
	}
	d.forgetSession(sessionID)
	return nil
}

func (d *TerminalDriver) syncGateway(ctx context.Context, executor, model string) (string, error) {
	if d.gateway == nil {
		return model, nil
	}
	if resolver, ok := d.gateway.(modelResolvingGatewaySyncer); ok {
		resolved, err := resolver.PrepareLaunchModel(ctx, executor, model)
		if err != nil {
			return model, err
		}
		if strings.TrimSpace(resolved) != "" {
			return strings.TrimSpace(resolved), nil
		}
		return model, nil
	}
	if err := d.gateway.PrepareLaunch(ctx, executor, model); err != nil {
		return model, err
	}
	return model, nil
}

func (d *TerminalDriver) writePromptFile(swarmID, memberID, content string) (string, error) {
	if err := os.MkdirAll(d.promptDir, 0o700); err != nil {
		return "", err
	}
	name := fmt.Sprintf("swarm-%s-%s-%s.prompt", sanitizeIDPart(swarmID, 12), sanitizeIDPart(memberID, 12), randomHex(6))
	path := filepath.Join(d.promptDir, name)
	if err := os.WriteFile(path, []byte(content), 0o600); err != nil {
		return "", err
	}
	return path, nil
}

func (d *TerminalDriver) isNativeSession(sessionID string) bool {
	d.mu.Lock()
	defer d.mu.Unlock()
	return d.nativeSessions[sessionID]
}

func (d *TerminalDriver) getLastSendAt(sessionID string) (time.Time, bool) {
	d.mu.Lock()
	defer d.mu.Unlock()
	t, ok := d.lastSendAt[sessionID]
	return t, ok
}

func (d *TerminalDriver) firstObservedOrRecord(sessionID string, now time.Time) time.Time {
	d.mu.Lock()
	defer d.mu.Unlock()
	if existing, ok := d.firstObservedAt[sessionID]; ok && !existing.IsZero() {
		return existing
	}
	d.firstObservedAt[sessionID] = now
	return now
}

func (d *TerminalDriver) clearFirstObserved(sessionID string) {
	d.mu.Lock()
	delete(d.firstObservedAt, sessionID)
	d.mu.Unlock()
}

func (d *TerminalDriver) forgetSession(sessionID string) bool {
	d.mu.Lock()
	delete(d.lastSendAt, sessionID)
	delete(d.firstObservedAt, sessionID)
	promptFile := d.promptFiles[sessionID]
	delete(d.promptFiles, sessionID)
	isNative := d.nativeSessions[sessionID]
	delete(d.nativeSessions, sessionID)
	d.mu.Unlock()

	if promptFile != "" {
		_ = os.Remove(promptFile)
	}
	return isNative
}

func applyResolvedBinary(ac *spawn.AgentConfig) {
	if ac == nil {
		return
	}
	path, err := agent.ResolveBinary(ac.Kind)
	if err != nil || strings.TrimSpace(path) == "" {
		return
	}
	switch ac.Kind {
	case "claude":
		ac.ClaudeBin = path
	case "codex":
		ac.CodexBin = path
	case "mcode":
		ac.MCodeBin = path
	}
}

func buildInteractiveLaunchCommand(ac spawn.AgentConfig, promptFile string) string {
	if cmd := ac.InteractiveFromPromptFile(promptFile); cmd != "" {
		if ac.Kind == "pi" {
			suffix := ` "$(cat ` + posixSingleQuote(promptFile) + `)"`
			if base, ok := strings.CutSuffix(cmd, suffix); ok {
				return base + " --" + suffix
			}
		}
		return cmd
	}
	// spawn.AgentConfig requires legacy lifecycle hooks for mcode; Swarm uses lightweight
	// PTY silence observation instead, so construct the clean mcode TUI launch directly.
	if ac.Kind != "mcode" {
		return ""
	}
	a := agent.Get("mcode")
	if a == nil {
		return ""
	}
	bin := strings.TrimSpace(ac.MCodeBin)
	if bin == "" {
		bin = a.Bin()
	}
	args := a.InteractiveArgs(agent.StartOpts{
		Model:      ac.Model,
		Permission: ac.Permission,
	})
	var b strings.Builder
	b.WriteString("cd ")
	b.WriteString(posixSingleQuote(ac.Workdir))
	b.WriteString(" && ")
	b.WriteString(shellToken(bin))
	for _, arg := range args {
		b.WriteByte(' ')
		b.WriteString(shellToken(arg))
	}
	b.WriteString(` -- "$(cat `)
	b.WriteString(posixSingleQuote(promptFile))
	b.WriteString(`)"`)
	return b.String()
}

// hasActiveSubprocess reports whether SessionState indicates an extra foreground/child process
// in PaneProcesses beyond the pane's own root process.
func hasActiveSubprocess(st sessionbackend.SessionState) bool {
	if len(st.PaneProcesses) > 1 {
		return true
	}
	for _, proc := range st.PaneProcesses {
		if proc.PID > 0 && st.PID > 0 && proc.PID != st.PID {
			return true
		}
	}
	return false
}

func newSwarmSessionID(swarmID, memberID string) string {
	return fmt.Sprintf("swarm-%s-%s-%s", sanitizeIDPart(swarmID, 12), sanitizeIDPart(memberID, 12), randomHex(4))
}

func sanitizeIDPart(value string, maxLen int) string {
	clean := strings.Trim(sessionIDSanitizer.ReplaceAllString(strings.TrimSpace(value), "-"), "-")
	if clean == "" {
		clean = "x"
	}
	if len(clean) > maxLen {
		clean = clean[:maxLen]
	}
	return clean
}

func buildSessionLabel(swarmName, memberName, memberID string) string {
	sName := strings.TrimSpace(swarmName)
	mName := strings.TrimSpace(memberName)
	if mName == "" {
		mName = strings.TrimSpace(memberID)
	}
	if sName == "" {
		return mName
	}
	return sName + "/" + mName
}

func posixSingleQuote(s string) string {
	return "'" + strings.ReplaceAll(s, "'", `'\''`) + "'"
}

func shellToken(s string) string {
	if shellWordSafe.MatchString(s) {
		return s
	}
	return posixSingleQuote(s)
}

func randomHex(nBytes int) string {
	buf := make([]byte, nBytes)
	if _, err := rand.Read(buf); err != nil {
		return fmt.Sprintf("%x", time.Now().UnixNano())
	}
	return hex.EncodeToString(buf)
}
