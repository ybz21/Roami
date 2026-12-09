package mcode

import (
	"context"
	"reflect"

	"github.com/ybz21/Roami/internal/agent/execution/process"
	"github.com/ybz21/Roami/internal/agent/execution/record"
	lifecycle "github.com/ybz21/Roami/internal/agent/lifecycle"
	provider "github.com/ybz21/Roami/internal/agent/mcode"
)

type Host interface {
	Directory(key string) (string, error)
	LockWorkspaceWriter(ctx context.Context, directory string) (string, func(), error)
}

type Session struct {
	Host Host
}

func bindingValid(b record.SessionBinding) bool {
	return b.Name != "" && b.ID != "" && b.Created != "" && b.Server != "" && b.Pane != "" && b.PID > 0 && b.Processes[b.PID] != "" && b.Scope != "" &&
		provider.ValidConversationID(b.ProviderID) && b.HostProof != "" && b.HostProof == lifecycle.HostProof() &&
		b.DirectoryProof != "" && b.DirectoryProof == lifecycle.DirectoryProof(b.Directory) &&
		b.ProviderHomeExplicit != nil && *b.ProviderHomeExplicit &&
		b.ProviderHome != "" && b.ProviderHomeProof != "" && b.ProviderHomeProof == lifecycle.DirectoryProof(b.ProviderHome)
}

func bindingsMatch(a, b record.SessionBinding) bool {
	return bindingValid(a) && reflect.DeepEqual(a, b)
}

func liveStore(b record.SessionBinding) bool {
	snapshot, scope, peers, err := process.PaneSnapshot(b.PID)
	if err != nil || scope != b.Scope || peers[b.PID] != b.Processes[b.PID] {
		return false
	}
	found := false
	for pid, token := range process.Descendants(snapshot, b.PID) {
		if peers[pid] != token {
			continue
		}
		if provider.MatchesProcess(provider.ProcessArgv(pid)) {
			if found || !provider.LiveStore(pid, b.ProviderHome) {
				return false
			}
			found = true
		}
	}
	return found
}

func Observe(b record.SessionBinding, turn, promptHash string) (provider.Turn, bool) {
	if !bindingValid(b) || !provider.ValidTurnID(turn) || promptHash == "" {
		return provider.Turn{}, false
	}
	outcome, err := provider.ObserveTurn(b.ProviderHome, b.ProviderID, b.Directory, turn)
	return outcome, err == nil && record.Hash(outcome.Prompt) == promptHash
}
