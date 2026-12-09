// Package record defines the data persisted by the execution lifecycle.
package record

type Spec struct {
	Persistent          bool   `json:"persistent,omitempty"`
	Key                 string `json:"key"`
	Executor            string `json:"executor"`
	Directory           string `json:"directory,omitempty"`
	ProjectID           string `json:"projectId,omitempty"`
	WorkspaceID         string `json:"workspaceId,omitempty"`
	SessionID           string `json:"sessionId,omitempty"`
	PreparedFrom        string `json:"preparedFrom,omitempty"`
	ResumeFrom          string `json:"resumeFrom,omitempty"`
	RestoreBinding      bool   `json:"restoreBinding,omitempty"`
	ResumeProvider      string `json:"resumeProviderId,omitempty"`
	Base                string `json:"base,omitempty"`
	Remote              string `json:"remote,omitempty"`
	Prompt              string `json:"prompt"`
	PromptFormat        string `json:"promptFormat,omitempty"`
	ShortExecutionLabel bool   `json:"shortExecutionLabel,omitempty"`
	Title               string `json:"title,omitempty"`
	Model               string `json:"model,omitempty"`
	ClassifierModel     string `json:"classifierModel,omitempty"`
	AllowMetered        bool   `json:"allowMetered,omitempty"`
	Permission          string `json:"permission,omitempty"`
	TimeoutSeconds      int    `json:"timeoutSeconds"`
}

type Receipt struct {
	Session         string          `json:"session,omitempty"`
	State           string          `json:"state"`
	Workspace       *Workspace      `json:"workspace,omitempty"`
	DeadlineMS      int64           `json:"deadlineMs,omitempty"`
	Binding         *SessionBinding `json:"sessionBinding,omitempty"`
	ConfiguredModel string          `json:"configuredModel,omitempty"`
	ClassifierModel string          `json:"classifierModel,omitempty"`
	RecoveredFrom   string          `json:"recoveredFrom,omitempty"`
}

type Result struct {
	ErrorCode        string                 `json:"errorCode,omitempty"`
	ExecutionStarted *bool                  `json:"executionStarted,omitempty"`
	ExitCodeSource   string                 `json:"exitCodeSource,omitempty"`
	Failure          *WorkspaceClaimFailure `json:"failure,omitempty"`
	InputStopped     *bool                  `json:"inputStopped,omitempty"`
	OutcomeKnown     *bool                  `json:"outcomeKnown,omitempty"`
	StopEvidence     string                 `json:"stopEvidenceSha256,omitempty"`
	State            string                 `json:"state"`
	Summary          string                 `json:"summary"`
	ExitCode         int                    `json:"exitCode"`
	Stderr           string                 `json:"stderr,omitempty"`
	Output           string                 `json:"output,omitempty"`
	FinishedMS       int64                  `json:"finishedMs"`
}

type Status struct {
	Receipt
	SessionClosed        bool                `json:"sessionClosed,omitempty"`
	ClosedCompletedKey   string              `json:"closedCompletedKey,omitempty"`
	SpecPermission       *string             `json:"specPermission,omitempty"`
	SpecAllowMetered     *bool               `json:"specAllowMetered,omitempty"`
	Result               *Result             `json:"result,omitempty"`
	Progress             *ReportedProgress   `json:"progress,omitempty"`
	ReportedToolError    *ReportedToolError  `json:"reportedToolError,omitempty"`
	NativeToolActivity   *NativeToolActivity `json:"nativeToolActivity,omitempty"`
	NativeInteraction    *NativeInteraction  `json:"nativeInteraction,omitempty"`
	RecoverySourceKey    string              `json:"recoverySourceKey,omitempty"`
	RecoveryLaunchKey    string              `json:"recoveryLaunchKey,omitempty"`
	ContextTail          *TranscriptTail     `json:"contextTail,omitempty"`
	RecoveryAdopted      bool                `json:"recoveryAdopted,omitempty"`
	ObservationErrorCode string              `json:"observationErrorCode,omitempty"`
}

type NativeInteraction struct {
	Code string `json:"code,omitempty"`
}

// Reported progress never supplies stop evidence or changes the execution outcome.
type ReportedProgress struct {
	Source       string `json:"source"`
	Summary      string `json:"summary"`
	Directory    string `json:"directory"`
	ProviderID   string `json:"providerConversationId"`
	PromptID     string `json:"promptId"`
	SourceDigest string `json:"sourceDigest"`
	ObservedMS   int64  `json:"observedMs"`
	ActivityMS   int64  `json:"activityMs,omitempty"`
}

// A provider report is diagnostic evidence, never input-stop or business-outcome proof.
type ReportedToolError struct {
	Source       string `json:"source"`
	Code         string `json:"code"`
	Tool         string `json:"tool"`
	ToolUseID    string `json:"toolUseId"`
	Directory    string `json:"directory"`
	ProviderID   string `json:"providerConversationId"`
	PromptID     string `json:"promptId"`
	SourceDigest string `json:"sourceDigest"`
	ObservedMS   int64  `json:"observedMs"`
}

// NativeToolActivity describes paired tool records for one provider input.
type NativeToolActivity struct {
	ProviderID                  string `json:"providerConversationId"`
	PromptID                    string `json:"promptId"`
	SourceDigest                string `json:"sourceDigest"`
	PendingTools                int    `json:"pendingTools"`
	LastToolResultMS            int64  `json:"lastToolResultMs"`
	LastSuccessfulToolResultMS  int64  `json:"lastSuccessfulToolResultMs,omitempty"`
	ClassifierTool              string `json:"classifierTool,omitempty"`
	ConsecutiveClassifierErrors int    `json:"consecutiveClassifierErrors"`
}

// WorkspaceClaimFailure describes the blocked new execution, not the prior writer's outcome.
type WorkspaceClaimFailure struct {
	Phase               string `json:"phase"`
	ReasonCode          string `json:"reasonCode"`
	BlockingExecutionID string `json:"blockingExecutionId,omitempty"`
	BlockingSessionID   string `json:"blockingSessionId,omitempty"`
}

type Workspace struct {
	ID        string `json:"workspaceId,omitempty"`
	ProjectID string `json:"projectId,omitempty"`
	Directory string `json:"directory"`
	Branch    string `json:"branch,omitempty"`
	Base      string `json:"base,omitempty"`
	StartOID  string `json:"startOid,omitempty"`
}
