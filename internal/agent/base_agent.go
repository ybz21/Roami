package agent

import (
	"context"
	"errors"
)

// ErrUnsupported indicates an optional agent capability is not implemented by this harness.
var ErrUnsupported = errors.New("agent: operation unsupported")

// Capabilities declares the feature flags for a registered agent harness.
// Exposed on Descriptor.Capabilities so backend and frontend share one source of truth.
type Capabilities struct {
	DriverMode      string `json:"driverMode"`
	Interactive     bool   `json:"interactive"`
	Managed         bool   `json:"managed"`
	PinsConvID      bool   `json:"pinsConvId"`
	Transcript      bool   `json:"transcript"`
	Models          bool   `json:"models"`
	ReasoningEffort bool   `json:"reasoningEffort"`
	PromptPanel     bool   `json:"promptPanel"`
	AllowImages     bool   `json:"allowImages"`
	CanInstall      bool   `json:"canInstall"`
}

// TranscriptReq describes a unified transcript read request for a session.
type TranscriptReq struct {
	Session string
	File    string
	Offset  int64
	Before  int64
	Tail    int
	Binding string
}

// TranscriptBlock mirrors the canonical frontend chat block shape.
type TranscriptBlock struct {
	Kind      string `json:"kind"`
	Text      string `json:"text,omitempty"`
	Name      string `json:"name,omitempty"`
	Input     string `json:"input,omitempty"`
	ID        string `json:"id,omitempty"`
	ToolUseID string `json:"toolUseId,omitempty"`
	IsError   bool   `json:"isError,omitempty"`
}

// TranscriptMessage mirrors the canonical frontend chat message shape.
type TranscriptMessage struct {
	ID     string            `json:"id,omitempty"`
	Role   string            `json:"role"`
	Blocks []TranscriptBlock `json:"blocks"`
	TS     string            `json:"ts,omitempty"`
	Final  bool              `json:"final,omitempty"`
}

// TranscriptResp holds a normalized transcript page returned by an agent,
// aligned with the existing /sessions/:name/transcript response contract.
type TranscriptResp struct {
	Messages     []TranscriptMessage `json:"messages"`
	NextOffset   int64               `json:"nextOffset"`
	File         string              `json:"file"`
	Status       any                 `json:"status,omitempty"`
	Quota        any                 `json:"quota,omitempty"`
	Conversation string              `json:"conversation,omitempty"`
	Truncated    bool                `json:"truncated,omitempty"`
	Before       int64               `json:"before,omitempty"`
	Replace      bool                `json:"replace,omitempty"`
	Pending      bool                `json:"pending,omitempty"`
	Retry        bool                `json:"retry,omitempty"`
	Append       bool                `json:"append,omitempty"`
}

// TranscriptReader is implemented by agents that can serve transcript pages directly.
type TranscriptReader interface {
	ReadTranscript(context.Context, TranscriptReq) (TranscriptResp, error)
}

// BaseAgent provides safe default implementations for Agent and optional hooks.
// Concrete agents embed BaseAgent and override only their specific behavior.
type BaseAgent struct {
	kind         string
	displayName  string
	bin          string
	setupCommand string
	caps         Capabilities
}

var (
	_ Agent            = BaseAgent{}
	_ TranscriptReader = BaseAgent{}
)

// NewBase constructs a BaseAgent with normalized default capabilities.
func NewBase(kind, displayName, bin string, caps Capabilities) BaseAgent {
	if caps.DriverMode == "" {
		caps.DriverMode = DriverModeTerm
	}
	return BaseAgent{
		kind:        kind,
		displayName: displayName,
		bin:         bin,
		caps:        caps,
	}
}

// WithSetupCommand attaches a login/setup hint to the agent's Descriptor.
func (b BaseAgent) WithSetupCommand(cmd string) BaseAgent {
	b.setupCommand = cmd
	return b
}

func (b BaseAgent) Kind() string               { return b.kind }
func (b BaseAgent) DisplayName() string        { return b.displayName }
func (b BaseAgent) Bin() string                { return b.bin }
func (b BaseAgent) Capabilities() Capabilities { return b.caps }
func (b BaseAgent) PinsConversationID() bool   { return b.caps.PinsConvID }

func (b BaseAgent) Descriptor() Descriptor {
	return Descriptor{
		Kind:         b.kind,
		DisplayName:  b.displayName,
		DriverMode:   b.caps.DriverMode,
		SetupCommand: b.setupCommand,
		Command:      b.bin,
		Interactive:  b.caps.Interactive,
		Managed:      b.caps.Managed,
		Models:       b.caps.Models,
		CanInstall:   b.caps.CanInstall,
		Capabilities: b.caps,
	}
}

func (b BaseAgent) InteractiveArgs(StartOpts) []string { return nil }
func (b BaseAgent) OneShotArgs(StartOpts) []string     { return nil }
func (b BaseAgent) ResumeCommand(string) string        { return "" }
func (b BaseAgent) DetectConversationID(string) string { return "" }
func (b BaseAgent) ConversationDir(string) string      { return "" }

func (b BaseAgent) ReadTranscript(context.Context, TranscriptReq) (TranscriptResp, error) {
	return TranscriptResp{}, ErrUnsupported
}
