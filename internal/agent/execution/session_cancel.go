package agentexecution

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"time"

	"github.com/ybz21/Roami/internal/agent/execution/journal"
	"github.com/ybz21/Roami/internal/agent/execution/process"
	"github.com/ybz21/Roami/internal/agent/execution/record"
)

func (s Service) cancelSession(key string, status Status) (Status, error) {
	dir, _ := s.directory(key)
	// Serialize cancel.json publication against terminal result publication via leaf cancel.lock.
	cancelUnlock, err := journal.Lock(filepath.Join(dir, "cancel.lock"))
	if err != nil {
		return status, err
	}
	var existing Result
	if readErr := journal.Read(filepath.Join(dir, "result.json"), &existing); readErr == nil {
		cancelUnlock()
		status.State, status.Result = existing.State, &existing
		return status, nil
	} else if !errors.Is(readErr, os.ErrNotExist) {
		cancelUnlock()
		return status, readErr
	}
	if err := journal.Write(filepath.Join(dir, "cancel.json"), map[string]bool{"cancel": true}); err != nil {
		cancelUnlock()
		return status, err
	}
	cancelUnlock()
	if status.State == "unknown" {
		if adapter, ok := s.adapterForKey(key); ok {
			if reconciler, ok := adapter.(ExtendedReconciler); ok {
				if cancelled, handled, err := reconciler.CancelRejected(s, key, status); handled || err != nil {
					return cancelled, err
				}
			}
		}
	}
	// An elapsed observation deadline does not make the still-bound turn uninterruptible.
	expired := status.State == "unknown" && status.ObservationErrorCode == "EXECUTION_DEADLINE"
	if status.State != "running" && status.State != "cancelling" && !expired {
		return status, nil
	}
	status.State, status.ObservationErrorCode = "cancelling", ""
	binding, err := s.paneBinding(status.Binding.Name, false)
	if err != nil || binding.ResourceID() != status.Binding.ResourceID() || binding.PID != status.Binding.PID || binding.Directory != status.Binding.Directory {
		status.State, status.ObservationErrorCode = "unknown", "SESSION_BINDING_UNAVAILABLE"
		return status, nil
	}
	path, err := s.lifecycleFile(binding)
	if err != nil {
		return status, err
	}
	unlock, err := journal.Lock(filepath.Join(filepath.Dir(path), "state.lock"))
	if err != nil {
		return status, err
	}
	defer unlock()
	var state record.Lifecycle
	var spec Spec
	if journal.Read(path, &state) != nil || journal.Read(filepath.Join(dir, "spec.json"), &spec) != nil {
		status.State, status.ObservationErrorCode = "unknown", "SESSION_LIFECYCLE_UNAVAILABLE"
		return status, nil
	}
	if state.Structured {
		return status, nil
	}
	if !supportsResidentTUI(spec.Executor) {
		return status, nil
	}
	if state.LaunchKey != key || state.State != "busy" || state.TurnID == "" || state.Executor != spec.Executor || state.Binding.ProviderID != status.Binding.ProviderID || state.Binding.ResourceID() != binding.ResourceID() || state.Binding.PID != binding.PID || state.Binding.Directory != binding.Directory || record.Hash(record.SessionPrompt(dir, spec)) != state.PromptHash {
		status.State, status.ObservationErrorCode = "unknown", "SESSION_BINDING_CONFLICT"
		return status, nil
	}
	processes, scope, scoped, err := process.PaneSnapshot(binding.PID)
	if err != nil || scope != state.Binding.Scope || state.Binding.Processes[binding.PID] == "" || processes[binding.PID].Token != state.Binding.Processes[binding.PID] {
		status.State, status.ObservationErrorCode = "unknown", "SESSION_PROCESS_OBSERVATION_UNAVAILABLE"
		return status, nil
	}
	current, err := s.paneBinding(binding.Name, false)
	if err != nil || current.ResourceID() != binding.ResourceID() || current.PID != binding.PID || current.Directory != binding.Directory {
		status.State, status.ObservationErrorCode = "unknown", "SESSION_BINDING_UNAVAILABLE"
		return status, nil
	}
	intent := record.Interrupt{ResourceID: binding.ResourceID(), ProviderID: state.Binding.ProviderID, TurnID: state.TurnID, PromptHash: state.PromptHash, CreatedMS: time.Now().UnixMilli()}
	interruptPath := filepath.Join(dir, "interrupt-request.json")
	var previous record.Interrupt
	if err = journal.Read(interruptPath, &previous); err == nil {
		if previous.ResourceID != intent.ResourceID || previous.ProviderID != intent.ProviderID || previous.TurnID != intent.TurnID || previous.PromptHash != intent.PromptHash {
			return status, fmt.Errorf("SESSION_INTERRUPT_CONFLICT")
		}
		if !previous.Delivered {
			status.ObservationErrorCode = "SESSION_INTERRUPT_UNKNOWN"
		} else if len(previous.Tools) > 0 && !previous.ToolSignalsDelivered {
			status.ObservationErrorCode = "SESSION_TOOL_INTERRUPT_UNKNOWN"
		}
		return status, nil
	} else if !errors.Is(err, os.ErrNotExist) {
		return status, err
	}
	intent.Tools = process.CaptureTools(*status.Binding, processes, scoped)
	// Journal before input: an uncertain delivery must never hit a later reused turn.
	if err = journal.Write(interruptPath, intent); err != nil {
		return status, err
	}
	if err = s.sendExecutionKeys(binding, "Escape"); err != nil {
		status.ObservationErrorCode = "SESSION_INTERRUPT_UNKNOWN"
		return status, nil
	}
	intent.Delivered = true
	if err = journal.Write(interruptPath, intent); err != nil {
		return status, err
	}
	if err = process.SignalTools(*status.Binding, intent.Tools); err != nil {
		status.ObservationErrorCode = "SESSION_TOOL_INTERRUPT_UNKNOWN"
		return status, nil
	}
	intent.ToolSignalsDelivered = true
	if err = journal.Write(interruptPath, intent); err != nil {
		return status, err
	}
	return status, nil
}
