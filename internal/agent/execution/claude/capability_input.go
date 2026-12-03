package claude

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"reflect"
	"regexp"
	"strings"

	"github.com/ybz21/Roami/internal/agent/execution/process"
	"github.com/ybz21/Roami/internal/agent/execution/record"
	agentlifecycle "github.com/ybz21/Roami/internal/agent/lifecycle"
	"github.com/ybz21/Roami/internal/fsguard"
)

var (
	claudeCapabilityName    = regexp.MustCompile("^[A-Za-z][A-Za-z0-9_-]{0,127}$")
	claudeCapabilityRequest = regexp.MustCompile("^[A-Za-z0-9_-]{1,100}$")
)

// Read only the active, already-bound Main launch. No provider data is returned verbatim.
func (s Session) ClaudeCapabilityInput(key, capability, request string) (*ClaudeModelInputEvidence, error) {
	unavailable := fmt.Errorf("NATIVE_CAPABILITY_INPUT_UNCONFIRMED")
	if !strings.HasPrefix(key, "project-main:") || !claudeCapabilityName.MatchString(capability) || !claudeCapabilityRequest.MatchString(request) {
		return nil, unavailable
	}
	dir, err := s.Host.Directory(key)
	if err != nil {
		return nil, unavailable
	}
	specPath, receiptPath, resultPath := filepath.Join(dir, "spec.json"), filepath.Join(dir, "receipt.json"), filepath.Join(dir, "result.json")
	specRaw, specErr := os.ReadFile(specPath)
	receiptRaw, receiptErr := os.ReadFile(receiptPath)
	var spec record.Spec
	var receipt record.Receipt
	if specErr != nil || receiptErr != nil || json.Unmarshal(specRaw, &spec) != nil || json.Unmarshal(receiptRaw, &receipt) != nil ||
		spec.Key != key || spec.Executor != "claude" || !spec.Persistent || spec.SessionID == "" || spec.SessionID != receipt.Session ||
		receipt.Binding == nil || receipt.Workspace == nil || receipt.State != "running" && receipt.State != "submitting" {
		return nil, unavailable
	}
	pane, err := s.Host.PaneBinding(receipt.Session, false)
	if err != nil || pane.ResourceID() != receipt.Binding.ResourceID() || pane.Directory != receipt.Workspace.Directory {
		return nil, unavailable
	}
	statePath := filepath.Join(s.DataDir, "agents", "session-lifecycle", pane.ResourceID(), "state.json")
	stateRaw, err := os.ReadFile(statePath)
	var state record.Lifecycle
	if err != nil || json.Unmarshal(stateRaw, &state) != nil || !claudeCapabilityActive(key, dir, spec, receipt, state, pane) ||
		s.Host.PreparedContinuation(spec, state) != nil || !ClaudeCapabilityProcess(state.Binding) {
		return nil, unavailable
	}
	if _, err = os.Lstat(resultPath); !errors.Is(err, os.ErrNotExist) {
		return nil, unavailable
	}
	input := readClaudeCapabilityInput(state.Binding, state.TurnID, state.PromptHash, capability, request)
	if input == nil {
		return nil, unavailable
	}
	after, err := s.Host.PaneBinding(receipt.Session, false)
	if err != nil || !reflect.DeepEqual(pane, after) || !ClaudeCapabilityProcess(state.Binding) {
		return nil, unavailable
	}
	for path, before := range map[string][]byte{statePath: stateRaw, specPath: specRaw, receiptPath: receiptRaw} {
		raw, err := os.ReadFile(path)
		if err != nil || !bytes.Equal(before, raw) {
			return nil, unavailable
		}
	}
	if _, err = os.Lstat(resultPath); !errors.Is(err, os.ErrNotExist) {
		return nil, unavailable
	}
	return input, nil
}

func claudeCapabilityActive(key, dir string, spec record.Spec, receipt record.Receipt, state record.Lifecycle, pane record.SessionBinding) bool {
	binding := state.Binding
	return state.State == "busy" && state.Executor == "claude" && !state.EndedIdle && !state.InitialLaunch && !state.Structured &&
		state.ProviderConflict == nil && state.UnknownReason == "" && state.TurnID != "" && state.LaunchKey == key &&
		state.PromptHash == record.Hash(record.SessionPrompt(dir, spec)) && record.SamePreparedProvider(*receipt.Binding, binding) &&
		pane.ResourceID() == binding.ResourceID() && pane.PID == binding.PID && pane.Directory == binding.Directory &&
		pane.HostProof == binding.HostProof && pane.DirectoryProof == binding.DirectoryProof &&
		binding.ProviderHomeProof != "" && binding.ProviderHomeProof == agentlifecycle.DirectoryProof(binding.ProviderHome)
}

func ClaudeCapabilityProcess(binding record.SessionBinding) bool {
	snapshot, scope, _, err := process.PaneSnapshot(binding.PID)
	return err == nil && scope != "" && scope == binding.Scope && snapshot[binding.PID].Token != "" &&
		snapshot[binding.PID].Token == binding.Processes[binding.PID]
}

func readClaudeCapabilityInput(binding record.SessionBinding, turn, hash, capability, request string) *ClaudeModelInputEvidence {
	path, info := ownedClaudeTranscriptPath(binding)
	if info == nil {
		return nil
	}
	file, err := fsguard.OpenReadNoFollow(path)
	if err != nil {
		return nil
	}
	defer file.Close()
	if opened, err := file.Stat(); err != nil || !sameClaudeInputFile(info, opened) {
		return nil
	}
	result := claudeModelInput(io.NewSectionReader(file, 0, info.Size()), binding, turn, hash, capability, request)
	if after, err := os.Lstat(path); err != nil || !sameClaudeInputFile(info, after) {
		return nil
	}
	return result
}

func sameClaudeInputFile(before, after os.FileInfo) bool {
	return os.SameFile(before, after) && before.Mode() == after.Mode() && before.Size() == after.Size() &&
		before.ModTime().Equal(after.ModTime())
}
