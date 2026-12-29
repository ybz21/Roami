package swarm

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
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
	DefaultScreenCaptureTimeout = 3 * time.Second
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

	screenANSIRe      = regexp.MustCompile(`\x1b\[[0-?]*[ -/]*[@-~]|\x1b\][^\x07\x1b]*(?:\x07|\x1b\\)`)
	screenCtrlRe      = regexp.MustCompile(`[\x00-\x08\x0b-\x1f\x7f]`)
	screenLeadFrameRe = regexp.MustCompile(`^[\s│┃|╎┆┊╭╰├╞┝─━═]+`)
	screenTailFrameRe = regexp.MustCompile(`[\s│┃|╎┆┊╮╯┤╡┥─━═]+$`)
	// Standalone software cursor glyphs toggled by interactive TUI prompts (e.g. "❯ █" <-> "❯  ").
	screenCursorGlyphRe = regexp.MustCompile(`(^|[\s❯>›»])([█▉▊▋▌▍▎▏▮▯])($|\s)`)
	// Wall-clock timestamps (HH:MM:SS and HH:MM) and elapsed timers anywhere on screen.
	screenClockHMSRe      = regexp.MustCompile(`\b(?:[01]?\d|2[0-3]):[0-5]\d:[0-5]\d\b`)
	screenClockHMRe       = regexp.MustCompile(`\b(?:[01]?\d|2[0-3]):[0-5]\d\b`)
	screenElapsedForRe    = regexp.MustCompile(`(?i)\bfor\s+\d+[hms](?:\s+\d+[ms])*\b`)
	screenParenTimerRe    = regexp.MustCompile(`(?i)\([^)\n]*\b\d+[smh]\b[^)\n]*\)`)
	screenSpinnerPrefixRe = regexp.MustCompile(`^[⠁-⣿✻✽✶✳✢]\s+`)
	// Volatile TUI chrome/progress lines stripped before hashing regardless of busy state or line position.
	screenVolatileChromeRe = regexp.MustCompile(`(?i)^[⬝■]{3,}\s+esc\s+(?:again\s+to\s+|to\s+)?interrupt(?:\s|$)|^esc\s+(?:again\s+to\s+|to\s+)?interrupt$|^[⠁-⣿]\s+(?:Working|Thinking|Running|Generating|Executing)\b|^[^A-Za-z0-9\s]\s+\S+(?:\s+\S+){0,2}\s+for\s+\d+[hms]\b|^[^A-Za-z0-9\s]\s+\S+(?:…|\.\.\.)\s*\(`)
	// Active turn indicators in the bottom TUI lines (aligned with internal/api/sessions/waiting.go).
	screenBusyIndicatorRe = regexp.MustCompile(`(?i)\besc\s+(?:again\s+to\s+|to\s+)?interrupt\b|^[⬝■]{3,}\s+esc\s+(?:again\s+to\s+|to\s+)?interrupt(?:\s|$)|\S(?:…|\.\.\.)\s*\([^)\n]*(?:\d+[smh]|thinking)|^[⠁-⣿]\s+(?:Working|Thinking|Running|Generating|Executing)\b`)
)

const screenCaptureLines = 60

type screenActivityState struct {
	hash              [sha256.Size]byte
	cols              uint16
	rows              uint16
	lastChangedAt     time.Time
	lastObservedRawAt time.Time
	lastCapturedAt    time.Time
	busy              bool
}

type sessionScreenLock struct {
	mu   sync.Mutex
	refs int
}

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
	CaptureTimeout       time.Duration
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
	captureTimeout       time.Duration
	swarmSock            string
	apiBaseURL           string
	permission           string
	promptDir            string
	now                  func() time.Time

	mu              sync.Mutex
	lastSendAt      map[string]time.Time
	firstObservedAt map[string]time.Time
	screenActivity  map[string]screenActivityState
	screenEpoch     map[string]uint64
	screenLocks     map[string]*sessionScreenLock
	epochSeq        uint64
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
	captureTimeout := cfg.CaptureTimeout
	if captureTimeout <= 0 {
		captureTimeout = DefaultScreenCaptureTimeout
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
		captureTimeout:       captureTimeout,
		swarmSock:            strings.TrimSpace(cfg.SwarmSock),
		apiBaseURL:           strings.TrimSpace(cfg.APIBaseURL),
		permission:           perm,
		promptDir:            promptDir,
		now:                  clock,
		lastSendAt:           make(map[string]time.Time),
		firstObservedAt:      make(map[string]time.Time),
		screenActivity:       make(map[string]screenActivityState),
		screenEpoch:          make(map[string]uint64),
		screenLocks:          make(map[string]*sessionScreenLock),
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

	sessionLabel := buildSessionLabel(req.SwarmName, req.Member.Name, memberID)
	env := []string{
		"ROAMI_SWARM_ID=" + swarmID,
		"ROAMI_MEMBER_ID=" + memberID,
		"ROAMI_PROJECT_ID=" + strings.TrimSpace(req.ProjectID),
		"ROAMI_SWARM_SOCK=" + d.swarmSock,
		// Swarm member sessions have no sessmeta row; carry attribution for host-side plugins.
		"ROAMI_AGENT_KIND=" + executor,
		"ROAMI_SESSION_LABEL=" + sessionLabel,
	}
	if d.apiBaseURL != "" {
		env = append(env, "ROAMI_SWARM_API="+d.apiBaseURL)
	}

	sessionID := newSwarmSessionID(req.SwarmSlug, req.Member.Slug, swarmID, memberID)
	spec := sessionbackend.CreateSpec{
		SessionID: sessionID,
		Label:     sessionLabel,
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
	delete(d.screenActivity, sessionID)
	d.epochSeq++
	d.screenEpoch[sessionID] = d.epochSeq
	d.mu.Unlock()
	return nil
}

// Observe determines lightweight offline/idle/working state from roami-term liveness,
// Waiting flags, PaneProcesses, and screen-content stability (so periodic TUI redraws
// or blinking cursors never pin an idle agent in working).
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
		d.clearScreenActivity(sessionID)
		obs.State = StateOffline
		return obs, nil
	}

	now := d.now()
	lastSent, hasLastSent := d.getLastSendAt(sessionID)
	if hasLastSent && !lastSent.IsZero() && now.Sub(lastSent) < d.postSendGrace {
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

	effectiveAt, screenBusy, hasScreen := d.observeScreenActivity(ctx, sessionID, activityAt, lastSent, now)
	if hasScreen {
		obs.LastActivityAt = effectiveAt
	}
	if afterNow := d.now(); afterNow.After(now) {
		now = afterNow
	}

	silence := now.Sub(effectiveAt)
	if silence >= d.maxSubprocessSilence {
		obs.State = StateIdle
		return obs, nil
	}
	if silence >= d.idleSilenceThreshold && !hasActiveSubprocess(st) && !screenBusy {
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
		return strings.TrimSpace(resolved), nil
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

func (d *TerminalDriver) clearScreenActivity(sessionID string) {
	d.mu.Lock()
	delete(d.screenActivity, sessionID)
	delete(d.screenEpoch, sessionID)
	d.mu.Unlock()
}

func (d *TerminalDriver) lockSessionScreen(sessionID string) func() {
	d.mu.Lock()
	sl := d.screenLocks[sessionID]
	if sl == nil {
		sl = &sessionScreenLock{}
		d.screenLocks[sessionID] = sl
	}
	sl.refs++
	d.mu.Unlock()

	sl.mu.Lock()
	return func() {
		sl.mu.Unlock()
		d.mu.Lock()
		sl.refs--
		if sl.refs == 0 && d.screenLocks[sessionID] == sl {
			delete(d.screenLocks, sessionID)
		}
		d.mu.Unlock()
	}
}

func (d *TerminalDriver) observeScreenActivity(
	ctx context.Context,
	sessionID string,
	rawActivityAt, lastSent, now time.Time,
) (time.Time, bool, bool) {
	unlock := d.lockSessionScreen(sessionID)
	defer unlock()

	d.mu.Lock()
	if curSend, ok := d.lastSendAt[sessionID]; ok && curSend.After(lastSent) {
		d.mu.Unlock()
		return curSend, false, true
	}
	prev, seen := d.screenActivity[sessionID]
	startEpoch := d.screenEpoch[sessionID]
	if startEpoch == 0 {
		d.epochSeq++
		startEpoch = d.epochSeq
		d.screenEpoch[sessionID] = startEpoch
	}
	d.mu.Unlock()

	if seen && !rawActivityAt.After(prev.lastObservedRawAt) && rawActivityAt.Before(prev.lastCapturedAt) {
		return prev.lastChangedAt, prev.busy, true
	}

	capCtx, cancel := context.WithTimeout(ctx, d.captureTimeout)
	capRes, err := d.backend.Capture(capCtx, sessionbackend.Target{SessionID: sessionID}, sessionbackend.CaptureOpts{
		Lines: screenCaptureLines,
	})
	cancel()
	if err != nil {
		if seen {
			return prev.lastChangedAt, prev.busy, true
		}
		return rawActivityAt, false, false
	}
	if strings.TrimSpace(capRes.Text) == "" && capRes.Mode.Cols == 0 && capRes.Mode.Rows == 0 {
		if seen {
			return prev.lastChangedAt, prev.busy, true
		}
		return rawActivityAt, false, false
	}

	capturedAt := d.now()
	if capturedAt.Before(now) {
		capturedAt = now
	}

	busy := screenShowsBusy(capRes.Text)
	hash := screenContentHash(capRes.Text)
	next := screenActivityState{
		hash:              hash,
		cols:              capRes.Mode.Cols,
		rows:              capRes.Mode.Rows,
		lastObservedRawAt: rawActivityAt,
		lastCapturedAt:    capturedAt,
		busy:              busy,
	}

	if !seen {
		baseAt := rawActivityAt
		if baseAt.After(capturedAt) {
			baseAt = capturedAt
		}
		if !lastSent.IsZero() && baseAt.Before(lastSent) {
			baseAt = lastSent
		}
		next.lastChangedAt = baseAt
	} else {
		next.lastChangedAt = prev.lastChangedAt
		geometryChanged := (capRes.Mode.Cols > 0 || capRes.Mode.Rows > 0) &&
			(prev.cols > 0 || prev.rows > 0) &&
			(capRes.Mode.Cols != prev.cols || capRes.Mode.Rows != prev.rows)
		if hash != prev.hash && (!geometryChanged || busy) {
			changedAt := capturedAt
			if !rawActivityAt.IsZero() && rawActivityAt.After(changedAt) {
				changedAt = rawActivityAt
			}
			if changedAt.Before(prev.lastChangedAt) {
				changedAt = prev.lastChangedAt
			}
			next.lastChangedAt = changedAt
		}
	}

	d.mu.Lock()
	if d.screenEpoch[sessionID] != startEpoch {
		// A concurrent SendText, clearScreenActivity, or forgetSession invalidated this snapshot.
		curSend, hasSend := d.lastSendAt[sessionID]
		d.mu.Unlock()
		if hasSend && curSend.After(lastSent) {
			return curSend, false, true
		}
		return rawActivityAt, false, false
	}
	d.epochSeq++
	d.screenEpoch[sessionID] = d.epochSeq
	d.screenActivity[sessionID] = next
	d.mu.Unlock()
	return next.lastChangedAt, next.busy, true
}

func screenCleanLine(line string) string {
	s := screenCtrlRe.ReplaceAllString(screenANSIRe.ReplaceAllString(line, ""), "")
	s = screenLeadFrameRe.ReplaceAllString(s, "")
	s = screenTailFrameRe.ReplaceAllString(s, "")
	return strings.TrimSpace(s)
}

func screenShowsBusy(capture string) bool {
	lines := strings.Split(strings.ReplaceAll(capture, "\r", ""), "\n")
	checked := 0
	for i := len(lines) - 1; i >= 0 && checked < 12; i-- {
		clean := screenCleanLine(lines[i])
		if clean == "" {
			continue
		}
		checked++
		if screenBusyIndicatorRe.MatchString(clean) {
			return true
		}
	}
	return false
}

func screenContentHash(capture string) [sha256.Size]byte {
	plain := screenCtrlRe.ReplaceAllString(screenANSIRe.ReplaceAllString(strings.ReplaceAll(capture, "\r", ""), ""), "")
	rawLines := strings.Split(plain, "\n")
	lines := make([]string, 0, len(rawLines))
	for _, raw := range rawLines {
		clean := screenCleanLine(raw)
		if clean == "" || screenVolatileChromeRe.MatchString(clean) {
			continue
		}
		normalized := screenCursorGlyphRe.ReplaceAllString(raw, "$1 $3")
		normalized = screenSpinnerPrefixRe.ReplaceAllString(strings.TrimSpace(normalized), "")
		normalized = screenClockHMSRe.ReplaceAllString(normalized, "00:00:00")
		normalized = screenClockHMRe.ReplaceAllString(normalized, "00:00")
		normalized = screenElapsedForRe.ReplaceAllString(normalized, "for 0s")
		normalized = screenParenTimerRe.ReplaceAllString(normalized, "(0s)")
		fields := strings.Fields(normalized)
		if len(fields) == 0 {
			continue
		}
		lines = append(lines, strings.Join(fields, " "))
	}
	return sha256.Sum256([]byte(strings.Join(lines, "\n")))
}

func (d *TerminalDriver) forgetSession(sessionID string) bool {
	d.mu.Lock()
	delete(d.lastSendAt, sessionID)
	delete(d.firstObservedAt, sessionID)
	delete(d.screenActivity, sessionID)
	delete(d.screenEpoch, sessionID)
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
	b.WriteString(spawn.RuntimeMemoryEnvShellPrefix("mcode"))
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

func swarmMemberSessionPrefix(swarmID, memberID string) string {
	return fmt.Sprintf("swarm-%s-%s-", sanitizeIDPart(swarmID, 12), sanitizeIDPart(memberID, 12))
}

func newSwarmSessionID(teamSlug, roleSlug, swarmID, memberID string) string {
	teamPart := strings.TrimSpace(teamSlug)
	if teamPart == "" {
		teamPart = sanitizeIDPart(swarmID, 12)
	} else {
		teamPart = sanitizeIDPart(teamPart, 16)
	}
	rolePart := strings.TrimSpace(roleSlug)
	if rolePart == "" {
		rolePart = sanitizeIDPart(memberID, 12)
	} else {
		rolePart = sanitizeIDPart(rolePart, 16)
	}
	return fmt.Sprintf("sw-%s-%s-%s", teamPart, rolePart, randomHex(2))
}

func activeSwarmSlugSessionPrefix(activeSessionID string) string {
	if !strings.HasPrefix(activeSessionID, "sw-") {
		return ""
	}
	idx := strings.LastIndex(activeSessionID, "-")
	if idx <= 3 {
		return ""
	}
	return activeSessionID[:idx+1]
}

// CleanupStaleMemberSessions closes superseded live sessions belonging to the same
// (swarmID, memberID) pair that differ from activeSessionID, preventing duplicate
// agent processes when an earlier Stop timed out across draining hosts.
func (d *TerminalDriver) CleanupStaleMemberSessions(ctx context.Context, swarmID, memberID, activeSessionID string) int {
	if d.backend == nil || strings.TrimSpace(swarmID) == "" || strings.TrimSpace(memberID) == "" || strings.TrimSpace(activeSessionID) == "" {
		return 0
	}
	legacyPrefix := swarmMemberSessionPrefix(swarmID, memberID)
	slugPrefix := activeSwarmSlugSessionPrefix(activeSessionID)
	rows, err := d.backend.List(ctx)
	if err != nil {
		return 0
	}
	cleaned := 0
	for _, row := range rows {
		if row.Status != sessionbackend.StatusAlive || row.ID == activeSessionID {
			continue
		}
		matchesLegacy := strings.HasPrefix(row.ID, legacyPrefix)
		matchesSlug := slugPrefix != "" && strings.HasPrefix(row.ID, slugPrefix)
		if !matchesLegacy && !matchesSlug {
			continue
		}
		if err := d.Stop(ctx, row.ID); err == nil {
			cleaned++
		}
	}
	return cleaned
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
