package record

import (
	"encoding/json"
	"path/filepath"
	"reflect"

	"github.com/ybz21/Roami/internal/agent/execution/journal"
	agentlifecycle "github.com/ybz21/Roami/internal/agent/lifecycle"
)

func SamePreparedProvider(a, b SessionBinding) bool {
	if a.PID <= 0 || a.Processes[a.PID] == "" || a.Processes[a.PID] != b.Processes[b.PID] {
		return false
	}
	a.Processes, b.Processes = nil, nil
	a.ForeignProcesses, b.ForeignProcesses = nil, nil
	return reflect.DeepEqual(a, b)
}

func PreparedModelOrigin(spec Spec, receipt Receipt) bool {
	if spec.Model == "" {
		return false
	}
	if spec.SessionID == "" {
		return spec.ResumeFrom == "" && receipt.RecoveredFrom == ""
	}
	return spec.Executor != "" && spec.ResumeFrom != "" && spec.ResumeFrom == receipt.RecoveredFrom &&
		receipt.ConfiguredModel == spec.Model && receipt.Binding != nil &&
		spec.ResumeProvider == receipt.Binding.ProviderID && spec.SessionID != receipt.Session
}

func PreparedOriginMatches(current Spec, state Lifecycle, initial Spec, receipt Receipt, result Result) bool {
	return current.PreparedFrom != "" && initial.Key == current.PreparedFrom && initial.Persistent &&
		PreparedModelOrigin(initial, receipt) && initial.Executor == current.Executor && state.Executor == initial.Executor &&
		state.Model == initial.Model && state.ClassifierModel == initial.ClassifierModel && receipt.ClassifierModel == initial.ClassifierModel &&
		receipt.Binding != nil && receipt.Workspace != nil && receipt.Session == current.SessionID && SamePreparedProvider(*receipt.Binding, state.Binding) &&
		receipt.Workspace.Directory == state.Binding.Directory && result.State == "succeeded" &&
		result.InputStopped != nil && *result.InputStopped && result.OutcomeKnown != nil && *result.OutcomeKnown
}

type Interrupt struct {
	ResourceID           string         `json:"resourceId"`
	ProviderID           string         `json:"providerConversationId"`
	TurnID               string         `json:"turnId"`
	PromptHash           string         `json:"promptHash"`
	Delivered            bool           `json:"delivered"`
	CreatedMS            int64          `json:"createdMs"`
	Tools                map[int]string `json:"tools,omitempty"`
	ToolSignalsDelivered bool           `json:"toolSignalsDelivered,omitempty"`
}

type ClaudeStop struct {
	PromptID   string `json:"promptId"`
	PromptHash string `json:"promptHash"`
	Summary    string `json:"summary"`
	Idle       bool   `json:"idle,omitempty"`
}

type CompletionSource struct {
	ProviderID       string `json:"providerConversationId"`
	TurnID           string `json:"turnId"`
	TranscriptSHA256 string `json:"transcriptSha256"`
	FinishedMS       int64  `json:"finishedMs"`
}

type SessionBinding struct {
	Name                 string         `json:"name"`
	ID                   string         `json:"id"`
	NativeProcess        string         `json:"nativeProcessIdentity,omitempty"`
	Created              string         `json:"created"`
	Server               string         `json:"server"`
	Pane                 string         `json:"pane"`
	PID                  int            `json:"pid"`
	Directory            string         `json:"directory"`
	ProviderID           string         `json:"providerConversationId"`
	HostProof            string         `json:"hostProof,omitempty"`
	DirectoryProof       string         `json:"directoryProof,omitempty"`
	ProviderHome         string         `json:"providerHome,omitempty"`
	ProviderHomeProof    string         `json:"providerHomeProof,omitempty"`
	ProviderHomeExplicit *bool          `json:"providerHomeExplicit,omitempty"`
	Processes            map[int]string `json:"processes,omitempty"`
	Scope                string         `json:"scope,omitempty"`
	ForeignProcesses     map[int]string `json:"foreignProcesses,omitempty"`
}

type Lifecycle struct {
	// Legacy read-only field for decoding historical structured lifecycle records.
	Structured       bool                  `json:"structured,omitempty"`
	Model            string                `json:"model,omitempty"`
	ClassifierModel  string                `json:"classifierModel,omitempty"`
	ModelSelection   *ClaudeModelIntent    `json:"modelSelection,omitempty"`
	SelectedModel    *ClaudeModelSelection `json:"selectedModel,omitempty"`
	Permission       string                `json:"permission,omitempty"`
	InitialLaunch    bool                  `json:"initialLaunch,omitempty"`
	Binding          SessionBinding        `json:"binding"`
	Executor         string                `json:"executor"`
	State            string                `json:"state"`
	UnknownReason    string                `json:"unknownReason,omitempty"`
	ProviderConflict *ProviderConflict     `json:"providerConflict,omitempty"`
	TurnID           string                `json:"turnId"`
	PromptHash       string                `json:"promptHash"`
	LaunchKey        string                `json:"launchKey,omitempty"`
	Tools            map[string]bool       `json:"tools"`
	ClaudeStop       *ClaudeStop           `json:"claudeStop,omitempty"`
	UpdatedMS        int64                 `json:"updatedMs"`
	CompletedKey     string                `json:"completedLaunchKey,omitempty"`
	EndedIdle        bool                  `json:"endedIdle,omitempty"`
	Workspace        *Workspace            `json:"workspace,omitempty"`
	Resuming         bool                  `json:"resuming,omitempty"`
}

// Record identities only; hook input and tool output can contain private content.
type ProviderConflict struct {
	Executor   string `json:"executor"`
	ProviderID string `json:"providerConversationId"`
	TurnID     string `json:"turnId"`
	Hook       string `json:"hook"`
	Type       string `json:"type"`
}

type SessionEvent struct {
	Source           string            `json:"source"`
	PromptID         string            `json:"prompt_id"`
	NotificationType string            `json:"notification_type"`
	StopAssistant    string            `json:"last_assistant_message"`
	BackgroundTasks  []json.RawMessage `json:"background_tasks"`
	SessionCrons     []json.RawMessage `json:"session_crons"`
	Type             string            `json:"type"`
	ThreadID         string            `json:"thread-id"`
	NotificationTurn string            `json:"turn-id"`
	Inputs           []string          `json:"input-messages"`
	LastAssistant    string            `json:"last-assistant-message"`
	Hook             string            `json:"hook_event_name"`
	ProviderID       string            `json:"session_id"`
	TurnID           string            `json:"turn_id"`
	Prompt           string            `json:"prompt"`
	ToolID           string            `json:"tool_use_id"`
	AgentID          string            `json:"agent_id"`
}

func (binding SessionBinding) ResourceID() string {
	return agentlifecycle.SessionResourceID(binding.Name, binding.NativeProcess, binding.Created, binding.Server, binding.Pane)
}

func SessionPrompt(dir string, spec Spec) string {
	if spec.PromptFormat == "chat" {
		id := filepath.Base(dir)
		if len(id) > 8 {
			id = id[:8]
		}
		return spec.Prompt + "\n\n[" + id + "]"
	}
	if spec.PromptFormat == "markdown-session" {
		var receipt Receipt
		context := ""
		if journal.Read(filepath.Join(dir, "receipt.json"), &receipt) == nil && receipt.Session != "" {
			context = "当前会话（稳定 ID）：`" + receipt.Session + "`。会话操作使用此 ID；改名只改变展示名。\n\n"
		}
		label := "执行标识：`" + filepath.Base(dir) + "`。仅用于本次任务绑定，无需写入交付内容。"
		if spec.ShortExecutionLabel {
			id := filepath.Base(dir)
			if len(id) > 8 {
				id = id[:8]
			}
			label = "执行标识（短 ID）：`" + id + "`。仅供识别。"
		}
		return spec.Prompt + "\n\n# 执行上下文\n\n" + context + label
	}
	if spec.PromptFormat == "markdown" {
		return spec.Prompt + "\n\n# 执行上下文\n\n执行标识：`" + filepath.Base(dir) + "`。仅用于本次任务绑定，无需写入交付内容。"
	}
	// Persisted launches must retain their original prompt hash for reconciliation.
	return "Roami delegated task [" + filepath.Base(dir) + "]. Complete this task in the current session and preserve unrelated work. Report evidence and remaining blockers in your final answer.\n\n" + spec.Prompt
}

func (state Lifecycle) ConfiguredModel() string {
	if state.SelectedModel != nil {
		return state.SelectedModel.Model
	}
	return state.Model
}

func (state Lifecycle) EffectiveAllowMetered(specAllowMetered bool) bool {
	if state.SelectedModel != nil && state.SelectedModel.Model != "" {
		return state.SelectedModel.AllowMetered
	}
	return specAllowMetered
}

func (state Lifecycle) ClaudeTranscriptModel() string {
	if state.SelectedModel != nil {
		return state.SelectedModel.NativeID
	}
	return state.Model
}
