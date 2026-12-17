package agentexecution

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"github.com/ybz21/Roami/internal/agent/execution/journal"
	"github.com/ybz21/Roami/internal/agent/execution/process"
	agentlifecycle "github.com/ybz21/Roami/internal/agent/lifecycle"
	agentproviders "github.com/ybz21/Roami/internal/agent/providers"

	"github.com/ybz21/Roami/internal/agent/execution/record"
	"github.com/ybz21/Roami/internal/agent/mcode"
	mcodesession "github.com/ybz21/Roami/internal/agents/mcode"
	"github.com/ybz21/Roami/internal/cli/spawn"
	runtime "github.com/ybz21/Roami/internal/runtime"
)

type mcodeResidentTUIAdapter struct{}

var (
	_ ResidentTUIAdapter       = mcodeResidentTUIAdapter{}
	_ NativeModelResolver      = mcodeResidentTUIAdapter{}
	_ ValidatedCommandBuilder  = mcodeResidentTUIAdapter{}
	_ ContinuationInputGuard   = mcodeResidentTUIAdapter{}
	_ InitialMissingReconciler = mcodeResidentTUIAdapter{}
)

func init() { mustRegisterResidentTUIAdapter(mcodeResidentTUIAdapter{}) }

func (mcodeResidentTUIAdapter) Kind() string              { return "mcode" }
func (mcodeResidentTUIAdapter) SupportsResidentTUI() bool { return true }
func (mcodeResidentTUIAdapter) HomeProfile() (string, string) {
	return mcode.DataDirEnv, ".minimax"
}

func (mcodeResidentTUIAdapter) HookConfig(string) (map[string]any, error) {
	return nil, fmt.Errorf("MCODE_SCOPED_HOOKS_REQUIRE_PREPARE")
}

func (a mcodeResidentTUIAdapter) PrepareInteractive(rt runtime.Runtime, ac spawn.AgentConfig) (spawn.AgentConfig, bool, error) {
	prepared, err := ac.PrepareInteractive(rt)
	if err != nil {
		return prepared, false, err
	}
	if !prepared.HasLifecycleHooks() {
		return prepared, false, fmt.Errorf("MCODE_LIFECYCLE_CONFIG_MISSING")
	}
	if rt.DataDir != "" {
		ctx := rt.Context
		if ctx == nil {
			ctx = context.Background()
		}
		if resolved, syncErr := agentproviders.NewStore(rt.DataDir).EnsureMCodeGatewayLaunchConfig(ctx, prepared.Model); syncErr == nil && resolved != "" {
			prepared.Model = resolved
		}
	}
	err = prepared.ValidateInteractiveLaunch()
	return prepared, err == nil, err
}

func validMCodeModelFlag(model string) bool {
	provider, name, ok := strings.Cut(model, "/")
	if !ok || provider == "" || name == "" {
		return false
	}
	if rest, custom := strings.CutPrefix(provider, "custom_provider:"); custom {
		return rest != ""
	}
	return true
}

func (mcodeResidentTUIAdapter) NativeModelID(ctx context.Context, s Service, model string) string {
	published := s.resolveGatewayPublishedModelID(ctx, model)
	if s.Runtime.DataDir != "" {
		if resolved, err := agentproviders.NewStore(s.Runtime.DataDir).EnsureMCodeGatewayLaunchConfig(ctx, published); err == nil && resolved != "" {
			return resolved
		}
	}
	return s.resolveProviderGatewayModel(ctx, "mcode", model)
}

func (mcodeResidentTUIAdapter) ValidateLaunchConfig(ac spawn.AgentConfig, id string) error {
	if !ac.HasLifecycleHooks() {
		return fmt.Errorf("MCODE_LIFECYCLE_CONFIG_MISSING")
	}
	if ac.Model != "" && !validMCodeModelFlag(ac.Model) {
		return fmt.Errorf("INVALID_MCODE_MODEL")
	}
	if id != "" && !mcode.ValidConversationID(id) {
		return fmt.Errorf("INVALID_MCODE_CONVERSATION_ID")
	}
	return ac.ValidateInteractiveLaunch()
}

func (a mcodeResidentTUIAdapter) BuildLaunch(ac spawn.AgentConfig, promptFile string) string {
	if a.ValidateLaunchConfig(ac, "") != nil {
		return ""
	}
	return ac.InteractiveFromPromptFile(promptFile)
}

func (a mcodeResidentTUIAdapter) BuildResume(ac spawn.AgentConfig, id, promptFile string) string {
	if id == "" || a.ValidateLaunchConfig(ac, id) != nil {
		return ""
	}
	return ac.ResumeInteractiveFromPromptFile(id, promptFile)
}

func (mcodeResidentTUIAdapter) NormalizeEvent(event SessionEvent) (SessionEvent, bool, bool) {
	switch event.Hook {
	case "SessionStart", "SessionEnd":
		return event, false, false
	case "UserPromptSubmit", "PreToolUse", "PostToolUse", "Stop":
		// Stop does not carry a termination reason. It cannot settle a turn.
		if !mcode.ValidTurnID(event.TurnID) {
			event.TurnID = ""
		}
		return event, false, false
	default:
		return event, false, true
	}
}

func (mcodeResidentTUIAdapter) PromptHash(prompt, _ string) string { return record.Hash(prompt) }
func (mcodeResidentTUIAdapter) ValidConversationID(id string) bool {
	return mcode.ValidConversationID(id)
}
func (mcodeResidentTUIAdapter) ValidEventConversationID(id string) bool {
	return mcode.ValidConversationID(id)
}
func (mcodeResidentTUIAdapter) StrictInitialBinding() bool      { return true }
func (mcodeResidentTUIAdapter) AllowsRecoveryModelChange() bool { return false }

func (mcodeResidentTUIAdapter) RequiresContinuationInputReady(Spec) bool { return true }

func (mcodeResidentTUIAdapter) CheckContinuationInput(s Service, recorded, current SessionBinding) error {
	fresh, err := s.paneBinding(current.Name, false)
	if err != nil || fresh.ResourceID() != current.ResourceID() || fresh.ID != current.ID ||
		fresh.PID != current.PID || fresh.Directory != current.Directory ||
		fresh.HostProof != current.HostProof || fresh.DirectoryProof != current.DirectoryProof ||
		current.ProviderHome != agentlifecycle.MCodeProfile(s.Runtime.DataDir) ||
		current.ProviderHomeExplicit == nil || !*current.ProviderHomeExplicit ||
		current.ProviderHomeProof == "" || current.ProviderHomeProof != sessionDirectoryProof(current.ProviderHome) ||
		!mcodesession.LiveStore(recorded) || !mcodesession.LiveStore(current) {
		return fmt.Errorf("SESSION_PROCESS_IDENTITY_CHANGED")
	}
	if draft, err := mcode.HasDraft(current.ProviderHome, current.Directory, current.ProviderID); err != nil || draft {
		return fmt.Errorf("MCODE_DRAFT_PENDING")
	}
	return nil
}

func (mcodeResidentTUIAdapter) VerifyRecoveryTranscript(_ Service, check RecoveryTranscriptCheck) bool {
	return check.Receipt.Binding != nil && mcodesession.Verify(*check.Receipt.Binding, check.Lifecycle, check.Dir, check.Result)
}

func (mcodeResidentTUIAdapter) StoppedTranscriptTail(binding SessionBinding) (record.TranscriptTail, error) {
	return mcodesession.TranscriptTail(binding)
}

func (mcodeResidentTUIAdapter) ReconcileStatus(s Service, key string, status Status, state *record.Lifecycle, path string) (Status, bool, error) {
	return (mcodesession.Session{Host: providerHost{s}}).ReconcileStatus(key, status, state, path)
}

func (mcodeResidentTUIAdapter) ReconcileSession(ctx context.Context, s Service, req SessionReconciliationRequest) (Status, error) {
	return (mcodesession.Session{Host: providerHost{s}}).Reconcile(ctx, req.Key, req.Dir, req.StatePath, req.Spec, req.Receipt, req.Binding, req.State, req.HasResult)
}

func matchesUnboundInitialMCode(key string, receipt Receipt, state record.Lifecycle) bool {
	return state.Executor == "mcode" && state.InitialLaunch && !state.Structured &&
		state.State == "submitting" && state.LaunchKey == key &&
		state.TurnID == "" && state.PromptHash == "" && len(state.Tools) == 0 &&
		state.ProviderConflict == nil && state.Binding.ProviderID == "" &&
		state.Binding.ID == receipt.Session && state.Binding.Name == receipt.Session &&
		state.Workspace != nil && receipt.Workspace != nil && *state.Workspace == *receipt.Workspace &&
		state.Binding.Directory == receipt.Workspace.Directory
}

func findInitialLifecycleState(dataDir, key string, receipt Receipt) (string, error) {
	root := filepath.Join(dataDir, "agents", "session-lifecycle")
	entries, err := os.ReadDir(root)
	if err != nil {
		if os.IsNotExist(err) {
			return "", nil
		}
		return "", err
	}
	var matched string
	for _, entry := range entries {
		if !entry.IsDir() {
			continue
		}
		path := filepath.Join(root, entry.Name(), "state.json")
		var state record.Lifecycle
		if journal.Read(path, &state) != nil {
			continue
		}
		if matchesUnboundInitialMCode(key, receipt, state) && entry.Name() == state.Binding.ResourceID() {
			if matched != "" {
				return "", fmt.Errorf("SESSION_RECONCILIATION_SCOPE_REQUIRED")
			}
			matched = path
		}
	}
	return matched, nil
}

func (mcodeResidentTUIAdapter) ReconcileMissingInitial(ctx context.Context, s Service, key, dir string, spec Spec, receipt Receipt) (Status, bool, error) {
	if !spec.Persistent || spec.Executor != "mcode" || spec.SessionID != "" || spec.Key != key ||
		receipt.Binding != nil || receipt.State != "launched" || receipt.Session == "" || receipt.Workspace == nil {
		return Status{}, false, nil
	}
	statePath, err := findInitialLifecycleState(s.Runtime.DataDir, key, receipt)
	if err != nil {
		return Status{}, true, err
	}
	if statePath == "" {
		return Status{}, false, nil
	}
	stateUnlock, err := journal.Lock(filepath.Join(filepath.Dir(statePath), "state.lock"))
	if err != nil {
		return Status{}, true, err
	}
	defer stateUnlock()
	var state record.Lifecycle
	if journal.Read(statePath, &state) != nil || !matchesUnboundInitialMCode(key, receipt, state) ||
		filepath.Base(filepath.Dir(statePath)) != state.Binding.ResourceID() {
		return Status{}, true, fmt.Errorf("SESSION_RECONCILIATION_SCOPE_REQUIRED")
	}
	if state.Binding.HostProof == "" || state.Binding.DirectoryProof == "" ||
		state.Binding.DirectoryProof != sessionDirectoryProof(state.Binding.Directory) {
		return Status{}, true, fmt.Errorf("SESSION_RECONCILIATION_WORKSPACE_REQUIRED")
	}
	if !s.sessionExecutionMissing(state.Binding) {
		return Status{}, true, fmt.Errorf("SESSION_RECONCILIATION_STOP_UNCONFIRMED")
	}
	root, release, err := s.lockWorkspaceWriter(ctx, state.Binding.Directory)
	if err != nil {
		return Status{}, true, err
	}
	defer release()
	var writer struct {
		Key string `json:"key"`
	}
	if journal.Read(filepath.Join(root, "writer.json"), &writer) != nil || writer.Key != key {
		return Status{}, true, fmt.Errorf("SESSION_RECONCILIATION_WORKSPACE_CHANGED")
	}
	if err := ctx.Err(); err != nil {
		return Status{}, true, err
	}
	promptHash := record.Hash(record.SessionPrompt(dir, spec))
	sinceMS := state.UpdatedMS - 5000
	if sinceMS < 0 {
		sinceMS = 0
	}
	hasPrompt, err := mcode.HasPromptInWorkspace(agentlifecycle.MCodeProfile(s.Runtime.DataDir), state.Binding.Directory, promptHash, sinceMS)
	if err != nil || hasPrompt || !s.sessionExecutionMissing(state.Binding) {
		return Status{}, true, fmt.Errorf("SESSION_RECONCILIATION_STOP_UNCONFIRMED")
	}
	evidence := record.Hash("mcode-initial-missing\x00" + key + "\x00" + state.Binding.ResourceID() + "\x00" + strconv.FormatInt(state.UpdatedMS, 10))
	started, stopped := false, true
	result := &Result{
		State:            "failed",
		Summary:          "SESSION_INITIAL_LAUNCH_EXITED",
		ErrorCode:        "SESSION_INITIAL_LAUNCH_EXITED",
		ExitCode:         -1,
		ExecutionStarted: &started,
		ExitCodeSource:   "not_started",
		InputStopped:     &stopped,
		OutcomeKnown:     &stopped,
		StopEvidence:     evidence,
		FinishedMS:       time.Now().UnixMilli(),
	}
	if err := journal.Write(filepath.Join(dir, "result.json"), result); err != nil {
		return Status{}, true, err
	}
	state.State, state.UnknownReason, state.LaunchKey = "idle", "", ""
	state.CompletedKey, state.EndedIdle, state.UpdatedMS = key, true, result.FinishedMS
	if err := journal.Write(statePath, state); err != nil {
		return Status{}, true, err
	}
	receipt.State = result.State
	return Status{Receipt: receipt, Result: result}, true, nil
}

func (mcodeResidentTUIAdapter) BindUnmanaged(s Service, binding *SessionBinding, id string) error {
	home := agentlifecycle.MCodeProfile(s.Runtime.DataDir)
	if os.Getenv(mcode.DataDirEnv) != home {
		return fmt.Errorf("MCODE_LIFECYCLE_PROFILE_CHANGED")
	}
	observed, err := mcode.Lookup(home, id)
	if err != nil || observed.Directory != binding.Directory {
		return fmt.Errorf("MCODE_SESSION_BINDING_UNAVAILABLE")
	}
	snapshot, scope, processes, err := process.PaneSnapshot(binding.PID)
	if err != nil || processes[binding.PID] == "" {
		return fmt.Errorf("SESSION_PROCESS_OBSERVATION_UNAVAILABLE")
	}
	explicit := true
	binding.ProviderID, binding.ProviderHome = id, home
	binding.ProviderHomeProof, binding.ProviderHomeExplicit = sessionDirectoryProof(home), &explicit
	binding.Scope, binding.Processes = scope, processes
	binding.ForeignProcesses = map[int]string{}
	descendants := process.Descendants(snapshot, binding.PID)
	for pid, token := range processes {
		if descendants[pid] == "" {
			binding.ForeignProcesses[pid] = token
		}
	}
	if !mcodesession.LiveStore(*binding) {
		return fmt.Errorf("SESSION_PROCESS_IDENTITY_CHANGED")
	}
	return nil
}

func (mcodeResidentTUIAdapter) ResolveSubmittedPrompt(s Service, state record.Lifecycle, event SessionEvent) string {
	home := agentlifecycle.MCodeProfile(s.Runtime.DataDir)
	if os.Getenv(mcode.DataDirEnv) != home ||
		!state.InitialLaunch && (state.Binding.ProviderHome != home || state.Binding.ProviderHomeProof != sessionDirectoryProof(home) ||
			!mcodesession.LiveStore(state.Binding)) {
		return ""
	}
	text, ok := mcode.SubmittedPrompt(home, event.ProviderID, event.TurnID)
	if !ok {
		return ""
	}
	return text
}

func (mcodeResidentTUIAdapter) VerifySubmittedTurn(s Service, state record.Lifecycle, event SessionEvent) bool {
	home := agentlifecycle.MCodeProfile(s.Runtime.DataDir)
	if os.Getenv(mcode.DataDirEnv) != home ||
		!state.InitialLaunch && (state.Binding.ProviderHome != home || state.Binding.ProviderHomeProof != sessionDirectoryProof(home) ||
			!mcodesession.LiveStore(state.Binding)) {
		return false
	}
	return mcode.Follows(home, event.ProviderID, event.TurnID, state.TurnID)
}
