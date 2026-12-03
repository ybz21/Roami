package codex

import (
	"os"
	"path/filepath"
	"reflect"
	"time"

	"github.com/ybz21/Roami/internal/agent/execution/journal"
	"github.com/ybz21/Roami/internal/agent/execution/record"
	sessmeta "github.com/ybz21/Roami/internal/session/store"
)

type CodexInitialObservation struct {
	ObservedAtRecovery int64                 `json:"observedAtRecovery"`
	Original           record.Lifecycle      `json:"originalLifecycle"`
	Binding            record.SessionBinding `json:"binding"`
	TurnID             string                `json:"turnId"`
	PromptHash         string                `json:"promptHash"`
	TranscriptSHA256   string                `json:"transcriptSha256"`
}

func (s Session) ReconcileInitial(key string, status record.Status) (record.Status, bool, error) {
	if status.Binding != nil || status.Workspace == nil || status.Session == "" {
		return status, false, nil
	}
	dir, _ := s.Host.Directory(key)
	var spec record.Spec
	if journal.Read(filepath.Join(dir, "spec.json"), &spec) != nil || !spec.Persistent || spec.Executor != "codex" || spec.SessionID != "" || spec.Key != key {
		return status, false, nil
	}
	controlUnlock, err := journal.Lock(filepath.Join(dir, "initial-control.lock"))
	if err != nil {
		return status, false, err
	}
	defer controlUnlock()
	binding, err := s.Host.PaneBinding(status.Session, false)
	if err != nil || binding.ID != status.Session || binding.Directory != status.Workspace.Directory {
		return status, false, nil
	}
	path, err := s.Host.LifecycleFile(binding)
	if err != nil {
		return status, false, err
	}
	unlock, err := journal.Lock(filepath.Join(filepath.Dir(path), "state.lock"))
	if err != nil {
		return status, false, err
	}
	defer unlock()
	originalReceipt := status.Receipt
	var state record.Lifecycle
	if journal.Read(path, &state) != nil || !state.InitialLaunch || state.Structured || state.Executor != "codex" || state.LaunchKey != key || state.TurnID != "" || state.PromptHash != "" || len(state.Tools) != 0 || state.Binding.ResourceID() != binding.ResourceID() || state.Binding.PID != binding.PID || state.Binding.Directory != binding.Directory {
		return status, false, nil
	}
	unconfirmed := state.State == "unknown"
	if unconfirmed {
		status.State, status.ObservationErrorCode = "unknown", state.UnknownReason
		if status.ObservationErrorCode == "" {
			status.ObservationErrorCode = "SESSION_INITIAL_IDENTITY_UNCONFIRMED"
		}
	}
	hash := filepath.Base(dir)
	if !s.Host.LaunchVerified(binding, hash) {
		return status, unconfirmed, nil
	}
	if _, err := os.Stat(filepath.Join(dir, "cancel.json")); !os.IsNotExist(err) {
		return status, unconfirmed, nil
	}
	prompt := record.SessionPrompt(dir, spec)
	info, err := os.Lstat(filepath.Join(dir, "prompt.txt"))
	if err != nil || !info.Mode().IsRegular() || info.Mode().Perm()&0022 != 0 {
		return status, unconfirmed, nil
	}
	saved, err := os.ReadFile(filepath.Join(dir, "prompt.txt"))
	if err != nil || string(saved) != prompt {
		return status, unconfirmed, nil
	}
	completion := initialCodexCompletion(binding, record.Hash(prompt))
	if completion == nil {
		return status, unconfirmed, nil
	}
	observed, ok := initialCodexProcesses(state.Binding, prompt, completion.CreatedMS, filepath.Base(dir))
	if !ok {
		return status, unconfirmed, nil
	}
	observed.ProviderID = completion.ProviderID
	current, err := s.Host.PaneBinding(status.Session, false)
	if err != nil || current.ResourceID() != binding.ResourceID() || current.PID != binding.PID || current.Directory != binding.Directory {
		return status, unconfirmed, nil
	}
	again, ok := initialCodexProcesses(observed, prompt, completion.CreatedMS, filepath.Base(dir))
	if !ok || !reflect.DeepEqual(observed.Processes, again.Processes) {
		return status, unconfirmed, nil
	}
	verified := initialCodexCompletion(current, record.Hash(prompt))
	if verified == nil || verified.ProviderID != completion.ProviderID || verified.TurnID != completion.TurnID || verified.Proof != completion.Proof {
		return status, unconfirmed, nil
	}
	var finalSpec record.Spec
	var finalReceipt record.Receipt
	if journal.Read(filepath.Join(dir, "spec.json"), &finalSpec) != nil || finalSpec != spec || journal.Read(filepath.Join(dir, "receipt.json"), &finalReceipt) != nil || !reflect.DeepEqual(finalReceipt, originalReceipt) {
		return status, unconfirmed, nil
	}
	if _, err := os.Stat(filepath.Join(dir, "cancel.json")); !os.IsNotExist(err) {
		return status, unconfirmed, nil
	}
	// Audit the new observation before any terminal result can release the workspace writer.
	audit := CodexInitialObservation{time.Now().UnixMilli(), state, observed, completion.TurnID, record.Hash(prompt), completion.Proof}
	if err := journal.Write(filepath.Join(dir, "initial-recovery.json"), audit); err != nil {
		return status, false, err
	}
	status.Binding = &observed
	status.Receipt.State = "running"
	state.Binding, state.InitialLaunch, state.State, state.LaunchKey = observed, false, "idle", ""
	state.CompletedKey, state.EndedIdle = key, false
	state.TurnID, state.PromptHash, state.UnknownReason = completion.TurnID, record.Hash(prompt), ""
	state.UpdatedMS = time.Now().UnixMilli()
	if err := journal.Write(path, state); err != nil {
		return status, false, err
	}
	if err := s.Host.WriteExecutionReceipt(dir, status.Receipt); err != nil {
		return status, false, err
	}
	meta := sessmeta.New(s.HomeDir)
	meta.DataDir = s.DataDir
	if row, ok := meta.Get(binding.Name); ok && row.AgentKind == "codex" {
		if err := meta.SetAgentSession(binding.Name, observed.ProviderID); err != nil {
			return status, false, err
		}
	}
	stopped := true
	completion.Result.InputStopped, completion.Result.OutcomeKnown = &stopped, &stopped
	if err := journal.Write(filepath.Join(dir, "result.json"), completion.Result); err != nil {
		return status, false, err
	}
	status.State, status.Result, status.ObservationErrorCode = completion.Result.State, completion.Result, ""
	return status, true, nil
}
