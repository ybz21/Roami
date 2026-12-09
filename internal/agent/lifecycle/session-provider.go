package agentlifecycle

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strconv"
	"strings"

	"github.com/ybz21/Roami/internal/agent/mcode"
	"github.com/ybz21/Roami/internal/session/backend"
	sessionrecovery "github.com/ybz21/Roami/internal/session/recovery"
)

func SessionResourceID(name, process, created, server, pane string) string {
	return sessionrecovery.IdentityHash(strings.Join([]string{name, process, created, server, pane}, "\x00"))
}

type providerBinding struct {
	Name                 string         `json:"name"`
	NativeProcess        string         `json:"nativeProcessIdentity"`
	Created              string         `json:"created"`
	Server               string         `json:"server"`
	Pane                 string         `json:"pane"`
	PID                  int            `json:"pid"`
	Directory            string         `json:"directory"`
	ProviderID           string         `json:"providerConversationId"`
	HostProof            string         `json:"hostProof"`
	DirectoryProof       string         `json:"directoryProof"`
	ProviderHome         string         `json:"providerHome"`
	ProviderHomeProof    string         `json:"providerHomeProof"`
	Processes            map[int]string `json:"processes"`
	ForeignProcesses     map[int]string `json:"foreignProcesses"`
	Scope                string         `json:"scope"`
	ProviderHomeExplicit *bool          `json:"providerHomeExplicit"`
	ID                   string         `json:"id"`
}

// TranscriptBinding carries the identity-verified conversation and profile home for a managed session.
type TranscriptBinding struct {
	ProviderID   string
	ProviderHome string
	MCodeProcess mcode.PaneProcessProof
}

// SessionProvider reads the existing binding for a ready managed run.
func SessionProvider(root string, observed sessionbackend.SessionState, executor string) (string, bool, error) {
	binding, managed, err := sessionProvider(root, observed, executor, true)
	return binding.ProviderID, managed, err
}

// SessionTranscriptProvider reads an identity-verified binding even when execution is uncertain.
func SessionTranscriptProvider(root string, observed sessionbackend.SessionState, executor string) (string, bool, error) {
	binding, managed, err := sessionProvider(root, observed, executor, false)
	return binding.ProviderID, managed, err
}

// SessionTranscriptBinding reads both the identity-verified provider ID and bound ProviderHome.
func SessionTranscriptBinding(root string, observed sessionbackend.SessionState, executor string) (TranscriptBinding, bool, error) {
	return sessionProvider(root, observed, executor, false)
}

func sessionProvider(root string, observed sessionbackend.SessionState, executor string, requireReady bool) (TranscriptBinding, bool, error) {
	pane, found := observed.ProcessForPane(observed.ActivePaneID)
	if !found || pane.ProcessID == "" || observed.Status != sessionbackend.StatusAlive || observed.HostInstanceID == "" {
		return TranscriptBinding{}, requireReady, fmt.Errorf("SESSION_PROCESS_OBSERVATION_UNAVAILABLE")
	}
	created := strconv.FormatInt(observed.CreatedAt.UnixNano(), 10)
	key := SessionResourceID(observed.SessionID, pane.ProcessID, created, observed.HostInstanceID, pane.PaneID)
	data, err := os.ReadFile(filepath.Join(root, "agents", "session-lifecycle", key, "state.json"))
	if errors.Is(err, os.ErrNotExist) {
		return TranscriptBinding{}, false, nil
	}
	if err != nil {
		return TranscriptBinding{}, true, err
	}
	var state struct {
		Executor         string          `json:"executor"`
		State            string          `json:"state"`
		Binding          providerBinding `json:"binding"`
		ProviderConflict *struct{}       `json:"providerConflict"`
		InitialLaunch    bool            `json:"initialLaunch"`
		Structured       bool            `json:"structured"`
	}
	if err := json.Unmarshal(data, &state); err != nil {
		return TranscriptBinding{}, true, err
	}
	directory, err := filepath.EvalSymlinks(observed.Cwd)
	if err != nil {
		return TranscriptBinding{}, true, err
	}
	b := state.Binding
	if state.Executor != executor || SessionResourceID(b.Name, b.NativeProcess, b.Created, b.Server, b.Pane) != key ||
		b.PID != pane.PID || b.Directory != directory || b.HostProof == "" || b.HostProof != HostProof() ||
		b.DirectoryProof == "" || b.DirectoryProof != DirectoryProof(directory) {
		return TranscriptBinding{}, true, fmt.Errorf("SESSION_PROVIDER_IDENTITY_CHANGED")
	}
	if executor == "pi" || executor == "mcode" || b.ProviderHome != "" {
		if b.ProviderHome == "" || !filepath.IsAbs(b.ProviderHome) || b.ProviderHomeProof == "" || b.ProviderHomeProof != DirectoryProof(b.ProviderHome) {
			return TranscriptBinding{}, true, fmt.Errorf("SESSION_PROVIDER_IDENTITY_CHANGED")
		}
		canonicalHome, homeErr := filepath.EvalSymlinks(b.ProviderHome)
		if homeErr != nil || filepath.Clean(canonicalHome) != filepath.Clean(b.ProviderHome) {
			return TranscriptBinding{}, true, fmt.Errorf("SESSION_PROVIDER_IDENTITY_CHANGED")
		}
	}
	if requireReady && (b.ProviderID == "" || state.State != "idle" && state.State != "busy" && state.State != "submitting") {
		return TranscriptBinding{}, true, fmt.Errorf("SESSION_PROVIDER_UNAVAILABLE")
	}
	if prefix := "linux:" + strconv.Itoa(pane.PID) + ":"; strings.HasPrefix(pane.ProcessID, prefix) {
		if token := b.Processes[pane.PID]; token == "" || token != strings.TrimPrefix(pane.ProcessID, prefix) {
			return TranscriptBinding{}, true, fmt.Errorf("SESSION_PROCESS_IDENTITY_CHANGED")
		}
	}
	result := TranscriptBinding{ProviderID: b.ProviderID, ProviderHome: b.ProviderHome}
	if executor == "mcode" {
		token := b.Processes[pane.PID]
		if state.ProviderConflict != nil || state.InitialLaunch || state.Structured || !mcode.ValidConversationID(b.ProviderID) ||
			b.ID != observed.SessionID || b.NativeProcess != "linux:"+strconv.Itoa(pane.PID)+":"+token ||
			b.ProviderHomeExplicit == nil || !*b.ProviderHomeExplicit ||
			b.Scope == "" || token == "" || b.ForeignProcesses[pane.PID] == token {
			return TranscriptBinding{}, true, fmt.Errorf("SESSION_PROVIDER_IDENTITY_CHANGED")
		}
		result.MCodeProcess = mcode.PaneProcessProof{RootPID: b.PID, Scope: b.Scope, Processes: b.Processes, ForeignProcesses: b.ForeignProcesses}
	}
	return result, true, nil
}
