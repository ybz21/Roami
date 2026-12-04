package claude

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"reflect"
	"time"

	"github.com/ybz21/Roami/internal/agent/execution/journal"
	"github.com/ybz21/Roami/internal/agent/execution/process"
	"github.com/ybz21/Roami/internal/agent/execution/record"
	agentlifecycle "github.com/ybz21/Roami/internal/agent/lifecycle"
	"github.com/ybz21/Roami/internal/fsguard"
)

type claudeModelRejection struct {
	Spec         record.ModelSelectionSpec `json:"spec"`
	CommandID    string                    `json:"commandId"`
	SourceDigest string                    `json:"sourceSha256"`
}

var claudePickerTargetUnconfirmed = errors.New("SESSION_MODEL_SELECTION_TARGET_UNCONFIRMED")

// SelectClaudeModel sends a local control command once. A retry reconciles the saved evidence.
func (s Session) SelectClaudeModel(ctx context.Context, spec record.ModelSelectionSpec) (record.ClaudeModelSelection, error) {
	return s.selectClaudeModel(ctx, spec, false)
}

// ObserveClaudeModel reconciles the original journal without operating the picker.
func (s Session) ObserveClaudeModel(ctx context.Context, spec record.ModelSelectionSpec) (record.ClaudeModelSelection, error) {
	return s.selectClaudeModel(ctx, spec, true)
}

func (s Session) selectClaudeModel(ctx context.Context, spec record.ModelSelectionSpec, observe bool) (record.ClaudeModelSelection, error) {
	if spec.Key == "" || len(spec.Key) > 200 || spec.PreparedFrom == "" || spec.ExpectedModel == "" || spec.Model == "" ||
		(spec.ObservedNativeModel == "" && spec.ExpectedModel == spec.Model) ||
		(spec.ObservedNativeModel != "" && (spec.Model != spec.ExpectedModel || spec.AllowMetered ||
			!claudeObservedModelName.MatchString(spec.ObservedNativeModel))) {
		return record.ClaudeModelSelection{}, fmt.Errorf("INVALID_SESSION_MODEL_SELECTION")
	}
	dir, err := s.Host.Directory("model-selection:" + spec.Key)
	if err != nil {
		return record.ClaudeModelSelection{}, err
	}
	if err = os.MkdirAll(dir, 0700); err != nil {
		return record.ClaudeModelSelection{}, err
	}
	unlock, err := journal.Lock(filepath.Join(dir, "selection.lock"))
	if err != nil {
		return record.ClaudeModelSelection{}, err
	}
	defer unlock()
	receiptPath := filepath.Join(dir, "receipt.json")
	var prior record.ClaudeModelSelection
	if err = journal.Read(receiptPath, &prior); err == nil {
		if prior.ModelSelectionSpec != spec {
			return record.ClaudeModelSelection{}, fmt.Errorf("SESSION_MODEL_SELECTION_KEY_CONFLICT")
		}
		return prior, nil
	} else if !errors.Is(err, os.ErrNotExist) {
		return record.ClaudeModelSelection{}, err
	}
	unsubmittedPath := filepath.Join(dir, "unsubmitted.json")
	var unsubmitted record.ModelSelectionSpec
	if err = journal.Read(unsubmittedPath, &unsubmitted); err == nil {
		if unsubmitted != spec {
			return record.ClaudeModelSelection{}, fmt.Errorf("SESSION_MODEL_SELECTION_KEY_CONFLICT")
		}
		return record.ClaudeModelSelection{}, claudePickerTargetUnconfirmed
	} else if !errors.Is(err, os.ErrNotExist) {
		return record.ClaudeModelSelection{}, err
	}
	rejectionPath := filepath.Join(dir, "unchanged.json")
	var rejection claudeModelRejection
	if err = journal.Read(rejectionPath, &rejection); err == nil {
		if rejection.Spec != spec {
			return record.ClaudeModelSelection{}, fmt.Errorf("SESSION_MODEL_SELECTION_KEY_CONFLICT")
		}
		if !record.ConversationID.MatchString(rejection.CommandID) || !claudeRequestSHA.MatchString(rejection.SourceDigest) {
			return record.ClaudeModelSelection{}, claudePickerUnavailable
		}
	} else if !errors.Is(err, os.ErrNotExist) {
		return record.ClaudeModelSelection{}, err
	}

	launchDir, err := s.Host.Directory(spec.PreparedFrom)
	if err != nil {
		return record.ClaudeModelSelection{}, err
	}
	var original record.Receipt
	if journal.Read(filepath.Join(launchDir, "receipt.json"), &original) != nil || original.Binding == nil {
		return record.ClaudeModelSelection{}, fmt.Errorf("SESSION_MODEL_SELECTION_ORIGIN_UNCONFIRMED")
	}
	binding, err := s.Host.PaneBinding(original.Session, false)
	if err != nil || binding.ResourceID() != original.Binding.ResourceID() {
		return record.ClaudeModelSelection{}, fmt.Errorf("SESSION_BINDING_UNAVAILABLE")
	}
	statePath, err := s.Host.LifecycleFile(binding)
	if err != nil {
		return record.ClaudeModelSelection{}, err
	}

	// Read the existing origin proof before the state reservation. The reservation rechecks its scope.
	prepared, prepareErr := s.Host.PreparedModelSession(spec.PreparedFrom)
	stateLockPath := filepath.Join(filepath.Dir(statePath), "state.lock")
	stateUnlock, err := journal.Lock(stateLockPath)
	if err != nil {
		return record.ClaudeModelSelection{}, err
	}
	var state record.Lifecycle
	if journal.Read(statePath, &state) != nil {
		stateUnlock()
		return record.ClaudeModelSelection{}, fmt.Errorf("SESSION_MODEL_SELECTION_ORIGIN_UNCONFIRMED")
	}
	if prepareErr == nil && state.State == "unknown" {
		if normalized, _, ok := s.ProvenClaudeModelIdle(state); ok {
			state = normalized
		}
	}
	if !ClaudeModelSelectionReady(binding, state, spec) {
		stateUnlock()
		return record.ClaudeModelSelection{}, fmt.Errorf("SESSION_MODEL_SELECTION_ORIGIN_UNCONFIRMED")
	}
	if rejection.Spec == spec {
		defer stateUnlock()
		return record.ClaudeModelSelection{}, clearUnchangedModelSelection(statePath, state, spec)
	}
	if prior := state.SelectedModel; prior != nil && prior.Key == spec.Key {
		stateUnlock()
		if prior.ModelSelectionSpec != spec {
			return record.ClaudeModelSelection{}, fmt.Errorf("SESSION_MODEL_SELECTION_KEY_CONFLICT")
		}
		return *prior, s.Host.WriteExecutionReceipt(dir, prior)
	}
	start := state.ModelSelection == nil
	if observe && start {
		defer stateUnlock()
		if spec.ObservedNativeModel == "" && prepareErr == nil && prepared.Executor == "claude" &&
			prepared.ConfiguredModel == spec.ExpectedModel && state.ConfiguredModel() == spec.ExpectedModel &&
			state.CompletedKey == prepared.CompletedKey && reflect.DeepEqual(prepared.Binding, state.Binding) {
			// Fence a delayed original request before returning proof of no submission.
			if err := journal.Write(unsubmittedPath, spec); err != nil {
				return record.ClaudeModelSelection{}, err
			}
			return record.ClaudeModelSelection{}, claudePickerTargetUnconfirmed
		}
		return record.ClaudeModelSelection{}, fmt.Errorf("SESSION_MODEL_SELECTION_UNCONFIRMED")
	}
	if start {
		var anchor record.ClaudeModelAnchor
		var anchorOK bool
		if spec.ObservedNativeModel != "" {
			if state.ConfiguredModel() != spec.ExpectedModel || state.ClaudeTranscriptModel() == spec.ObservedNativeModel ||
				s.Host.PreparedContinuation(record.Spec{SessionID: binding.ID, PreparedFrom: spec.PreparedFrom, Executor: "claude"}, state) != nil {
				stateUnlock()
				return record.ClaudeModelSelection{}, fmt.Errorf("SESSION_MODEL_SELECTION_ORIGIN_UNCONFIRMED")
			}
			result, ok := s.ClaudeCompletedModelRun(state)
			if !ok || result.State != "succeeded" {
				stateUnlock()
				return record.ClaudeModelSelection{}, fmt.Errorf("SESSION_MODEL_SELECTION_ORIGIN_UNCONFIRMED")
			}
			anchor, _, anchorOK = ClaudeObservedModelCheckpoint(state, result, spec.ObservedNativeModel)
		} else if prepareErr != nil || prepared.Executor != "claude" || prepared.ConfiguredModel != spec.ExpectedModel ||
			state.ConfiguredModel() != spec.ExpectedModel || state.CompletedKey != prepared.CompletedKey || !reflect.DeepEqual(prepared.Binding, state.Binding) {
			stateUnlock()
			return record.ClaudeModelSelection{}, fmt.Errorf("SESSION_MODEL_SELECTION_ORIGIN_UNCONFIRMED")
		}
		if spec.ObservedNativeModel == "" {
			anchor, anchorOK = ClaudeModelCheckpoint(state.Binding)
		}
		settings := readClaudeModelSettings(state.Binding)
		target, current, resolveErr := s.claudePickerTargets(ctx, spec.Model, spec.ExpectedModel, settings, spec.AllowMetered)
		if resolveErr != nil || !anchorOK || settings == nil {
			stateUnlock()
			return record.ClaudeModelSelection{}, claudePickerTargetUnconfirmed
		}
		state.ModelSelection = &record.ClaudeModelIntent{Spec: spec, Target: target, Current: current, Anchor: anchor, SettingsHash: claudeSettingsHash(settings), CompletedKey: state.CompletedKey, TurnID: state.TurnID}
		if err = journal.Write(statePath, state); err != nil {
			stateUnlock()
			return record.ClaudeModelSelection{}, err
		}
	} else if state.ModelSelection.Spec != spec {
		stateUnlock()
		return record.ClaudeModelSelection{}, fmt.Errorf("SESSION_MODEL_SELECTION_PENDING")
	}
	intent := *state.ModelSelection
	knownBinding := state.Binding
	previousModels := []string{state.ConfiguredModel(), state.ClaudeTranscriptModel(), intent.Current.Display, intent.Current.NativeID}
	var repairAnchor *record.ClaudeModelAnchor
	if spec.ObservedNativeModel != "" {
		previousModels = []string{spec.ObservedNativeModel}
		repairAnchor = &intent.Anchor
	}
	stateUnlock()

	var actionErr error
	if !observe {
		var resume *record.ClaudeModelAnchor
		if !start {
			resume = &intent.Anchor
		}
		actionErr = s.operateClaudePicker(ctx, knownBinding, intent.Target, resume, repairAnchor)
		if !errors.Is(actionErr, claudePickerNotOpened) {
			wait, cancel := context.WithTimeout(ctx, 2*time.Second)
			waitForClaudeModelProof(wait, knownBinding, intent, previousModels)
			cancel()
		}
	}
	stateUnlock, err = journal.Lock(stateLockPath)
	if err != nil {
		return record.ClaudeModelSelection{}, err
	}
	defer stateUnlock()
	actual, err := s.Host.PaneBinding(binding.ID, false)
	if err != nil || journal.Read(statePath, &state) != nil || state.ModelSelection == nil || *state.ModelSelection != intent ||
		!reflect.DeepEqual(knownBinding, state.Binding) || !ClaudeModelSelectionReady(actual, state, spec) ||
		state.CompletedKey != intent.CompletedKey || state.TurnID != intent.TurnID {
		return record.ClaudeModelSelection{}, fmt.Errorf("SESSION_MODEL_SELECTION_UNCONFIRMED")
	}
	if errors.Is(actionErr, claudePickerNotOpened) {
		state.ModelSelection = nil
		if err = journal.Write(statePath, state); err != nil {
			return record.ClaudeModelSelection{}, err
		}
		return record.ClaudeModelSelection{}, claudePickerNotOpened
	}
	if observe && !process.Stopped(actual) {
		return record.ClaudeModelSelection{}, fmt.Errorf("SESSION_MODEL_SELECTION_UNCONFIRMED")
	}
	if settings := readClaudeModelSettings(state.Binding); settings == nil || claudeSettingsHash(settings) != intent.SettingsHash {
		return record.ClaudeModelSelection{}, fmt.Errorf("SESSION_MODEL_SELECTION_UNCONFIRMED")
	}
	proof, proven := claudeSessionModelProof(state.Binding, intent.Anchor, []string{intent.Target.Display, intent.Target.NativeID})
	if !proven {
		appendix := ClaudeModelAppend(state.Binding, intent.Anchor)
		command, unchanged := claudeUnchangedModelProof(appendix, state.Binding, previousModels...)
		if !unchanged {
			return record.ClaudeModelSelection{}, fmt.Errorf("SESSION_MODEL_SELECTION_UNCONFIRMED")
		}
		digest := sha256.Sum256(appendix)
		rejection := claudeModelRejection{Spec: spec, CommandID: command, SourceDigest: hex.EncodeToString(digest[:])}
		if err := journal.Write(rejectionPath, rejection); err != nil {
			return record.ClaudeModelSelection{}, err
		}
		return record.ClaudeModelSelection{}, clearUnchangedModelSelection(statePath, state, spec)
	}
	if err = ctx.Err(); err != nil {
		return record.ClaudeModelSelection{}, err
	}
	prior = record.ClaudeModelSelection{ModelSelectionSpec: spec, SessionID: binding.ID, ProviderID: state.Binding.ProviderID, Proof: proof, SelectedMS: time.Now().UnixMilli(), NativeID: intent.Target.NativeID, NativeDisplay: intent.Target.Display}
	state.SelectedModel, state.ModelSelection, state.State = &prior, nil, "idle"
	if err = journal.Write(statePath, state); err != nil {
		return record.ClaudeModelSelection{}, err
	}
	return prior, s.Host.WriteExecutionReceipt(dir, prior)
}

func clearUnchangedModelSelection(path string, state record.Lifecycle, spec record.ModelSelectionSpec) error {
	if state.ModelSelection != nil && state.ModelSelection.Spec == spec {
		state.ModelSelection = nil
		if err := journal.Write(path, state); err != nil {
			return err
		}
	}
	return claudePickerTargetUnconfirmed
}

func waitForClaudeModelProof(ctx context.Context, binding record.SessionBinding, intent record.ClaudeModelIntent, previousModels []string) {
	tick := time.NewTicker(80 * time.Millisecond)
	defer tick.Stop()
	for {
		appendix := ClaudeModelAppend(binding, intent.Anchor)
		_, selected := claudeSessionModelSuffix(appendix, binding, []string{intent.Target.Display, intent.Target.NativeID})
		_, unchanged := claudeUnchangedModelProof(appendix, binding, previousModels...)
		if (selected || unchanged) && process.Stopped(binding) {
			return
		}
		select {
		case <-ctx.Done():
			return
		case <-tick.C:
		}
	}
}

func ClaudeModelSelectionReady(pane record.SessionBinding, state record.Lifecycle, spec record.ModelSelectionSpec) bool {
	binding := state.Binding
	validState := state.State == "idle" || (state.State == "unknown" && spec.ObservedNativeModel != "")
	return state.Executor == "claude" && validState && state.CompletedKey != "" && state.LaunchKey == "" &&
		state.ProviderConflict == nil && state.UnknownReason == "" && !state.EndedIdle && len(state.Tools) == 0 &&
		pane.ResourceID() == binding.ResourceID() && pane.PID == binding.PID && pane.Directory == binding.Directory &&
		pane.HostProof == binding.HostProof && pane.DirectoryProof == binding.DirectoryProof && ClaudeCapabilityProcess(binding) &&
		binding.ProviderHomeProof != "" && binding.ProviderHomeProof == agentlifecycle.DirectoryProof(binding.ProviderHome) && process.Stopped(binding)
}

func readClaudeModelSettings(binding record.SessionBinding) []byte {
	file, err := fsguard.OpenReadNoFollow(filepath.Join(binding.ProviderHome, "settings.json"))
	if err != nil {
		return nil
	}
	defer file.Close()
	const limit = 1 << 20
	info, err := file.Stat()
	if err != nil || !info.Mode().IsRegular() || !fsguard.OwnedByCurrentUser(info) || info.Mode().Perm()&0022 != 0 || info.Size() > limit {
		return nil
	}
	data, err := io.ReadAll(io.LimitReader(file, limit+1))
	if err != nil || int64(len(data)) != info.Size() {
		return nil
	}
	if after, err := os.Lstat(file.Name()); err != nil || !sameClaudeInputFile(info, after) {
		return nil
	}
	return data
}

func claudeSettingsHash(data []byte) string {
	digest := sha256.Sum256(data)
	return hex.EncodeToString(digest[:])
}
