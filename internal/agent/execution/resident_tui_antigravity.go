package agentexecution

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"github.com/ybz21/Roami/internal/agent"
	"github.com/ybz21/Roami/internal/agent/execution/record"
	agentlifecycle "github.com/ybz21/Roami/internal/agent/lifecycle"
	agentstartup "github.com/ybz21/Roami/internal/agent/startup"
	antigravityexec "github.com/ybz21/Roami/internal/agents/antigravity"
	"github.com/ybz21/Roami/internal/cli/spawn"
	runtime "github.com/ybz21/Roami/internal/runtime"
)

type antigravityResidentTUIAdapter struct{}

var (
	_ ResidentTUIAdapter           = antigravityResidentTUIAdapter{}
	_ EventConversationIDValidator = antigravityResidentTUIAdapter{}
)

func init() {
	mustRegisterResidentTUIAdapter(antigravityResidentTUIAdapter{})
}

func (s Service) antigravity() antigravityexec.Session {
	return antigravityexec.Session{Host: providerHost{s}}
}

func (antigravityResidentTUIAdapter) Kind() string              { return "antigravity" }
func (antigravityResidentTUIAdapter) SupportsResidentTUI() bool { return true }

func (antigravityResidentTUIAdapter) HomeProfile() (string, string) {
	return "", filepath.Join(".gemini", "antigravity-cli")
}

func (antigravityResidentTUIAdapter) HookConfig(executable string) (map[string]any, error) {
	return agentlifecycle.AntigravityHookConfiguration(executable)
}

func (antigravityResidentTUIAdapter) PrepareInteractive(rt runtime.Runtime, ac spawn.AgentConfig) (prepared spawn.AgentConfig, hasLifecycleHooks bool, err error) {
	prepared, err = ac.PrepareInteractive(rt)
	return prepared, prepared.HasLifecycleHooks(), err
}

func (antigravityResidentTUIAdapter) BuildLaunch(ac spawn.AgentConfig, promptFile string) string {
	return buildAntigravityCommand(ac, "", promptFile)
}

func (antigravityResidentTUIAdapter) BuildResume(ac spawn.AgentConfig, conversation, promptFile string) string {
	return buildAntigravityCommand(ac, conversation, promptFile)
}

func (antigravityResidentTUIAdapter) NormalizeEvent(event SessionEvent) (SessionEvent, bool, bool) {
	if event.AgentID != "" {
		return event, false, true
	}
	if event.ProviderID == "" && event.ThreadID != "" {
		event.ProviderID = event.ThreadID
	}
	if event.TurnID == "" {
		if event.PromptID != "" {
			event.TurnID = event.PromptID
		} else if event.NotificationTurn != "" {
			event.TurnID = event.NotificationTurn
		}
	}
	switch event.Hook {
	case "SessionStart", "UserPromptSubmit", "PreToolUse", "PostToolUse", "SessionEnd", "Interrupt":
		return event, false, false
	case "PreInvocation":
		if event.Source == "invocation_followup" {
			return event, false, true
		}
		event.Hook = "UserPromptSubmit"
		return event, false, false
	case "PostInvocation":
		return event, false, true
	case "Stop":
		// Require explicit normal termination reason; missing or abnormal reasons fail closed.
		if event.Source != "NO_TOOL_CALL" {
			event.Hook = "Interrupt"
			return event, false, false
		}
		// Explicitly non-idle Stop (background tasks still running) must not complete.
		if len(event.BackgroundTasks) > 0 || event.NotificationType == "not_fully_idle" {
			return event, false, true
		}
		// Missing or non-boolean fullyIdle proof must fail closed rather than silently succeeding.
		if event.NotificationType != "fully_idle" {
			event.Hook = "Interrupt"
			return event, false, false
		}
		if len(event.Inputs) == 0 && event.Prompt != "" {
			event.Inputs = []string{event.Prompt}
		}
		if event.LastAssistant == "" && event.StopAssistant != "" {
			event.LastAssistant = event.StopAssistant
		}
		return event, true, false
	default:
		return event, false, false
	}
}

func (antigravityResidentTUIAdapter) PromptHash(prompt, _ string) string {
	return record.Hash(prompt)
}

func (antigravityResidentTUIAdapter) ValidConversationID(id string) bool {
	return agent.ValidAntigravityConversationID(id)
}

func (antigravityResidentTUIAdapter) ValidEventConversationID(id string) bool {
	return agent.ValidAntigravityConversationID(id)
}

func (antigravityResidentTUIAdapter) StrictInitialBinding() bool      { return false }
func (antigravityResidentTUIAdapter) AllowsRecoveryModelChange() bool { return false }

func (antigravityResidentTUIAdapter) VerifyRecoveryTranscript(_ Service, check RecoveryTranscriptCheck) bool {
	if check.Receipt.Binding == nil {
		return false
	}
	return antigravityexec.VerifyRecoveryTranscript(*check.Receipt.Binding, check.Lifecycle.TurnID, check.Lifecycle.PromptHash, check.Result.State)
}

func (antigravityResidentTUIAdapter) StoppedTranscriptTail(binding SessionBinding) (record.TranscriptTail, error) {
	return antigravityexec.TranscriptTail(binding)
}

func (antigravityResidentTUIAdapter) ReconcileStatus(s Service, key string, status Status, state *record.Lifecycle, statePath string) (Status, bool, error) {
	return s.antigravity().ReconcileCompletion(key, status, state, statePath)
}

func (antigravityResidentTUIAdapter) ReconcileSession(ctx context.Context, s Service, req SessionReconciliationRequest) (Status, error) {
	return s.antigravity().Reconcile(ctx, req.Key, req.Dir, req.StatePath, req.Spec, req.Receipt, req.Binding, req.State, req.Previous, req.HasResult)
}

// buildAntigravityCommand places --prompt-interactive immediately before the prompt file
// so lifecycle flags and --conversation are never consumed as the prompt text, and attaches
// the _antigravity-start --log-file observer relay on interactive TTYs.
func buildAntigravityCommand(ac spawn.AgentConfig, conversation, promptFile string) string {
	raw := ac.InteractiveFromPromptFile(promptFile)
	cdPrefix := "cd " + quote(ac.Workdir) + " && "
	promptSuffix := ` "$(cat ` + quote(promptFile) + `)"`
	if !strings.HasPrefix(raw, cdPrefix) || !strings.HasSuffix(raw, promptSuffix) {
		return raw
	}
	middle := strings.TrimSuffix(strings.TrimPrefix(raw, cdPrefix), promptSuffix)
	envPrefix := spawn.RuntimeMemoryEnvShellPrefix("antigravity")
	hasEnvPrefix := envPrefix != "" && strings.HasPrefix(middle, envPrefix)
	if hasEnvPrefix {
		middle = strings.TrimPrefix(middle, envPrefix)
	}
	before, after, found := strings.Cut(middle, " --prompt-interactive")
	if !found {
		return raw
	}
	invocation := before + after
	if conversation != "" {
		invocation += " --conversation " + quote(conversation)
	}
	invocation += " --prompt-interactive" + promptSuffix

	if meta, ok := antigravityLaunchMetaFromArgs(before + after); ok &&
		filepath.Base(meta.Executable) == "roami" &&
		firstShellTokenBase(before) == "agy" {
		if outcomePath, ok := prepareAntigravityOutcomePath(meta.LockDir); ok {
			deadline := strconv.FormatInt(time.Now().Add(agentstartup.StartupWait).UnixMilli(), 10)
			exportPrefix := ""
			if hasEnvPrefix {
				exportPrefix = spawn.RuntimeMemoryEnvExport("antigravity")
			}
			return cdPrefix + exportPrefix + "if [ -t 0 ]; then exec " + quote(meta.Executable) + " " +
				agentstartup.CommandName + " " + quote(outcomePath) + " " + deadline + " " + invocation +
				"; else exec " + invocation + "; fi"
		}
	}
	if hasEnvPrefix {
		return cdPrefix + envPrefix + invocation
	}
	return cdPrefix + invocation
}

func prepareAntigravityOutcomePath(lockDir string) (string, bool) {
	dir := filepath.Join(lockDir, "antigravity")
	if err := os.MkdirAll(dir, 0700); err != nil {
		return "", false
	}
	var raw [16]byte
	if _, err := rand.Read(raw[:]); err != nil {
		return "", false
	}
	return filepath.Join(dir, hex.EncodeToString(raw[:])), true
}

func antigravityLaunchMetaFromArgs(shellArgs string) (agentlifecycle.AntigravityLaunchMetadata, bool) {
	tokens := parseSingleQuotedTokens(shellArgs)
	for i := 0; i+1 < len(tokens); i++ {
		if tokens[i] != "--add-dir" {
			continue
		}
		if meta, ok := agentlifecycle.ReadAntigravityLaunchMetadata(tokens[i+1]); ok {
			return meta, true
		}
	}
	return agentlifecycle.AntigravityLaunchMetadata{}, false
}

func parseSingleQuotedTokens(s string) []string {
	var tokens []string
	for i := 0; i < len(s); {
		for i < len(s) && s[i] == ' ' {
			i++
		}
		if i >= len(s) || s[i] != '\'' {
			for i < len(s) && s[i] != ' ' {
				i++
			}
			continue
		}
		i++
		var b strings.Builder
		for i < len(s) {
			if s[i] == '\'' {
				if strings.HasPrefix(s[i:], `'\''`) {
					b.WriteByte('\'')
					i += 4
					continue
				}
				i++
				break
			}
			b.WriteByte(s[i])
			i++
		}
		tokens = append(tokens, b.String())
	}
	return tokens
}

func firstShellTokenBase(s string) string {
	s = strings.TrimLeft(s, " ")
	if s == "" {
		return ""
	}
	if s[0] == '\'' {
		tokens := parseSingleQuotedTokens(s)
		if len(tokens) == 0 {
			return ""
		}
		return filepath.Base(tokens[0])
	}
	word, _, _ := strings.Cut(s, " ")
	return filepath.Base(word)
}
