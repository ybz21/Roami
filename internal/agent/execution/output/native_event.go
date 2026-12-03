package output

import "encoding/json"

// NativeEvent preserves the event envelope validated by both Pi and OpenCode.
type NativeEvent struct {
	Type      string `json:"type"`
	ID        string `json:"id"`
	SessionID string `json:"sessionID"`
	ToolID    string `json:"toolCallId"`
	Aborted   *bool  `json:"aborted"`
	Part      struct {
		Text   string `json:"text"`
		Reason string `json:"reason"`
	} `json:"part"`
	Message struct {
		Role       string          `json:"role"`
		StopReason string          `json:"stopReason"`
		Content    json.RawMessage `json:"content"`
	} `json:"message"`
}
