package sessions

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/gin-gonic/gin"
	"github.com/google/uuid"
	"github.com/ybz21/Roami/internal/api/conversations"
	"github.com/ybz21/Roami/internal/session"
	"github.com/ybz21/Roami/internal/terminal"

	sessionbackend "github.com/ybz21/Roami/internal/session/backend"

	sessmeta "github.com/ybz21/Roami/internal/session/store"
)

func (a *Handler) resolveSessionIdentity(ctx context.Context, name string) (string, error) {
	return a.observeSessionIdentity(ctx, name, false)
}

func (a *Handler) observeSessionIdentity(ctx context.Context, name string, includeExited bool) (string, error) {
	if a.NativeBackend == nil {
		return "", fmt.Errorf("LIFECYCLE_UNAVAILABLE")
	}
	observeCtx, cancel := context.WithTimeout(ctx, 3*time.Second)
	defer cancel()
	st, err := a.NativeBackend.Observe(observeCtx, name)
	if errors.Is(err, sessionbackend.ErrSessionNotFound) && st.Status == sessionbackend.StatusExited {
		return "", nil
	}
	if err != nil {
		return "", err
	}
	if st.Status == sessionbackend.StatusExited && !includeExited {
		return "", nil
	}
	if (st.Status == sessionbackend.StatusAlive || st.Status == sessionbackend.StatusExited) &&
		st.Backend == sessionbackend.BackendNative && st.HostInstanceID != "" && st.SessionID == name {
		return conversations.NativeIdentity(st.HostInstanceID, st.SessionID), nil
	}
	return "", fmt.Errorf("LIFECYCLE_UNAVAILABLE")
}

func (a *Handler) submitNativeText(ctx context.Context, name, payload string, enter bool) error {
	return a.submitNativeInput(ctx, name, payload, enter, "")
}

func (a *Handler) submitNativeInput(ctx context.Context, name, payload string, enter bool, requireAppErrCode string) error {
	requireApplication := requireAppErrCode != ""
	if a.NativeBackend == nil {
		if requireApplication {
			return errors.New(requireAppErrCode)
		}
		return fmt.Errorf("native terminal backend unavailable")
	}
	unlock, err := lifecycleRuntime(ctx).InputLease("=" + name)
	if err != nil {
		return err
	}
	defer unlock()
	subCtx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	target := sessionbackend.Target{SessionID: name}
	var inputVersion *sessionbackend.InputVersion
	if requireApplication {
		st, err := a.NativeBackend.Observe(subCtx, name)
		pane, ok := st.ProcessForPane(st.ActivePaneID)
		if err != nil || st.Backend != sessionbackend.BackendNative || st.Status != sessionbackend.StatusAlive || !ok {
			return errors.New(requireAppErrCode)
		}
		target.PaneID = pane.PaneID
		capture, err := a.NativeBackend.Capture(subCtx, target, sessionbackend.CaptureOpts{IncludeInputVersion: true, Lines: 1})
		if err != nil || capture.InputVersion == nil || !terminal.HasForegroundApplication(pane.PID, pane.ProcessID) {
			return errors.New(requireAppErrCode)
		}
		inputVersion = capture.InputVersion
	}
	_, err = a.NativeBackend.Submit(subCtx, target, sessionbackend.SubmitReq{
		RequestID:                    "api-" + uuid.NewString(),
		Payload:                      payload,
		SubmitEnter:                  enter,
		BracketedPaste:               false,
		ExpectedInputVersion:         inputVersion,
		RequireForegroundApplication: requireApplication,
	})
	if requireApplication && (errors.Is(err, sessionbackend.ErrInputChanged) ||
		errors.Is(err, sessionbackend.ErrForegroundApplicationRequired) || errors.Is(err, sessionbackend.ErrUnsupported) ||
		errors.Is(err, sessionbackend.ErrSessionNotFound) || errors.Is(err, sessionbackend.ErrPaneNotFound)) {
		return errors.New(requireAppErrCode)
	}
	return err
}

func (a *Handler) forkNativeSession(ctx context.Context, parent, label, dir string) (string, error) {
	if a.NativeBackend == nil {
		return "", fmt.Errorf("native terminal backend unavailable")
	}
	rt := lifecycleRuntime(ctx)
	release, err := rt.InputLease("=" + parent)
	if err != nil {
		return "", err
	}
	defer release()
	identity, err := a.resolveSessionIdentity(ctx, parent)
	if err != nil || identity == "" {
		return "", fmt.Errorf("LIFECYCLE_PARENT_UNAVAILABLE")
	}
	dir = strings.TrimSpace(dir)
	if dir == "" {
		if st, ok := a.NativeSession(ctx, parent); ok {
			dir = strings.TrimSpace(st.Cwd)
		}
		if dir == "" {
			dir = a.WT.SessionHome(parent)
		}
	}
	ref, err := a.createNativeSessionRef(ctx, "", label, dir)
	if err != nil {
		return "", err
	}
	meta := sessmeta.New(rt.HomeDir)
	meta.DataDir = rt.DataDir
	repoRoot := ""
	if dir != "" {
		if repo, err := a.WT.ResolveRepo(ctx, dir); err == nil {
			repoRoot = repo.Root
		}
	}
	projectID := a.resolveSessionProjectID("", dir, repoRoot)
	_ = meta.Put(sessmeta.Row{
		Session:        ref.SessionID,
		Label:          strings.TrimSpace(label),
		Parent:         parent,
		CreatedBy:      "fork",
		InitialCwd:     dir,
		ProjectID:      projectID,
		Backend:        string(sessionbackend.BackendNative),
		HostInstanceID: ref.HostInstanceID,
	})
	if dir != "" {
		if repoRoot != "" {
			_ = meta.SetHome(ref.SessionID, dir, repoRoot)
		}
		if projectID != "" {
			_ = meta.SetProject(ref.SessionID, projectID)
		}
		a.WT.BindSessionHome(ref.SessionID, dir)
	}
	return ref.SessionID, nil
}

func (a *Handler) NativeSession(ctx context.Context, name string) (sessionbackend.SessionState, bool) {
	if a.NativeBackend == nil || name == "" {
		return sessionbackend.SessionState{}, false
	}
	obsCtx, cancel := context.WithTimeout(ctx, 3*time.Second)
	defer cancel()
	st, err := a.NativeBackend.Observe(obsCtx, name)
	if err != nil || st.Backend != sessionbackend.BackendNative {
		return sessionbackend.SessionState{}, false
	}
	return st, true
}

func (a *Handler) ListNativeSummaries(ctx context.Context) []sessionbackend.SessionSummary {
	rows, _ := a.ObserveNativeSummaries(ctx)
	return rows
}

func (a *Handler) ObserveNativeSummaries(ctx context.Context) ([]sessionbackend.SessionSummary, error) {
	if a.NativeBackend == nil {
		return nil, nil
	}
	listCtx, cancel := context.WithTimeout(ctx, 3*time.Second)
	defer cancel()
	rows, err := a.NativeBackend.List(listCtx)
	if err != nil {
		return nil, err
	}
	out := make([]sessionbackend.SessionSummary, 0, len(rows))
	for _, r := range rows {
		if r.Backend == sessionbackend.BackendNative {
			out = append(out, r)
		}
	}
	return out, nil
}

func (a *Handler) NativeAgentPanes(ctx context.Context, rows []sessionbackend.SessionSummary) []conversations.Pane {
	var panes []conversations.Pane
	for _, row := range rows {
		if row.Status != sessionbackend.StatusAlive || row.HostInstanceID == "" {
			continue
		}
		pid, dir, pane := row.PID, row.Dir, row.ID
		if pid == 0 {
			// Older hosts report the active pane PID through Observe.
			st, ok := a.NativeSession(ctx, row.ID)
			if !ok || st.HostInstanceID != row.HostInstanceID || st.Status != sessionbackend.StatusAlive {
				continue
			}
			pid, dir, pane = st.PID, st.Cwd, st.ActivePaneID
		}
		panes = append(panes, conversations.Pane{Session: row.ID, Dir: dir, ID: pane, Identity: conversations.NativeIdentity(row.HostInstanceID, row.ID), PID: pid, Activity: row.LastActivityAt.Unix(), Active: true})
	}
	return panes
}

func (a *Handler) CaptureAgentScreen(ctx context.Context, name string, lines int, native bool) string {
	text, _, _, _ := a.CaptureAgentScreenWithSize(ctx, name, lines, native)
	return text
}

func (a *Handler) CaptureAgentScreenWithSize(ctx context.Context, name string, lines int, native bool) (string, int, int, bool) {
	if !native || a.NativeBackend == nil {
		return "", 0, 0, false
	}
	ctx, cancel := context.WithTimeout(ctx, 3*time.Second)
	defer cancel()
	result, err := a.NativeBackend.Capture(ctx, sessionbackend.Target{SessionID: name}, sessionbackend.CaptureOpts{Lines: lines})
	if err != nil {
		return "", 0, 0, false
	}
	return result.Text, int(result.Mode.Cols), int(result.Mode.Rows), true
}

// mergeNativeSessionsJSON merges native roami-term sessions into /api/sessions JSON output
// (supporting both flat array and tree=1 format) without disturbing tmux rows.
func (a *Handler) mergeNativeSessionsJSON(ctx context.Context, raw []byte) []byte {
	return MergeNativeSessionRows(raw, a.ListNativeSummaries(ctx))
}

func MergeNativeSessionRows(raw []byte, nativeRows []sessionbackend.SessionSummary) []byte {
	if len(nativeRows) == 0 {
		return raw
	}
	var items []map[string]any
	if err := json.Unmarshal(raw, &items); err != nil {
		return raw
	}
	seen := make(map[string]bool, len(items))
	for _, it := range items {
		if n, ok := it["name"].(string); ok {
			seen[n] = true
		}
	}
	for _, s := range nativeRows {
		if seen[s.ID] {
			continue
		}
		label := s.Label
		if label == "" {
			label = s.ID
		}
		state := "live"
		if s.Status == sessionbackend.StatusExited {
			state = "exited"
		}
		items = append(items, map[string]any{
			"name":           s.ID,
			"id":             s.ID,
			"label":          label,
			"backend":        string(s.Backend),
			"hostInstanceId": s.HostInstanceID,
			"windows":        s.Windows,
			"created":        strconv.FormatInt(s.CreatedAt.Unix(), 10),
			"last_activity":  strconv.FormatInt(s.LastActivityAt.Unix(), 10),
			"attached":       s.Attached,
			"state":          state,
			"dir":            s.Dir,
		})
	}
	out, err := json.Marshal(items)
	if err != nil {
		return raw
	}
	return out
}

func (a *Handler) createNativeSession(ctx context.Context, sessionID, label, dir string) (string, error) {
	ref, err := a.createNativeSessionRef(ctx, sessionID, label, dir)
	if err != nil {
		return "", err
	}
	rt := lifecycleRuntime(ctx)
	meta := sessmeta.New(rt.HomeDir)
	meta.DataDir = rt.DataDir
	if err := meta.Put(sessmeta.Row{
		Session: ref.SessionID, Label: ref.Label, InitialCwd: strings.TrimSpace(dir), CreatedBy: "new",
		Backend: string(ref.Backend), HostInstanceID: ref.HostInstanceID,
	}); err != nil {
		cleanup, cancel := context.WithTimeout(context.WithoutCancel(ctx), 3*time.Second)
		defer cancel()
		return "", errors.Join(err, a.NativeBackend.Close(cleanup, ref.SessionID))
	}
	return ref.SessionID, nil
}

func (a *Handler) createNativeSessionRef(ctx context.Context, sessionID, label, dir string) (sessionbackend.SessionRef, error) {
	createCtx, cancel := context.WithTimeout(ctx, 6*time.Second)
	defer cancel()
	rt := lifecycleRuntime(createCtx)
	return rt.CreateNativeSession(createCtx, a.NativeBackend, sessionbackend.CreateSpec{
		SessionID:  sessionID,
		Label:      strings.TrimSpace(label),
		Dir:        strings.TrimSpace(dir),
		LoginShell: true,
	})
}

func (a *Handler) writeNativeKeys(c *gin.Context, name string, keys []string) {
	var buf []byte
	for _, k := range keys {
		if !session.ValidKey(k) {
			c.JSON(http.StatusBadRequest, gin.H{"error": gin.H{"code": "BAD_KEY", "message": k}})
			return
		}
		b, _ := sessionbackend.KeyBytes(k)
		buf = append(buf, b...)
	}
	ctx, cancel := context.WithTimeout(c.Request.Context(), 5*time.Second)
	defer cancel()
	target := sessionbackend.Target{SessionID: name}
	lease, err := a.NativeBackend.ClaimControl(ctx, target, "api-keys-"+uuid.NewString())
	if err != nil {
		c.JSON(http.StatusInternalServerError, gin.H{"error": gin.H{"code": "NATIVE_ERROR", "message": err.Error()}})
		return
	}
	defer func() {
		_ = a.NativeBackend.ReleaseControl(context.Background(), target, lease.Controller, lease.ControlGen)
	}()
	if err := a.NativeBackend.WriteInput(ctx, target, lease.ControlGen, buf); err != nil {
		c.JSON(http.StatusInternalServerError, gin.H{"error": gin.H{"code": "NATIVE_ERROR", "message": err.Error()}})
		return
	}
	c.JSON(http.StatusOK, gin.H{"data": "ok"})
}
