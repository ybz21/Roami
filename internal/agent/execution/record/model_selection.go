package record

type ClaudePickerModel struct {
	Display  string `json:"display"`
	NativeID string `json:"nativeId"`
}

type ClaudeModelAnchor struct {
	Device uint64 `json:"device"`
	Inode  uint64 `json:"inode"`
	Offset int64  `json:"offset"`
	Digest string `json:"sha256"`
}

type ClaudeModelProof struct {
	PromptID string `json:"promptId"`
	Digest   string `json:"sourceSha256"`
}

type ModelSelectionSpec struct {
	Key                 string `json:"key"`
	PreparedFrom        string `json:"preparedFrom"`
	ExpectedModel       string `json:"expectedModel"`
	ObservedNativeModel string `json:"observedNativeModel,omitempty"`
	Model               string `json:"model"`
	AllowMetered        bool   `json:"allowMetered,omitempty"`
}

type ClaudeModelSelection struct {
	ModelSelectionSpec
	SessionID     string           `json:"sessionId"`
	ProviderID    string           `json:"providerConversationId"`
	Proof         ClaudeModelProof `json:"proof"`
	SelectedMS    int64            `json:"selectedMs"`
	NativeID      string           `json:"nativeModelId"`
	NativeDisplay string           `json:"nativeDisplay,omitempty"`
}

type ClaudeModelIntent struct {
	Spec         ModelSelectionSpec `json:"spec"`
	Target       ClaudePickerModel  `json:"target"`
	Current      ClaudePickerModel  `json:"current"`
	Anchor       ClaudeModelAnchor  `json:"anchor"`
	SettingsHash string             `json:"settingsSha256"`
	CompletedKey string             `json:"completedLaunchKey"`
	TurnID       string             `json:"turnId"`
}
