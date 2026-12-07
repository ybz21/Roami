package agentexecution

import (
	"context"
	"fmt"
	"io"
	"path/filepath"
	"time"

	"github.com/ybz21/Roami/internal/agent/execution/journal"
	"github.com/ybz21/Roami/internal/agent/execution/process"
	"github.com/ybz21/Roami/internal/agent/execution/record"
	"github.com/ybz21/Roami/internal/agent/execution/structured"
	sessmeta "github.com/ybz21/Roami/internal/session/store"
)

// A resident controller owns the pane; each native JSON turn resumes its exact provider session.
func (s Service) runStructuredSession(ctx context.Context, dir string, initial Spec, stdout, stderr io.Writer) error {
	var receipt Receipt
	if err := journal.Read(filepath.Join(dir, "receipt.json"), &receipt); err != nil {
		return err
	}
	if receipt.Workspace == nil || receipt.Session == "" {
		return s.failPersistent(dir, fmt.Errorf("SESSION_WORKSPACE_REQUIRED"))
	}
	binding, err := s.paneBinding(receipt.Session, false)
	if err != nil {
		return err
	}
	path, err := s.lifecycleFile(binding)
	if err != nil {
		return err
	}
	state := record.Lifecycle{Structured: true, Model: initial.Model, Permission: initial.Permission, Binding: binding, Executor: initial.Executor, State: "submitting", LaunchKey: initial.Key, Tools: map[string]bool{}, UpdatedMS: time.Now().UnixMilli()}
	if err = s.bindInitialSession(dir, &state, binding, ""); err != nil {
		return err
	}
	unlock, err := journal.Lock(filepath.Join(filepath.Dir(path), "state.lock"))
	if err != nil {
		return err
	}
	err = journal.Write(path, state)
	unlock()
	if err != nil {
		return err
	}
	fmt.Fprintln(stdout, "Roami: managed task session. Continue using the task conversation.")
	current := initial.Key
	ticker := time.NewTicker(500 * time.Millisecond)
	defer ticker.Stop()
	for {
		if current != "" {
			if err = s.structuredTurn(ctx, path, current, current == initial.Key, stdout, stderr); err != nil {
				return err
			}
			fmt.Fprintln(stdout, "\nRoami: turn finished; continue from the task conversation.")
		}
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-ticker.C:
		}
		var next record.Lifecycle
		if err = journal.Read(path, &next); err != nil {
			return err
		}
		current = ""
		if next.State == "submitting" && next.LaunchKey != "" {
			current = next.LaunchKey
		}
	}
}

func (s Service) structuredTurn(ctx context.Context, path, key string, initial bool, stdout, stderr io.Writer) error {
	dir, err := s.directory(key)
	if err != nil {
		return err
	}
	unlock, err := journal.Lock(filepath.Join(filepath.Dir(path), "state.lock"))
	if err != nil {
		return err
	}
	var state record.Lifecycle
	var spec Spec
	var receipt Receipt
	if journal.Read(path, &state) != nil || !state.Structured || state.State != "submitting" || state.LaunchKey != key || journal.Read(filepath.Join(dir, "spec.json"), &spec) != nil || spec.Executor != state.Executor || journal.Read(filepath.Join(dir, "receipt.json"), &receipt) != nil {
		unlock()
		return fmt.Errorf("SESSION_BINDING_CONFLICT")
	}
	if !initial {
		if err = markStructuredStarted(dir); err != nil {
			unlock()
			return err
		}
	}
	state.State = "busy"
	state.UpdatedMS = time.Now().UnixMilli()
	err = journal.Write(path, state)
	unlock()
	if err != nil {
		return err
	}
	var lease func()
	if initial {
		lease, err = s.claimWorkspace(ctx, state.Binding.Directory, key)
	} else {
		// The submitting request reserved this writer fence before publishing its mailbox entry.
		var root string
		root, lease, err = s.lockWorkspaceWriter(ctx, state.Binding.Directory)
		if err == nil {
			var writer struct {
				Key string `json:"key"`
			}
			if journal.Read(filepath.Join(root, "writer.json"), &writer) != nil || writer.Key != key {
				lease()
				return fmt.Errorf("WORKSPACE_OUTCOME_UNKNOWN")
			}
		}
	}
	if err != nil {
		return s.failWorkspaceClaim(dir, err)
	}
	defer lease()
	spec.Model, spec.Permission = state.Model, state.Permission
	result, provider := structured.Run(ctx, dir, spec, receipt, state.Binding.ProviderID, stdout, stderr)
	// Completion includes an exit and absence of writers outside the original pane baseline.
	stopped := false
	for i := 0; i < 20; i++ {
		if process.Stopped(state.Binding) {
			stopped = true
			break
		}
		time.Sleep(50 * time.Millisecond)
	}
	unlock, err = journal.Lock(filepath.Join(filepath.Dir(path), "state.lock"))
	if err != nil {
		return err
	}
	defer unlock()
	var latest record.Lifecycle
	if journal.Read(path, &latest) != nil || latest.LaunchKey != key || latest.Binding.ResourceID() != state.Binding.ResourceID() || latest.Binding.ProviderID != state.Binding.ProviderID {
		return fmt.Errorf("SESSION_BINDING_CONFLICT")
	}
	if !stopped {
		latest.State = "unknown"
		latest.UpdatedMS = time.Now().UnixMilli()
		if err = journal.Write(path, latest); err != nil {
			return err
		}
		return fmt.Errorf("SESSION_PROCESS_STOP_UNCONFIRMED")
	}
	if provider != "" {
		latest.Binding.ProviderID = provider
	}
	receipt.Binding = &latest.Binding
	if err = s.writeExecutionReceipt(dir, receipt); err != nil {
		return err
	}
	result.InputStopped = &stopped
	// Structured success has a validated provider outcome after all worker processes stopped.
	if result.State == "succeeded" && provider != "" {
		result.OutcomeKnown = &stopped
		latest.CompletedKey = key
	} else {
		latest.CompletedKey = ""
	}
	if err = journal.Write(filepath.Join(dir, "result.json"), result); err != nil {
		return err
	}
	latest.State, latest.LaunchKey = "idle", ""
	latest.UpdatedMS = time.Now().UnixMilli()
	if err = journal.Write(path, latest); err != nil {
		return err
	}
	meta := sessmeta.New(s.Runtime.HomeDir)
	meta.DataDir = s.Runtime.DataDir
	if provider != "" {
		_ = meta.SetAgentSession(latest.Binding.Name, provider)
	}
	return nil
}
