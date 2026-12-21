package swarm

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"github.com/ybz21/Roami/internal/cli/webclient"
	"github.com/ybz21/Roami/internal/storage"
	swarmcore "github.com/ybz21/Roami/internal/swarm"
)

const (
	envSwarmID        = "ROAMI_SWARM_ID"
	envMemberID       = "ROAMI_MEMBER_ID"
	envSwarmSock      = "ROAMI_SWARM_SOCK"
	envSwarmAPI       = "ROAMI_SWARM_API"
	v2DefaultSock     = "swarm-v2.sock"
	v2MaxUnixSockLen  = 103
	v2SocketDialProbe = 150 * time.Millisecond
	v2HeaderSwarm     = "X-Roami-Swarm-Id"
	v2HeaderMember    = "X-Roami-Member-Id"
	v2APIPrefix       = "/api/v2/swarms"
	v2ReadLimit       = 16 << 20
	v2HTTPTimeout     = 30 * time.Second
)

// V2APIError represents a structured error response from /api/v2/swarms/*.
type V2APIError struct {
	Status  int
	Code    string
	Message string
	Raw     []byte
}

func (e *V2APIError) Error() string {
	code := strings.TrimSpace(e.Code)
	if code == "" {
		code = "SWARM_REQUEST_REJECTED"
	}
	msg := strings.TrimSpace(e.Message)
	if msg != "" {
		return fmt.Sprintf("%s (HTTP %d): %s", code, e.Status, msg)
	}
	return fmt.Sprintf("%s (HTTP %d)", code, e.Status)
}

// V2SwarmSummary is returned by GET /api/v2/swarms.
type V2SwarmSummary struct {
	swarmcore.SwarmEntry
	MemberCount   int `json:"memberCount,omitempty"`
	OnlineCount   int `json:"onlineCount,omitempty"`
	WorkingCount  int `json:"workingCount,omitempty"`
	IdleCount     int `json:"idleCount,omitempty"`
	OfflineCount  int `json:"offlineCount,omitempty"`
	OpenTaskCount int `json:"openTaskCount,omitempty"`
}

// V2SwarmSnapshot is returned by GET /api/v2/swarms/:id and POST /api/v2/swarms.
type V2SwarmSnapshot struct {
	Swarm     swarmcore.SwarmEntry   `json:"swarm"`
	Members   []swarmcore.MemberView `json:"members,omitempty"`
	Tasks     []swarmcore.Task       `json:"tasks,omitempty"`
	Artifacts []swarmcore.Artifact   `json:"artifacts,omitempty"`
	Crons     []swarmcore.CronJob    `json:"crons,omitempty"`
}

// UnmarshalJSON accepts both nested {"swarm":{...},"members":[...]} and flat {"id":"...","members":[...]} shapes.
func (s *V2SwarmSnapshot) UnmarshalJSON(data []byte) error {
	type alias V2SwarmSnapshot
	var decoded alias
	if err := json.Unmarshal(data, &decoded); err != nil {
		return err
	}
	*s = V2SwarmSnapshot(decoded)
	if s.Swarm.ID == "" {
		var flat swarmcore.SwarmEntry
		if err := json.Unmarshal(data, &flat); err == nil && flat.ID != "" {
			s.Swarm = flat
		}
	}
	return nil
}

// V2CreateSwarmRequest is the payload for POST /api/v2/swarms.
type V2CreateSwarmRequest struct {
	Name       string               `json:"name"`
	Slug       string               `json:"slug,omitempty"`
	ProjectID  string               `json:"projectId,omitempty"`
	ProjectDir string               `json:"projectDir"`
	Members    []V2AddMemberRequest `json:"members,omitempty"`
}

// V2AddMemberRequest is the payload for POST /api/v2/swarms/:id/members.
type V2AddMemberRequest struct {
	Name     string               `json:"name"`
	Slug     string               `json:"slug,omitempty"`
	Role     swarmcore.MemberRole `json:"role,omitempty"`
	Mission  string               `json:"mission,omitempty"`
	Executor string               `json:"executor"`
	Model    string               `json:"model,omitempty"`
	StartNow *bool                `json:"startNow,omitempty"`
}

// V2UpdateMemberRequest is the payload for PATCH /api/v2/swarms/:id/members/:mid.
type V2UpdateMemberRequest struct {
	Name     *string `json:"name,omitempty"`
	Mission  *string `json:"mission,omitempty"`
	Executor *string `json:"executor,omitempty"`
	Model    *string `json:"model,omitempty"`
	Paused   *bool   `json:"paused,omitempty"`
	Restart  *bool   `json:"restart,omitempty"`
}

// V2MemberSessionRequest is the payload for POST /api/v2/swarms/:id/members/:mid/session.
type V2MemberSessionRequest struct {
	Action string `json:"action"`
}

// V2TaskFilter scopes GET /api/v2/swarms/:id/tasks.
type V2TaskFilter struct {
	Assignee string
	Status   string
}

// V2CreateTaskRequest is the payload for POST /api/v2/swarms/:id/tasks.
type V2CreateTaskRequest struct {
	Title            string               `json:"title"`
	Description      string               `json:"description,omitempty"`
	AssigneeMemberID string               `json:"assigneeMemberId,omitempty"`
	Status           swarmcore.TaskStatus `json:"status,omitempty"`
}

// V2UpdateTaskRequest is the payload for PATCH /api/v2/swarms/:id/tasks/:tid.
type V2UpdateTaskRequest struct {
	Title            *string               `json:"title,omitempty"`
	Description      *string               `json:"description,omitempty"`
	AssigneeMemberID *string               `json:"assigneeMemberId,omitempty"`
	Status           *swarmcore.TaskStatus `json:"status,omitempty"`
	NeedHuman        *bool                 `json:"needHuman,omitempty"`
}

// V2MessageFilter scopes GET /api/v2/swarms/:id/messages.
type V2MessageFilter struct {
	Recipient string
	After     int64
	Before    int64
	Limit     int
}

// V2MessagesResponse is returned by GET /api/v2/swarms/:id/messages.
type V2MessagesResponse struct {
	Messages    []swarmcore.Message    `json:"messages"`
	Reads       []swarmcore.MemberRead `json:"reads,omitempty"`
	UnreadCount int                    `json:"unreadCount,omitempty"`
}

// UnmarshalJSON accepts either {"messages":[...], ...} or a bare message array [...].
func (r *V2MessagesResponse) UnmarshalJSON(data []byte) error {
	trimmed := bytes.TrimSpace(data)
	if len(trimmed) > 0 && trimmed[0] == '[' {
		var list []swarmcore.Message
		if err := json.Unmarshal(trimmed, &list); err != nil {
			return err
		}
		r.Messages = list
		return nil
	}
	type alias V2MessagesResponse
	var decoded alias
	if err := json.Unmarshal(trimmed, &decoded); err != nil {
		return err
	}
	*r = V2MessagesResponse(decoded)
	return nil
}

// V2SendMessageRequest is the payload for POST /api/v2/swarms/:id/messages.
type V2SendMessageRequest struct {
	Body              string `json:"body"`
	RecipientMemberID string `json:"recipientMemberId,omitempty"`
	AuthorMemberID    string `json:"authorMemberId,omitempty"`
}

// V2InboxResponse is returned by GET /api/v2/swarms/:id/members/:mid/inbox.
type V2InboxResponse struct {
	Messages        []swarmcore.Message `json:"messages"`
	LastReadMsgID   int64               `json:"lastReadMsgId,omitempty"`
	LastDeliveredID int64               `json:"lastDeliveredMsgId,omitempty"`
	UnreadRemaining int                 `json:"unreadCount,omitempty"`
}

// UnmarshalJSON accepts a bare []Message, {"messages":[...]}, or {"items":[...]}.
func (r *V2InboxResponse) UnmarshalJSON(data []byte) error {
	trimmed := bytes.TrimSpace(data)
	if len(trimmed) > 0 && trimmed[0] == '[' {
		var list []swarmcore.Message
		if err := json.Unmarshal(trimmed, &list); err != nil {
			return err
		}
		r.Messages = list
		return nil
	}
	var raw struct {
		Messages        []swarmcore.Message `json:"messages"`
		Items           []swarmcore.Message `json:"items"`
		LastReadMsgID   int64               `json:"lastReadMsgId"`
		LastDeliveredID int64               `json:"lastDeliveredMsgId"`
		UnreadRemaining int                 `json:"unreadCount"`
	}
	if err := json.Unmarshal(trimmed, &raw); err != nil {
		return err
	}
	r.Messages = raw.Messages
	if len(r.Messages) == 0 && len(raw.Items) > 0 {
		r.Messages = raw.Items
	}
	r.LastReadMsgID = raw.LastReadMsgID
	r.LastDeliveredID = raw.LastDeliveredID
	r.UnreadRemaining = raw.UnreadRemaining
	return nil
}

// V2ArtifactFilter scopes GET /api/v2/swarms/:id/artifacts.
type V2ArtifactFilter struct {
	TaskID   string
	Kind     string
	Archived string
	Limit    int
}

// V2SubmitArtifactRequest is the payload for POST /api/v2/swarms/:id/artifacts.
type V2SubmitArtifactRequest struct {
	TaskID   string `json:"taskId,omitempty"`
	MemberID string `json:"memberId,omitempty"`
	Path     string `json:"path"`
	Summary  string `json:"summary"`
	Kind     string `json:"kind,omitempty"`
}

// V2CreateCronRequest is the payload for POST /api/v2/swarms/:id/crons.
type V2CreateCronRequest struct {
	Name           string `json:"name,omitempty"`
	TargetMemberID string `json:"targetMemberId"`
	Schedule       string `json:"schedule,omitempty"`
	AfterSeconds   int64  `json:"afterSeconds,omitempty"`
	Timezone       string `json:"timezone,omitempty"`
	Prompt         string `json:"prompt"`
	DeliveryMode   string `json:"deliveryMode,omitempty"`
}

// V2UpdateCronRequest is the payload for PATCH /api/v2/swarms/:id/crons/:cid.
type V2UpdateCronRequest struct {
	Enabled        *bool   `json:"enabled,omitempty"`
	Name           *string `json:"name,omitempty"`
	TargetMemberID *string `json:"targetMemberId,omitempty"`
	Schedule       *string `json:"schedule,omitempty"`
	Timezone       *string `json:"timezone,omitempty"`
	Prompt         *string `json:"prompt,omitempty"`
	DeliveryMode   *string `json:"deliveryMode,omitempty"`
}

// V2ClientConfig controls how ConnectV2Client selects Unix Socket vs HTTP/HTTPS transport.
type V2ClientConfig struct {
	SocketPath string
	BaseURL    string
	Server     string
	HomeDir    string
	DataDir    string
	SwarmID    string
	MemberID   string
}

// V2Client talks to /api/v2/swarms/* over either a local 0600 Unix Socket or HTTP(S).
type V2Client struct {
	httpClient *http.Client
	transport  *http.Transport
	webConn    *webclient.Connection
	baseURL    string
	isUnix     bool
	swarmID    string
	memberID   string
}

// NewV2UnixClient creates a v2 client talking directly to a local Unix Domain Socket.
func NewV2UnixClient(socketPath string) *V2Client {
	dialer := &net.Dialer{Timeout: 5 * time.Second}
	tr := &http.Transport{
		DialContext: func(ctx context.Context, _, _ string) (net.Conn, error) {
			return dialer.DialContext(ctx, "unix", socketPath)
		},
		MaxIdleConns:    4,
		IdleConnTimeout: 30 * time.Second,
	}
	return &V2Client{
		httpClient: &http.Client{Transport: tr, Timeout: v2HTTPTimeout},
		transport:  tr,
		baseURL:    "http://swarm-v2",
		isUnix:     true,
	}
}

// NewV2HTTPClient creates a v2 client targeting an explicit HTTP/HTTPS base URL.
func NewV2HTTPClient(baseURL string, hc *http.Client) *V2Client {
	if hc == nil {
		hc = &http.Client{Timeout: v2HTTPTimeout}
	}
	return &V2Client{
		httpClient: hc,
		baseURL:    strings.TrimRight(strings.TrimSpace(baseURL), "/"),
	}
}

// ConnectV2Client resolves the dual-channel transport:
// 1. Explicit socket path or ROAMI_SWARM_SOCK
// 2. Explicit BaseURL or ROAMI_SWARM_API
// 3. Default ~/.roami/run/swarm-v2.sock when present on disk (unless --server is set)
// 4. Existing Roami Web HTTPS client (external human usage)
func ConnectV2Client(cfg V2ClientConfig) (*V2Client, error) {
	var client *V2Client
	switch {
	case strings.TrimSpace(cfg.SocketPath) != "":
		client = NewV2UnixClient(strings.TrimSpace(cfg.SocketPath))
	case strings.TrimSpace(cfg.BaseURL) != "":
		client = NewV2HTTPClient(strings.TrimSpace(cfg.BaseURL), nil)
	case strings.TrimSpace(cfg.Server) != "":
		web, err := webclient.Connect(strings.TrimSpace(cfg.Server))
		if err != nil {
			return nil, err
		}
		client = &V2Client{
			httpClient: web.Client,
			webConn:    web,
			baseURL:    strings.TrimRight(web.Origin, "/"),
		}
	case strings.TrimSpace(os.Getenv(envSwarmSock)) != "":
		client = NewV2UnixClient(strings.TrimSpace(os.Getenv(envSwarmSock)))
	case strings.TrimSpace(os.Getenv(envSwarmAPI)) != "":
		client = NewV2HTTPClient(strings.TrimSpace(os.Getenv(envSwarmAPI)), nil)
	default:
		if sock := findDefaultV2Socket(cfg.HomeDir, cfg.DataDir); sock != "" {
			client = NewV2UnixClient(sock)
		} else {
			web, err := webclient.Connect("")
			if err != nil {
				return nil, err
			}
			client = &V2Client{
				httpClient: web.Client,
				webConn:    web,
				baseURL:    strings.TrimRight(web.Origin, "/"),
			}
		}
	}
	client.WithIdentity(cfg.SwarmID, cfg.MemberID)
	return client, nil
}

// WithIdentity attaches optional Swarm and Member identity headers for member-scoped calls.
func (c *V2Client) WithIdentity(swarmID, memberID string) *V2Client {
	c.swarmID = strings.TrimSpace(swarmID)
	c.memberID = strings.TrimSpace(memberID)
	return c
}

// IsUnix reports whether the client uses the local Unix Socket channel.
func (c *V2Client) IsUnix() bool {
	return c.isUnix
}

// Close releases idle connections owned by the client.
func (c *V2Client) Close() {
	if c.transport != nil {
		c.transport.CloseIdleConnections()
	}
	if c.httpClient != nil {
		c.httpClient.CloseIdleConnections()
	}
}

func defaultV2SocketCandidates(homeDir, dataDir string) []string {
	paths, err := storage.ResolvePaths(homeDir, dataDir)
	if err != nil {
		return nil
	}
	candidates := make([]string, 0, 4)
	addBase := func(baseDir string) {
		if baseDir == "" {
			return
		}
		primary := filepath.Join(baseDir, "run", v2DefaultSock)
		candidates = appendUniqueString(candidates, primary)
		if len(primary) > v2MaxUnixSockLen {
			sum := sha256.Sum256([]byte(baseDir))
			shortDir := filepath.Join(os.TempDir(), fmt.Sprintf("roami-swarm-%d", os.Geteuid()))
			candidates = appendUniqueString(candidates, filepath.Join(shortDir, "swarm-v2-"+hex.EncodeToString(sum[:6])+".sock"))
		}
	}
	addBase(paths.Data)
	if paths.Home != "" && filepath.Clean(paths.Home) != filepath.Clean(paths.Data) {
		addBase(paths.Home)
	}
	return candidates
}

func appendUniqueString(dst []string, v string) []string {
	if v == "" {
		return dst
	}
	for _, existing := range dst {
		if existing == v {
			return dst
		}
	}
	return append(dst, v)
}

func findDefaultV2Socket(homeDir, dataDir string) string {
	for _, candidate := range defaultV2SocketCandidates(homeDir, dataDir) {
		if isLiveV2UnixSocket(candidate) {
			return candidate
		}
	}
	return ""
}

func isLiveV2UnixSocket(path string) bool {
	info, err := os.Stat(path)
	if err != nil || info.IsDir() || info.Mode()&os.ModeSocket == 0 {
		return false
	}
	conn, err := net.DialTimeout("unix", path, v2SocketDialProbe)
	if err != nil {
		return false
	}
	_ = conn.Close()
	return true
}

func (c *V2Client) do(ctx context.Context, method, path string, body any) (json.RawMessage, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	raw, err := c.doOnce(ctx, method, path, body)
	if err != nil && c.webConn != nil {
		var apiErr *V2APIError
		if errors.As(err, &apiErr) && apiErr.Status == http.StatusUnauthorized {
			if loginErr := c.webConn.LoginInteractive(); loginErr != nil {
				return nil, loginErr
			}
			return c.doOnce(ctx, method, path, body)
		}
	}
	return raw, err
}

func (c *V2Client) doOnce(ctx context.Context, method, path string, body any) (json.RawMessage, error) {
	var payload []byte
	var err error
	if body != nil {
		payload, err = json.Marshal(body)
		if err != nil {
			return nil, err
		}
	}
	endpoint := c.baseURL + path
	var reader io.Reader
	if body != nil {
		reader = bytes.NewReader(payload)
	}
	req, err := http.NewRequestWithContext(ctx, method, endpoint, reader)
	if err != nil {
		return nil, err
	}
	if body != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	req.Header.Set("Accept", "application/json")
	if c.isUnix {
		req.Header.Set("X-Roami-Owner", "local")
	}
	if c.swarmID != "" {
		req.Header.Set(v2HeaderSwarm, c.swarmID)
	}
	if c.memberID != "" {
		req.Header.Set(v2HeaderMember, c.memberID)
	}

	resp, err := c.httpClient.Do(req)
	if err != nil {
		return nil, fmt.Errorf("SWARM_V2_UNAVAILABLE: %w", err)
	}
	defer resp.Body.Close()

	data, err := io.ReadAll(io.LimitReader(resp.Body, v2ReadLimit))
	if err != nil {
		return nil, fmt.Errorf("SWARM_V2_READ_FAILED: %w", err)
	}
	if resp.StatusCode >= 400 {
		apiErr := &V2APIError{Status: resp.StatusCode, Raw: data}
		var envelope struct {
			Error struct {
				Code    string `json:"code"`
				Message string `json:"message"`
			} `json:"error"`
		}
		if json.Unmarshal(data, &envelope) == nil {
			apiErr.Code = envelope.Error.Code
			apiErr.Message = envelope.Error.Message
		}
		if apiErr.Code == "" {
			apiErr.Code = "SWARM_REQUEST_REJECTED"
		}
		return nil, apiErr
	}
	trimmed := bytes.TrimSpace(data)
	if len(trimmed) == 0 {
		return json.RawMessage(`{"data":null}`), nil
	}
	if !json.Valid(trimmed) {
		return nil, fmt.Errorf("INVALID_SWARM_RESPONSE: non-JSON body (HTTP %d)", resp.StatusCode)
	}
	return json.RawMessage(trimmed), nil
}

func decodeV2Data(raw json.RawMessage, target any) error {
	if target == nil {
		return nil
	}
	var envelope struct {
		Data json.RawMessage `json:"data"`
	}
	if err := json.Unmarshal(raw, &envelope); err != nil {
		return fmt.Errorf("INVALID_SWARM_RESPONSE: %w", err)
	}
	if len(envelope.Data) == 0 || string(bytes.TrimSpace(envelope.Data)) == "null" {
		return fmt.Errorf("INVALID_SWARM_RESPONSE: missing data field")
	}
	if err := json.Unmarshal(envelope.Data, target); err != nil {
		return fmt.Errorf("INVALID_SWARM_RESPONSE: %w", err)
	}
	return nil
}

func v2SwarmURL(swarmID string, suffix ...string) string {
	var b strings.Builder
	b.WriteString(v2APIPrefix)
	if swarmID != "" {
		b.WriteByte('/')
		b.WriteString(url.PathEscape(swarmID))
	}
	for _, seg := range suffix {
		b.WriteByte('/')
		b.WriteString(seg)
	}
	return b.String()
}

// ListSwarms calls GET /api/v2/swarms.
func (c *V2Client) ListSwarms(ctx context.Context, projectID string, includeArchived bool) ([]V2SwarmSummary, json.RawMessage, error) {
	q := url.Values{}
	if strings.TrimSpace(projectID) != "" {
		q.Set("projectId", strings.TrimSpace(projectID))
	}
	if includeArchived {
		q.Set("includeArchived", "true")
	}
	path := v2APIPrefix
	if enc := q.Encode(); enc != "" {
		path += "?" + enc
	}
	raw, err := c.do(ctx, http.MethodGet, path, nil)
	if err != nil {
		return nil, nil, err
	}
	var out []V2SwarmSummary
	if err := decodeV2Data(raw, &out); err != nil {
		return nil, raw, err
	}
	return out, raw, nil
}

// CreateSwarm calls POST /api/v2/swarms.
func (c *V2Client) CreateSwarm(ctx context.Context, req V2CreateSwarmRequest) (V2SwarmSnapshot, json.RawMessage, error) {
	raw, err := c.do(ctx, http.MethodPost, v2APIPrefix, req)
	if err != nil {
		return V2SwarmSnapshot{}, nil, err
	}
	var out V2SwarmSnapshot
	if err := decodeV2Data(raw, &out); err != nil {
		return V2SwarmSnapshot{}, raw, err
	}
	return out, raw, nil
}

// GetSwarm calls GET /api/v2/swarms/:id.
func (c *V2Client) GetSwarm(ctx context.Context, swarmID string) (V2SwarmSnapshot, json.RawMessage, error) {
	raw, err := c.do(ctx, http.MethodGet, v2SwarmURL(swarmID), nil)
	if err != nil {
		return V2SwarmSnapshot{}, nil, err
	}
	var out V2SwarmSnapshot
	if err := decodeV2Data(raw, &out); err != nil {
		return V2SwarmSnapshot{}, raw, err
	}
	return out, raw, nil
}

// UpdateSwarm calls PATCH /api/v2/swarms/:id.
func (c *V2Client) UpdateSwarm(ctx context.Context, swarmID string, patch swarmcore.SwarmPatch) (swarmcore.SwarmEntry, json.RawMessage, error) {
	raw, err := c.do(ctx, http.MethodPatch, v2SwarmURL(swarmID), patch)
	if err != nil {
		return swarmcore.SwarmEntry{}, nil, err
	}
	var out swarmcore.SwarmEntry
	if err := decodeV2Data(raw, &out); err != nil {
		return swarmcore.SwarmEntry{}, raw, err
	}
	return out, raw, nil
}

// PauseSwarm pauses all background ticks/crons/auto-wakes for a Swarm.
func (c *V2Client) PauseSwarm(ctx context.Context, swarmID string) (swarmcore.SwarmEntry, json.RawMessage, error) {
	paused := true
	return c.UpdateSwarm(ctx, swarmID, swarmcore.SwarmPatch{Paused: &paused})
}

// ResumeSwarm resumes a paused Swarm.
func (c *V2Client) ResumeSwarm(ctx context.Context, swarmID string) (swarmcore.SwarmEntry, json.RawMessage, error) {
	paused := false
	return c.UpdateSwarm(ctx, swarmID, swarmcore.SwarmPatch{Paused: &paused})
}

// DeleteSwarm calls DELETE /api/v2/swarms/:id.
func (c *V2Client) DeleteSwarm(ctx context.Context, swarmID string) (json.RawMessage, error) {
	return c.do(ctx, http.MethodDelete, v2SwarmURL(swarmID), nil)
}

// AddMember calls POST /api/v2/swarms/:id/members.
func (c *V2Client) AddMember(ctx context.Context, swarmID string, req V2AddMemberRequest) (swarmcore.MemberView, json.RawMessage, error) {
	raw, err := c.do(ctx, http.MethodPost, v2SwarmURL(swarmID, "members"), req)
	if err != nil {
		return swarmcore.MemberView{}, nil, err
	}
	var out swarmcore.MemberView
	if err := decodeV2Data(raw, &out); err != nil {
		return swarmcore.MemberView{}, raw, err
	}
	return out, raw, nil
}

// UpdateMember calls PATCH /api/v2/swarms/:id/members/:mid (mission edit, framework/model hot-switch, pause).
func (c *V2Client) UpdateMember(ctx context.Context, swarmID, memberID string, req V2UpdateMemberRequest) (swarmcore.MemberView, json.RawMessage, error) {
	raw, err := c.do(ctx, http.MethodPatch, v2SwarmURL(swarmID, "members", url.PathEscape(memberID)), req)
	if err != nil {
		return swarmcore.MemberView{}, nil, err
	}
	var out swarmcore.MemberView
	if err := decodeV2Data(raw, &out); err != nil {
		return swarmcore.MemberView{}, raw, err
	}
	return out, raw, nil
}

// ControlMemberSession calls POST /api/v2/swarms/:id/members/:mid/session with action start|restart|stop.
func (c *V2Client) ControlMemberSession(ctx context.Context, swarmID, memberID, action string) (swarmcore.MemberView, json.RawMessage, error) {
	raw, err := c.do(ctx, http.MethodPost, v2SwarmURL(swarmID, "members", url.PathEscape(memberID), "session"), V2MemberSessionRequest{Action: action})
	if err != nil {
		return swarmcore.MemberView{}, nil, err
	}
	var out swarmcore.MemberView
	if err := decodeV2Data(raw, &out); err != nil {
		return swarmcore.MemberView{}, raw, err
	}
	return out, raw, nil
}

// RemoveMember calls DELETE /api/v2/swarms/:id/members/:mid.
func (c *V2Client) RemoveMember(ctx context.Context, swarmID, memberID string) (json.RawMessage, error) {
	return c.do(ctx, http.MethodDelete, v2SwarmURL(swarmID, "members", url.PathEscape(memberID)), nil)
}

// ListTasks calls GET /api/v2/swarms/:id/tasks.
func (c *V2Client) ListTasks(ctx context.Context, swarmID string, filter V2TaskFilter) ([]swarmcore.Task, json.RawMessage, error) {
	q := url.Values{}
	if strings.TrimSpace(filter.Assignee) != "" {
		q.Set("assignee", strings.TrimSpace(filter.Assignee))
	}
	if strings.TrimSpace(filter.Status) != "" {
		q.Set("status", strings.TrimSpace(filter.Status))
	}
	path := v2SwarmURL(swarmID, "tasks")
	if enc := q.Encode(); enc != "" {
		path += "?" + enc
	}
	raw, err := c.do(ctx, http.MethodGet, path, nil)
	if err != nil {
		return nil, nil, err
	}
	var out []swarmcore.Task
	if err := decodeV2Data(raw, &out); err != nil {
		return nil, raw, err
	}
	return out, raw, nil
}

// CreateTask calls POST /api/v2/swarms/:id/tasks.
func (c *V2Client) CreateTask(ctx context.Context, swarmID string, req V2CreateTaskRequest) (swarmcore.Task, json.RawMessage, error) {
	raw, err := c.do(ctx, http.MethodPost, v2SwarmURL(swarmID, "tasks"), req)
	if err != nil {
		return swarmcore.Task{}, nil, err
	}
	var out swarmcore.Task
	if err := decodeV2Data(raw, &out); err != nil {
		return swarmcore.Task{}, raw, err
	}
	return out, raw, nil
}

// UpdateTask calls PATCH /api/v2/swarms/:id/tasks/:tid.
func (c *V2Client) UpdateTask(ctx context.Context, swarmID, taskID string, req V2UpdateTaskRequest) (swarmcore.Task, json.RawMessage, error) {
	raw, err := c.do(ctx, http.MethodPatch, v2SwarmURL(swarmID, "tasks", url.PathEscape(taskID)), req)
	if err != nil {
		return swarmcore.Task{}, nil, err
	}
	var out swarmcore.Task
	if err := decodeV2Data(raw, &out); err != nil {
		return swarmcore.Task{}, raw, err
	}
	return out, raw, nil
}

// ListMessages calls GET /api/v2/swarms/:id/messages.
func (c *V2Client) ListMessages(ctx context.Context, swarmID string, filter V2MessageFilter) (V2MessagesResponse, json.RawMessage, error) {
	q := url.Values{}
	if strings.TrimSpace(filter.Recipient) != "" {
		q.Set("recipient", strings.TrimSpace(filter.Recipient))
	}
	if filter.After > 0 {
		q.Set("after", strconv.FormatInt(filter.After, 10))
	}
	if filter.Before > 0 {
		q.Set("before", strconv.FormatInt(filter.Before, 10))
	}
	if filter.Limit > 0 {
		q.Set("limit", strconv.Itoa(filter.Limit))
	}
	path := v2SwarmURL(swarmID, "messages")
	if enc := q.Encode(); enc != "" {
		path += "?" + enc
	}
	raw, err := c.do(ctx, http.MethodGet, path, nil)
	if err != nil {
		return V2MessagesResponse{}, nil, err
	}
	var out V2MessagesResponse
	if err := decodeV2Data(raw, &out); err != nil {
		return V2MessagesResponse{}, raw, err
	}
	return out, raw, nil
}

// SendMessage calls POST /api/v2/swarms/:id/messages.
func (c *V2Client) SendMessage(ctx context.Context, swarmID string, req V2SendMessageRequest) (swarmcore.Message, json.RawMessage, error) {
	raw, err := c.do(ctx, http.MethodPost, v2SwarmURL(swarmID, "messages"), req)
	if err != nil {
		return swarmcore.Message{}, nil, err
	}
	var out swarmcore.Message
	if err := decodeV2Data(raw, &out); err != nil {
		return swarmcore.Message{}, raw, err
	}
	return out, raw, nil
}

// PullInbox calls GET /api/v2/swarms/:id/members/:mid/inbox.
func (c *V2Client) PullInbox(ctx context.Context, swarmID, memberID string, unreadOnly, markRead bool) (V2InboxResponse, json.RawMessage, error) {
	q := url.Values{}
	q.Set("unreadOnly", strconv.FormatBool(unreadOnly))
	q.Set("markRead", strconv.FormatBool(markRead))
	path := v2SwarmURL(swarmID, "members", url.PathEscape(memberID), "inbox") + "?" + q.Encode()
	raw, err := c.do(ctx, http.MethodGet, path, nil)
	if err != nil {
		return V2InboxResponse{}, nil, err
	}
	var out V2InboxResponse
	if err := decodeV2Data(raw, &out); err != nil {
		return V2InboxResponse{}, raw, err
	}
	return out, raw, nil
}

// RenameSwarmSlug calls POST /api/v2/swarms/:id/slug-rename.
func (c *V2Client) RenameSwarmSlug(ctx context.Context, swarmID, newSlug string) (swarmcore.SwarmEntry, json.RawMessage, error) {
	raw, err := c.do(ctx, http.MethodPost, v2SwarmURL(swarmID, "slug-rename"), map[string]string{"slug": newSlug})
	if err != nil {
		return swarmcore.SwarmEntry{}, nil, err
	}
	var out swarmcore.SwarmEntry
	if err := decodeV2Data(raw, &out); err != nil {
		return swarmcore.SwarmEntry{}, raw, err
	}
	return out, raw, nil
}

// RenameMemberSlug calls POST /api/v2/swarms/:id/members/:mid/slug-rename.
func (c *V2Client) RenameMemberSlug(ctx context.Context, swarmID, memberRef, newSlug string) (swarmcore.MemberView, json.RawMessage, error) {
	raw, err := c.do(ctx, http.MethodPost, v2SwarmURL(swarmID, "members", url.PathEscape(memberRef), "slug-rename"), map[string]string{"slug": newSlug})
	if err != nil {
		return swarmcore.MemberView{}, nil, err
	}
	var out swarmcore.MemberView
	if err := decodeV2Data(raw, &out); err != nil {
		return swarmcore.MemberView{}, raw, err
	}
	return out, raw, nil
}

// ListArtifacts calls GET /api/v2/swarms/:id/artifacts.
func (c *V2Client) ListArtifacts(ctx context.Context, swarmID string, filter V2ArtifactFilter) ([]swarmcore.Artifact, json.RawMessage, error) {
	q := url.Values{}
	if strings.TrimSpace(filter.TaskID) != "" {
		q.Set("taskId", strings.TrimSpace(filter.TaskID))
	}
	if strings.TrimSpace(filter.Kind) != "" {
		q.Set("kind", strings.TrimSpace(filter.Kind))
	}
	if strings.TrimSpace(filter.Archived) != "" {
		q.Set("archived", strings.TrimSpace(filter.Archived))
	}
	if filter.Limit > 0 {
		q.Set("limit", strconv.Itoa(filter.Limit))
	}
	path := v2SwarmURL(swarmID, "artifacts")
	if enc := q.Encode(); enc != "" {
		path += "?" + enc
	}
	raw, err := c.do(ctx, http.MethodGet, path, nil)
	if err != nil {
		return nil, nil, err
	}
	var out []swarmcore.Artifact
	if err := decodeV2Data(raw, &out); err != nil {
		return nil, raw, err
	}
	return out, raw, nil
}

// SubmitArtifact calls POST /api/v2/swarms/:id/artifacts.
func (c *V2Client) SubmitArtifact(ctx context.Context, swarmID string, req V2SubmitArtifactRequest) (swarmcore.SubmitArtifactResult, json.RawMessage, error) {
	raw, err := c.do(ctx, http.MethodPost, v2SwarmURL(swarmID, "artifacts"), req)
	if err != nil {
		return swarmcore.SubmitArtifactResult{}, nil, err
	}
	var out swarmcore.SubmitArtifactResult
	if err := decodeV2Data(raw, &out); err != nil {
		return swarmcore.SubmitArtifactResult{}, raw, err
	}
	return out, raw, nil
}

// ArchiveArtifact calls PATCH /api/v2/swarms/:id/artifacts/:aid.
func (c *V2Client) ArchiveArtifact(ctx context.Context, swarmID, artifactID string, archived bool) (swarmcore.Artifact, json.RawMessage, error) {
	raw, err := c.do(ctx, http.MethodPatch, v2SwarmURL(swarmID, "artifacts", url.PathEscape(artifactID)), map[string]bool{"archived": archived})
	if err != nil {
		return swarmcore.Artifact{}, nil, err
	}
	var out swarmcore.Artifact
	if err := decodeV2Data(raw, &out); err != nil {
		return swarmcore.Artifact{}, raw, err
	}
	return out, raw, nil
}

// DeleteArtifact calls DELETE /api/v2/swarms/:id/artifacts/:aid.
func (c *V2Client) DeleteArtifact(ctx context.Context, swarmID, artifactID string) (json.RawMessage, error) {
	return c.do(ctx, http.MethodDelete, v2SwarmURL(swarmID, "artifacts", url.PathEscape(artifactID)), nil)
}

// ReadMemory calls GET /api/v2/swarms/:id/memory.
func (c *V2Client) ReadMemory(ctx context.Context, swarmID, scope, memberRef string) (swarmcore.MemoryDocument, json.RawMessage, error) {
	q := url.Values{}
	if strings.TrimSpace(scope) != "" {
		q.Set("scope", strings.TrimSpace(scope))
	}
	if strings.TrimSpace(memberRef) != "" {
		q.Set("member", strings.TrimSpace(memberRef))
	}
	path := v2SwarmURL(swarmID, "memory")
	if enc := q.Encode(); enc != "" {
		path += "?" + enc
	}
	raw, err := c.do(ctx, http.MethodGet, path, nil)
	if err != nil {
		return swarmcore.MemoryDocument{}, nil, err
	}
	var out swarmcore.MemoryDocument
	if err := decodeV2Data(raw, &out); err != nil {
		return swarmcore.MemoryDocument{}, raw, err
	}
	return out, raw, nil
}

// WriteMemory calls PUT /api/v2/swarms/:id/memory.
func (c *V2Client) WriteMemory(ctx context.Context, swarmID string, req swarmcore.WriteMemoryRequest) (swarmcore.MemoryDocument, json.RawMessage, error) {
	raw, err := c.do(ctx, http.MethodPut, v2SwarmURL(swarmID, "memory"), req)
	if err != nil {
		return swarmcore.MemoryDocument{}, nil, err
	}
	var out swarmcore.MemoryDocument
	if err := decodeV2Data(raw, &out); err != nil {
		return swarmcore.MemoryDocument{}, raw, err
	}
	return out, raw, nil
}

// AppendMemory calls POST /api/v2/swarms/:id/memory/append.
func (c *V2Client) AppendMemory(ctx context.Context, swarmID string, req swarmcore.AppendMemoryRequest) (swarmcore.MemoryDocument, json.RawMessage, error) {
	raw, err := c.do(ctx, http.MethodPost, v2SwarmURL(swarmID, "memory", "append"), req)
	if err != nil {
		return swarmcore.MemoryDocument{}, nil, err
	}
	var out swarmcore.MemoryDocument
	if err := decodeV2Data(raw, &out); err != nil {
		return swarmcore.MemoryDocument{}, raw, err
	}
	return out, raw, nil
}

// CompactMemory calls POST /api/v2/swarms/:id/memory/compact.
func (c *V2Client) CompactMemory(ctx context.Context, swarmID string, req swarmcore.CompactMemoryRequest) (swarmcore.MemoryCompactResult, json.RawMessage, error) {
	raw, err := c.do(ctx, http.MethodPost, v2SwarmURL(swarmID, "memory", "compact"), req)
	if err != nil {
		return swarmcore.MemoryCompactResult{}, nil, err
	}
	var out swarmcore.MemoryCompactResult
	if err := decodeV2Data(raw, &out); err != nil {
		return swarmcore.MemoryCompactResult{}, raw, err
	}
	return out, raw, nil
}

// MemoryStatus calls GET /api/v2/swarms/:id/memory/status.
func (c *V2Client) MemoryStatus(ctx context.Context, swarmID string) (swarmcore.MemoryStatusReport, json.RawMessage, error) {
	raw, err := c.do(ctx, http.MethodGet, v2SwarmURL(swarmID, "memory", "status"), nil)
	if err != nil {
		return swarmcore.MemoryStatusReport{}, nil, err
	}
	var out swarmcore.MemoryStatusReport
	if err := decodeV2Data(raw, &out); err != nil {
		return swarmcore.MemoryStatusReport{}, raw, err
	}
	return out, raw, nil
}

// ListCrons calls GET /api/v2/swarms/:id/crons.
func (c *V2Client) ListCrons(ctx context.Context, swarmID string) ([]swarmcore.CronJob, json.RawMessage, error) {
	raw, err := c.do(ctx, http.MethodGet, v2SwarmURL(swarmID, "crons"), nil)
	if err != nil {
		return nil, nil, err
	}
	var out []swarmcore.CronJob
	if err := decodeV2Data(raw, &out); err != nil {
		return nil, raw, err
	}
	return out, raw, nil
}

// CreateCron calls POST /api/v2/swarms/:id/crons.
func (c *V2Client) CreateCron(ctx context.Context, swarmID string, req V2CreateCronRequest) (swarmcore.CronJob, json.RawMessage, error) {
	raw, err := c.do(ctx, http.MethodPost, v2SwarmURL(swarmID, "crons"), req)
	if err != nil {
		return swarmcore.CronJob{}, nil, err
	}
	var out swarmcore.CronJob
	if err := decodeV2Data(raw, &out); err != nil {
		return swarmcore.CronJob{}, raw, err
	}
	return out, raw, nil
}

// UpdateCron calls PATCH /api/v2/swarms/:id/crons/:cid.
func (c *V2Client) UpdateCron(ctx context.Context, swarmID, cronID string, req V2UpdateCronRequest) (swarmcore.CronJob, json.RawMessage, error) {
	raw, err := c.do(ctx, http.MethodPatch, v2SwarmURL(swarmID, "crons", url.PathEscape(cronID)), req)
	if err != nil {
		return swarmcore.CronJob{}, nil, err
	}
	var out swarmcore.CronJob
	if err := decodeV2Data(raw, &out); err != nil {
		return swarmcore.CronJob{}, raw, err
	}
	return out, raw, nil
}

// DeleteCron calls DELETE /api/v2/swarms/:id/crons/:cid.
func (c *V2Client) DeleteCron(ctx context.Context, swarmID, cronID string) (json.RawMessage, error) {
	return c.do(ctx, http.MethodDelete, v2SwarmURL(swarmID, "crons", url.PathEscape(cronID)), nil)
}
