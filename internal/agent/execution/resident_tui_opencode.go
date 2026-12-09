package agentexecution

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"sync"

	"github.com/ybz21/Roami/internal/agent"
	"github.com/ybz21/Roami/internal/agent/execution/opencode"
	"github.com/ybz21/Roami/internal/agent/execution/record"
	agentlifecycle "github.com/ybz21/Roami/internal/agent/lifecycle"
	"github.com/ybz21/Roami/internal/cli/spawn"
	metadb "github.com/ybz21/Roami/internal/storage"
	runtime "github.com/ybz21/Roami/internal/terminal/tmux"
)

type opencodeResidentTUIAdapter struct{}

var (
	_ ResidentTUIAdapter           = opencodeResidentTUIAdapter{}
	_ EventConversationIDValidator = opencodeResidentTUIAdapter{}
)

func init() {
	mustRegisterResidentTUIAdapter(opencodeResidentTUIAdapter{})
}

type openCodePreparedKey struct {
	workdir     string
	sessionUUID string
}

var (
	openCodePreparedMu    sync.RWMutex
	openCodePreparedOrder []openCodePreparedKey
	openCodePreparedMap   = map[openCodePreparedKey]agentlifecycle.OpenCodePreparedConfig{}
)

const maxCachedOpenCodePrepared = 64

func rememberOpenCodePreparedConfig(workdir, sessionUUID string, cfg agentlifecycle.OpenCodePreparedConfig) {
	key := openCodePreparedKey{workdir: workdir, sessionUUID: sessionUUID}
	openCodePreparedMu.Lock()
	defer openCodePreparedMu.Unlock()
	if _, exists := openCodePreparedMap[key]; !exists {
		if len(openCodePreparedOrder) >= maxCachedOpenCodePrepared {
			evict := openCodePreparedOrder[0]
			openCodePreparedOrder = openCodePreparedOrder[1:]
			delete(openCodePreparedMap, evict)
		}
		openCodePreparedOrder = append(openCodePreparedOrder, key)
	}
	openCodePreparedMap[key] = cfg
}

func lookupOpenCodePreparedConfig(workdir, sessionUUID string) (agentlifecycle.OpenCodePreparedConfig, bool) {
	openCodePreparedMu.RLock()
	defer openCodePreparedMu.RUnlock()
	if cfg, ok := openCodePreparedMap[openCodePreparedKey{workdir: workdir, sessionUUID: sessionUUID}]; ok {
		return cfg, true
	}
	if sessionUUID != "" {
		if cfg, ok := openCodePreparedMap[openCodePreparedKey{workdir: workdir}]; ok {
			return cfg, true
		}
	}
	return agentlifecycle.OpenCodePreparedConfig{}, false
}

func (s Service) opencode() opencode.Session {
	return opencode.Session{Host: providerHost{s}, HomeDir: s.Runtime.HomeDir, DataDir: s.Runtime.DataDir}
}

func (opencodeResidentTUIAdapter) Kind() string              { return "opencode" }
func (opencodeResidentTUIAdapter) SupportsResidentTUI() bool { return true }
func (opencodeResidentTUIAdapter) HomeProfile() (string, string) {
	return "XDG_DATA_HOME", filepath.Join(".local", "share")
}

func (opencodeResidentTUIAdapter) HookConfig(executable string) (map[string]any, error) {
	return agentlifecycle.OpenCodeHookConfiguration(executable)
}

func (opencodeResidentTUIAdapter) PrepareInteractive(rt runtime.Runtime, ac spawn.AgentConfig) (prepared spawn.AgentConfig, hasLifecycleHooks bool, err error) {
	prepared, err = ac.PrepareInteractive(rt)
	if err != nil || !prepared.HasLifecycleHooks() {
		return prepared, false, err
	}
	executable, err := os.Executable()
	if err != nil {
		return prepared, false, err
	}
	paths, err := metadb.ResolvePaths(rt.HomeDir, rt.DataDir)
	if err != nil {
		return prepared, false, err
	}
	cfg, err := agentlifecycle.OpenCodePreparedConfigFor(agentlifecycle.SessionOptions{
		Executable: executable, Directory: prepared.Workdir,
		HomeDir: paths.Home, DataDir: paths.Data, DatabaseDir: paths.Database, BackupDir: paths.Backup,
	})
	if err != nil {
		return prepared, false, err
	}
	rememberOpenCodePreparedConfig(prepared.Workdir, prepared.SessionUUID, cfg)
	return prepared, true, nil
}

func (opencodeResidentTUIAdapter) BuildLaunch(ac spawn.AgentConfig, promptFile string) string {
	return buildOpenCodeResidentCommand(ac, "", promptFile)
}

func (opencodeResidentTUIAdapter) BuildResume(ac spawn.AgentConfig, conversation, promptFile string) string {
	return buildOpenCodeResidentCommand(ac, conversation, promptFile)
}

func buildOpenCodeResidentCommand(ac spawn.AgentConfig, conversation, promptFile string) string {
	bin := "opencode"
	if resolved, err := agent.ResolveBinary("opencode"); err == nil && resolved != "" {
		bin = resolved
	}
	var configContent string
	if ac.HasLifecycleHooks() {
		if cfg, ok := lookupOpenCodePreparedConfig(ac.Workdir, ac.SessionUUID); ok {
			if encoded, err := cfg.ConfigContent(ac.Model); err == nil {
				configContent = encoded
			}
		}
	}
	// Root `opencode` rejects `--model`; model selection is supplied via OPENCODE_CONFIG_CONTENT.
	if configContent == "" && ac.Model != "" {
		if encoded, err := json.Marshal(map[string]any{"model": ac.Model}); err == nil {
			configContent = string(encoded)
		}
	}

	var b strings.Builder
	b.WriteString("cd ")
	b.WriteString(quote(ac.Workdir))
	b.WriteString(" && ")
	if configContent != "" {
		b.WriteString("OPENCODE_CONFIG_CONTENT=")
		b.WriteString(quote(configContent))
		b.WriteByte(' ')
	}
	b.WriteString(quote(bin))
	b.WriteString(" --standalone")
	if ac.Permission == "auto" || ac.Permission == "dangerously-skip-permissions" {
		b.WriteString(" --auto")
	}
	if conversation != "" {
		b.WriteString(" --session ")
		b.WriteString(quote(conversation))
	}
	b.WriteString(` --prompt "$(cat `)
	b.WriteString(quote(promptFile))
	b.WriteString(`)"`)
	return b.String()
}

func (opencodeResidentTUIAdapter) NormalizeEvent(event SessionEvent) (SessionEvent, bool, bool) {
	if event.Hook == "PostToolUseFailure" {
		event.Hook = "PostToolUse"
	}
	switch {
	case event.Type == "opencode.execution.succeeded" || event.Hook == "Stop":
		if event.LastAssistant == "" && event.StopAssistant != "" {
			event.LastAssistant = event.StopAssistant
		}
		return event, true, false
	case event.Type == "opencode.execution.failed" || event.Type == "opencode.execution.interrupted":
		event.Hook = "Interrupt"
		return event, false, false
	default:
		return event, false, false
	}
}

func (opencodeResidentTUIAdapter) PromptHash(prompt, _ string) string {
	return record.Hash(prompt)
}

func (opencodeResidentTUIAdapter) ValidConversationID(id string) bool {
	return agent.ValidOpenCodeConversationID(id)
}

func (opencodeResidentTUIAdapter) ValidEventConversationID(id string) bool {
	return agent.ValidOpenCodeConversationID(id)
}

func (opencodeResidentTUIAdapter) StrictInitialBinding() bool      { return true }
func (opencodeResidentTUIAdapter) AllowsRecoveryModelChange() bool { return false }

func (opencodeResidentTUIAdapter) VerifyRecoveryTranscript(_ Service, check RecoveryTranscriptCheck) bool {
	if check.Receipt.Binding == nil {
		return false
	}
	outcome, _ := opencode.ObservedOutcome(*check.Receipt.Binding, check.Lifecycle.TurnID, check.Lifecycle.PromptHash, check.Result.State == "cancelled")
	if outcome == nil {
		return false
	}
	switch check.Result.State {
	case "succeeded", "failed", "cancelled":
		return outcome.State == check.Result.State
	default:
		return false
	}
}

func (opencodeResidentTUIAdapter) StoppedTranscriptTail(binding SessionBinding) (record.TranscriptTail, error) {
	return opencode.TranscriptTail(binding)
}

func (opencodeResidentTUIAdapter) ReconcileStatus(s Service, key string, status Status, state *record.Lifecycle, statePath string) (Status, bool, error) {
	return s.opencode().ReconcileCompletion(key, status, state, statePath)
}

func (opencodeResidentTUIAdapter) ReconcileSession(ctx context.Context, s Service, req SessionReconciliationRequest) (Status, error) {
	return s.opencode().Reconcile(ctx, req.Key, req.Dir, req.StatePath, req.Spec, req.Receipt, req.Binding, req.State, req.Previous, req.HasResult)
}
