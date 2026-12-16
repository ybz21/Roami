// Package agentapi adapts Roami's built-in model API loop (via driver/api.RuntimeClient
// and the host sessmeta ledger) into the unified sessionbackend.SessionBackend contract.
package agentapi

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/google/uuid"
	sessionbackend "github.com/ybz21/Roami/internal/session/backend"
	driverapi "github.com/ybz21/Roami/internal/session/driver/api"
	sessmeta "github.com/ybz21/Roami/internal/session/store"
	"github.com/ybz21/Roami/internal/storage"
)

const IdentityPrefix = "agent-native:"

// Identity formats the host-level session identity for a built-in API runtime session UUID.
func Identity(agentUUID string) string {
	return IdentityPrefix + agentUUID
}

// Backend implements sessionbackend.SessionBackend for host-managed Roami API agent sessions.
type Backend struct {
	resolvePaths func() (homeDir, dataDir string, err error)
}

var _ sessionbackend.SessionBackend = (*Backend)(nil)

// New creates a SessionBackend adapter bound to fixed directories.
// Passing empty homeDir/dataDir resolves paths dynamically via storage.ResolvePaths.
func New(homeDir, dataDir string) *Backend {
	return &Backend{
		resolvePaths: func() (string, string, error) {
			if homeDir != "" && dataDir != "" {
				return homeDir, dataDir, nil
			}
			paths, err := storage.ResolvePaths(homeDir, dataDir)
			if err != nil {
				return "", "", err
			}
			return paths.Home, paths.Data, nil
		},
	}
}

func (b *Backend) storeAndClient() (*sessmeta.Store, *driverapi.RuntimeClient, error) {
	homeDir, dataDir, err := b.resolvePaths()
	if err != nil {
		return nil, nil, err
	}
	meta := sessmeta.New(homeDir)
	meta.DataDir = dataDir
	return meta, driverapi.NewRuntimeClient(homeDir, dataDir), nil
}

func (b *Backend) Kind() sessionbackend.BackendKind {
	return sessionbackend.BackendAgentAPI
}

func (b *Backend) Capabilities() sessionbackend.CapabilitySet {
	return sessionbackend.CapabilitySet{
		ManagedSubmit: true,
	}
}

func (b *Backend) Create(ctx context.Context, spec sessionbackend.CreateSpec) (sessionbackend.SessionRef, error) {
	_, client, err := b.storeAndClient()
	if err != nil {
		return sessionbackend.SessionRef{}, err
	}
	envMap := make(map[string]string, len(spec.Env))
	for _, entry := range spec.Env {
		if k, v, ok := strings.Cut(entry, "="); ok && k != "" {
			envMap[k] = v
		}
	}
	requestKey := spec.OperationID
	if requestKey == "" {
		requestKey = "session:" + spec.SessionID
	}
	created, err := client.CreateSession(ctx, driverapi.CreateSessionInput{
		RequestKey:    requestKey,
		Title:         spec.Label,
		Task:          spec.Task,
		Directory:     spec.Dir,
		StartupPrompt: spec.StartupPrompt,
		Env:           envMap,
	})
	if err != nil {
		return sessionbackend.SessionRef{}, err
	}
	return sessionbackend.SessionRef{
		SessionID:        spec.SessionID,
		Label:            spec.Label,
		Backend:          sessionbackend.BackendAgentAPI,
		ProcessID:        Identity(created.AgentUUID),
		AgentSessionUUID: created.AgentUUID,
		TaskID:           created.TaskID,
	}, nil
}

func (b *Backend) lookupRow(sessionID string) (*sessmeta.Store, *driverapi.RuntimeClient, sessmeta.Row, error) {
	meta, client, err := b.storeAndClient()
	if err != nil {
		return nil, nil, sessmeta.Row{}, err
	}
	row, ok := meta.Get(sessionID)
	if !ok || row.Status != "live" || row.Backend != string(sessionbackend.BackendAgentAPI) || row.AgentUUID == "" {
		return nil, nil, sessmeta.Row{}, sessionbackend.ErrSessionNotFound
	}
	return meta, client, row, nil
}

func (b *Backend) Observe(ctx context.Context, sessionID string) (sessionbackend.SessionState, error) {
	meta, client, row, err := b.lookupRow(sessionID)
	if err != nil {
		return sessionbackend.SessionState{SessionID: sessionID, Backend: sessionbackend.BackendAgentAPI, Status: sessionbackend.StatusExited}, err
	}
	rec, err := client.GetSession(ctx, row.AgentUUID)
	if errors.Is(err, driverapi.ErrSessionNotFound) {
		_ = meta.OnKill(sessionID)
		return sessionbackend.SessionState{SessionID: sessionID, Backend: sessionbackend.BackendAgentAPI, Status: sessionbackend.StatusExited}, sessionbackend.ErrSessionNotFound
	}
	if err != nil {
		return sessionbackend.SessionState{SessionID: sessionID, Backend: sessionbackend.BackendAgentAPI, Status: sessionbackend.StatusUnknown}, err
	}
	if rec.Lifecycle == "closed" {
		_ = meta.OnKill(sessionID)
		return sessionbackend.SessionState{SessionID: sessionID, Backend: sessionbackend.BackendAgentAPI, Status: sessionbackend.StatusExited}, sessionbackend.ErrSessionNotFound
	}
	running, waiting := runtimeTaskStateFlags(rec.TaskState)
	dir := row.Dir()
	if dir == "" {
		dir = rec.Directory
	}
	lastAct := parseTimestamp(row.LastSeen)
	if rec.LastActivity > 0 {
		lastAct = time.Unix(int64(rec.LastActivity), 0)
	}
	createdAt := parseTimestamp(row.CreatedAt)
	if createdAt.IsZero() {
		createdAt = lastAct
	}
	label := strings.TrimSpace(row.Label)
	if label == "" {
		label = strings.TrimSpace(rec.Title)
	}
	if label == "" {
		label = row.Session
	}
	return sessionbackend.SessionState{
		SessionID:        row.Session,
		Label:            label,
		Backend:          sessionbackend.BackendAgentAPI,
		Status:           sessionbackend.StatusAlive,
		ProcessID:        Identity(row.AgentUUID),
		Cwd:              dir,
		HomeDir:          dir,
		CreatedAt:        createdAt,
		LastActivityAt:   lastAct,
		AgentKind:        driverapi.KindNative,
		AgentSessionUUID: row.AgentUUID,
		Running:          running,
		Waiting:          waiting,
	}, nil
}

func (b *Backend) List(ctx context.Context) ([]sessionbackend.SessionSummary, error) {
	meta, client, err := b.storeAndClient()
	if err != nil {
		return nil, err
	}
	rows := meta.LiveByBackend(string(sessionbackend.BackendAgentAPI))
	if len(rows) == 0 {
		return nil, nil
	}
	exists, err := client.SocketExists()
	if err != nil || !exists {
		return nil, err
	}
	listCtx, cancel := context.WithTimeout(ctx, 3*time.Second)
	defer cancel()
	records, err := client.ListSessions(listCtx)
	if err != nil {
		return nil, err
	}
	byUUID := make(map[string]driverapi.RuntimeSessionRecord, len(records))
	for _, rec := range records {
		if rec.NativeSessionID != "" {
			byUUID[rec.NativeSessionID] = rec
		}
	}
	out := make([]sessionbackend.SessionSummary, 0, len(rows))
	for _, row := range rows {
		if row.AgentUUID == "" {
			continue
		}
		rec, found := byUUID[row.AgentUUID]
		if !found || rec.Lifecycle == "closed" {
			_ = meta.OnKill(row.Session)
			continue
		}
		running, waiting := runtimeTaskStateFlags(rec.TaskState)
		dir := row.Dir()
		if dir == "" {
			dir = rec.Directory
		}
		label := strings.TrimSpace(row.Label)
		if label == "" {
			label = strings.TrimSpace(rec.Title)
		}
		if label == "" {
			label = row.Session
		}
		lastAct := parseTimestamp(row.LastSeen)
		if rec.LastActivity > 0 {
			lastAct = time.Unix(int64(rec.LastActivity), 0)
		}
		createdAt := parseTimestamp(row.CreatedAt)
		if createdAt.IsZero() {
			createdAt = lastAct
		}
		out = append(out, sessionbackend.SessionSummary{
			ID:               row.Session,
			Label:            label,
			Backend:          sessionbackend.BackendAgentAPI,
			Status:           sessionbackend.StatusAlive,
			CreatedAt:        createdAt,
			LastActivityAt:   lastAct,
			Dir:              dir,
			HomeDir:          dir,
			AgentKind:        driverapi.KindNative,
			AgentSessionUUID: row.AgentUUID,
			Running:          running,
			Waiting:          waiting,
		})
	}
	return out, nil
}

func (b *Backend) Close(ctx context.Context, sessionID string) error {
	meta, client, row, err := b.lookupRow(sessionID)
	if err != nil {
		return err
	}
	rec, err := client.GetSession(ctx, row.AgentUUID)
	if err != nil && !errors.Is(err, driverapi.ErrSessionNotFound) {
		return err
	}
	if err == nil && rec.Lifecycle != "closed" && rec.TaskID != "" {
		if err := client.CloseAndWaitTask(ctx, rec.TaskID); err != nil {
			return err
		}
	}
	return meta.OnKill(sessionID)
}

func (b *Backend) Rename(ctx context.Context, sessionID, label string) error {
	meta, client, row, err := b.lookupRow(sessionID)
	if err != nil {
		return err
	}
	if err := meta.SetLabel(sessionID, label); err != nil {
		return err
	}
	_ = client.RenameSession(ctx, row.AgentUUID, label)
	return nil
}

func (b *Backend) Submit(ctx context.Context, target sessionbackend.Target, req sessionbackend.SubmitReq) (sessionbackend.SubmitReceipt, error) {
	_, client, row, err := b.lookupRow(target.SessionID)
	if err != nil {
		return sessionbackend.SubmitReceipt{}, err
	}
	rec, err := client.GetSession(ctx, row.AgentUUID)
	if err != nil {
		return sessionbackend.SubmitReceipt{}, err
	}
	if rec.Lifecycle == "closed" || rec.TaskID == "" {
		return sessionbackend.SubmitReceipt{}, sessionbackend.ErrSessionNotFound
	}
	reqID := strings.TrimSpace(req.RequestID)
	if reqID == "" {
		reqID = uuid.NewString()
	}
	if err := client.SteerTask(ctx, rec.TaskID, rec.Revision, req.Payload, reqID); err != nil {
		return sessionbackend.SubmitReceipt{}, err
	}
	return sessionbackend.SubmitReceipt{
		RequestID: reqID,
		Accepted:  true,
		At:        time.Now(),
	}, nil
}

func (b *Backend) WriteInput(ctx context.Context, target sessionbackend.Target, _ uint64, data []byte) error {
	if !bytes.ContainsAny(data, "\x1b\x03") {
		return sessionbackend.ErrUnsupported
	}
	_, client, row, err := b.lookupRow(target.SessionID)
	if err != nil {
		return err
	}
	rec, err := client.GetSession(ctx, row.AgentUUID)
	if err != nil {
		return err
	}
	if rec.Lifecycle == "closed" || rec.TaskID == "" {
		return sessionbackend.ErrSessionNotFound
	}
	return client.CancelTask(ctx, rec.TaskID, rec.Revision)
}

func (b *Backend) Capture(ctx context.Context, target sessionbackend.Target, opts sessionbackend.CaptureOpts) (sessionbackend.CaptureResult, error) {
	_, client, row, err := b.lookupRow(target.SessionID)
	if err != nil {
		return sessionbackend.CaptureResult{}, err
	}
	limit := 80
	if opts.Lines > 0 && opts.Lines < limit {
		limit = opts.Lines
	}
	msgs, err := client.GetConversation(ctx, row.AgentUUID, limit)
	if err != nil {
		return sessionbackend.CaptureResult{}, err
	}
	parts := make([]string, 0, len(msgs))
	for _, msg := range msgs {
		text := strings.TrimSpace(msg.Content.Text)
		if text != "" {
			parts = append(parts, fmt.Sprintf("[%s] %s", msg.Role, text))
		}
	}
	out := strings.Join(parts, "\n\n")
	if opts.Lines > 0 && out != "" {
		lines := strings.Split(out, "\n")
		if len(lines) > opts.Lines {
			out = strings.Join(lines[len(lines)-opts.Lines:], "\n")
		}
	}
	return sessionbackend.CaptureResult{Text: out}, nil
}

func (b *Backend) Attach(context.Context, sessionbackend.Target, sessionbackend.AttachOpts) (sessionbackend.PaneStream, error) {
	return nil, sessionbackend.ErrUnsupported
}

func (b *Backend) ClaimControl(context.Context, sessionbackend.Target, string) (sessionbackend.ControlLease, error) {
	return sessionbackend.ControlLease{}, sessionbackend.ErrUnsupported
}

func (b *Backend) ReleaseControl(context.Context, sessionbackend.Target, string, uint64) error {
	return sessionbackend.ErrUnsupported
}

func (b *Backend) Resize(context.Context, sessionbackend.Target, uint64, uint16, uint16) error {
	return sessionbackend.ErrUnsupported
}

func (b *Backend) MoveCursor(context.Context, sessionbackend.Target, uint64, int, int) error {
	return sessionbackend.ErrUnsupported
}

func parseTimestamp(raw string) time.Time {
	if raw == "" {
		return time.Time{}
	}
	if t, err := time.Parse(time.RFC3339, raw); err == nil {
		return t
	}
	return time.Time{}
}

func runtimeTaskStateFlags(taskState string) (running, waiting bool) {
	switch taskState {
	case "queued", "preparing", "running", "verifying", "cancelling":
		return true, false
	case "waiting_user":
		return false, true
	default:
		return false, false
	}
}
