package sdk

// Standard contract command names for category="connector" plugins.
// The top-level `roami connector ls|sync|query|digest` aggregator fans out to
// enabled connector plugins using these 5 canonical handler names.
const (
	ConnectorCmdAccounts = "accounts"
	ConnectorCmdSync     = "sync"
	ConnectorCmdQuery    = "query"
	ConnectorCmdDigest   = "digest"
	ConnectorCmdAct      = "act"
)

// ConnectorSource identifies where a ConnectorItem originated.
type ConnectorSource struct {
	PluginID      string `json:"pluginId"`
	ConnectorKind string `json:"connectorKind"` // im | email | development | calendar
	Platform      string `json:"platform"`      // feishu | dingtalk | email | slack | github
	AccountID     string `json:"accountId"`
	AccountName   string `json:"accountName,omitempty"`
}

// ConnectorActor identifies a message/email/event sender or recipient.
type ConnectorActor struct {
	ID   string `json:"id,omitempty"`
	Name string `json:"name,omitempty"`
}

// ConnectorAttachment holds metadata for an attachment without inlining binary blobs.
type ConnectorAttachment struct {
	Name        string `json:"name"`
	ContentType string `json:"contentType,omitempty"`
	SizeBytes   int64  `json:"sizeBytes,omitempty"`
	URL         string `json:"url,omitempty"`
}

// ConnectorItem is the canonical cross-source data envelope shared by all
// connector plugins (IM, Email, Slack, GitHub), rules.py sandbox evaluation,
// daily digests, and `roami connector query`.
type ConnectorItem struct {
	ItemUID      string                `json:"itemUid"`
	Source       ConnectorSource       `json:"source"`
	ThreadID     string                `json:"threadId"`
	ThreadTitle  string                `json:"threadTitle,omitempty"`
	Kind         string                `json:"kind"`      // message | email | notification | event
	Direction    string                `json:"direction"` // inbound | outbound
	Author       ConnectorActor        `json:"author"`
	Recipients   []ConnectorActor      `json:"recipients,omitempty"`
	Title        string                `json:"title,omitempty"`
	BodyText     string                `json:"bodyText"`
	Attachments  []ConnectorAttachment `json:"attachments,omitempty"`
	CreatedAtMs  int64                 `json:"createdAtMs"`
	ReadState    string                `json:"readState,omitempty"` // read | unread | unknown
	Unread       bool                  `json:"unread"`
	MentionsSelf bool                  `json:"mentionsSelf,omitempty"`
	DeepLink     string                `json:"deepLink,omitempty"`
	RawExt       map[string]any        `json:"rawExt,omitempty"`
}

// ConnectorQueryResponse is the standard output envelope of the `query` command.
type ConnectorQueryResponse struct {
	Items         []ConnectorItem `json:"items"`
	Count         int             `json:"count"`
	NextCursor    string          `json:"nextCursor,omitempty"`
	PartialErrors []string        `json:"partialErrors,omitempty"`
}
