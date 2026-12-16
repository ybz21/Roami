package sessions

import (
	"bytes"
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strings"
	"time"

	agentruntime "github.com/ybz21/Roami/internal/agent/runtime"
	agentapi "github.com/ybz21/Roami/internal/api/agent"
	runtime "github.com/ybz21/Roami/internal/runtime"
	life "github.com/ybz21/Roami/internal/session/lifecycle"
)

const nativeAgentPrefix = "roami:"

var errNativeSessionNotFound = errors.New("NATIVE_SESSION_NOT_FOUND")

type lifecycleNativeAgentSession struct {
	SessionID string `json:"sessionId,omitempty"`
	TaskID    string `json:"taskId,omitempty"`
}

func isNativeAgentCreate(intent life.Intent) bool {
	return intent.Launch != nil && intent.Launch.Agent == "native"
}

func nativeSessionID(resource string) string {
	if !strings.HasPrefix(resource, nativeAgentPrefix) {
		return ""
	}
	return strings.TrimPrefix(resource, nativeAgentPrefix)
}

func newNativeSessionID(now time.Time) string {
	var raw [6]byte
	_, _ = rand.Read(raw[:])
	utc := now.UTC()
	return fmt.Sprintf("%s%03dZ-%s", utc.Format("20060102T150405"), utc.Nanosecond()/1_000_000, hex.EncodeToString(raw[:]))
}

func lifecycleWorktreeSlug(o life.Operation) string {
	if ident := nativeSessionID(o.ResourceID); ident != "" {
		return ident
	}
	return o.ResourceID
}

func truncateRunes(value string, max int) string {
	runes := []rune(value)
	if len(runes) <= max {
		return value
	}
	return string(runes[:max])
}

func buildNativeStartupPrompt(o life.Operation, prepared lifecycleWorkspace) (string, error) {
	launch := o.Intent.Launch
	if launch == nil || strings.TrimSpace(launch.Preamble) == "" {
		return "", nil
	}
	guide, err := agentapi.ReadCapabilities()
	if err != nil {
		return "", err
	}
	executionGuide, err := agentapi.ReadSessionExecutionGuide()
	if err != nil {
		return "", err
	}
	guide = strings.TrimSpace(executionGuide + "\n\n" + strings.TrimSpace(guide))
	fileBase := launch.FileBase
	if !(fileBase == "/api/file" || (strings.HasPrefix(fileBase, "/n/") && strings.HasSuffix(fileBase, "/api/file") && !strings.ContainsAny(fileBase, "\r\n?#"))) {
		fileBase = "/api/file"
	}
	guide = strings.NewReplacer(
		"{{FILE_BASE}}", fileBase,
		"{{FILE_RAW_BASE}}", fileBase+"/raw",
		"{{FILE_SERVE_BASE}}", fileBase+"/serve",
	).Replace(guide)
	branch := prepared.Branch
	if branch == "" {
		branch = "HEAD"
	}
	base := prepared.Base
	if base == "" {
		base = "HEAD"
	}
	preamble := strings.NewReplacer(
		"{{PATH}}", prepared.Path,
		"{{BASE}}", base,
		"{{BRANCH}}", branch,
		"{{SESSION}}", o.ResourceID,
	).Replace(launch.Preamble)
	setup := strings.TrimSpace(launch.SetupHeading + "\n\n" + preamble)
	if guide != "" {
		setup += "\n\n" + guide
	}
	return launch.TaskHeading + "\n\n{{TASK}}\n\n" + setup, nil
}

type nativeRuntimeAPIError struct {
	Status  int
	Code    string
	Message string
}

func (e *nativeRuntimeAPIError) Error() string {
	if e.Message != "" && e.Code != "" {
		return e.Code + ": " + e.Message
	}
	if e.Code != "" {
		return e.Code
	}
	if e.Message != "" {
		return e.Message
	}
	return fmt.Sprintf("agent runtime returned %d", e.Status)
}

func nativeRuntimeClient(rt runtime.Runtime) (*http.Client, error) {
	paths, err := agentruntime.Resolve(rt.HomeDir, rt.DataDir)
	if err != nil {
		return nil, err
	}
	tr := agentruntime.Transport(paths.Socket)
	tr.DisableKeepAlives = true
	return &http.Client{
		Transport: tr,
		Timeout:   15 * time.Second,
		CheckRedirect: func(*http.Request, []*http.Request) error {
			return http.ErrUseLastResponse
		},
	}, nil
}

func nativeRuntimeRequest(ctx context.Context, client *http.Client, method, path string, body any, output any) error {
	var reader io.Reader
	if body != nil {
		encoded, err := json.Marshal(body)
		if err != nil {
			return err
		}
		reader = bytes.NewReader(encoded)
	}
	req, err := http.NewRequestWithContext(ctx, method, "http://roami-agent"+path, reader)
	if err != nil {
		return err
	}
	req.Header.Set("X-Roami-Owner", "local")
	if body != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	resp, err := client.Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	raw, err := io.ReadAll(io.LimitReader(resp.Body, 1<<20))
	if err != nil {
		return err
	}
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		var failure struct {
			Error struct {
				Code    string `json:"code"`
				Message string `json:"message"`
			} `json:"error"`
		}
		_ = json.Unmarshal(raw, &failure)
		if resp.StatusCode == http.StatusNotFound && failure.Error.Code == "NATIVE_SESSION_NOT_FOUND" {
			return errNativeSessionNotFound
		}
		return &nativeRuntimeAPIError{
			Status:  resp.StatusCode,
			Code:    failure.Error.Code,
			Message: failure.Error.Message,
		}
	}
	if output != nil {
		return json.Unmarshal(raw, output)
	}
	return nil
}

func nativeAgentFailure(err error) error {
	var apiErr *nativeRuntimeAPIError
	if errors.As(err, &apiErr) {
		code := apiErr.Code
		if code == "" {
			if apiErr.Status >= 500 {
				code = "AGENT_RUNTIME_UNAVAILABLE"
			} else {
				code = "LIFECYCLE_STEP_FAILED"
			}
		}
		return &life.Failure{Code: code, Err: apiErr}
	}
	return &life.Failure{Code: "AGENT_RUNTIME_UNAVAILABLE", Err: err}
}

func lookupNativeAgentSession(ctx context.Context, client *http.Client, ident string) (lifecycleNativeAgentSession, error) {
	var reply struct {
		Data struct {
			NativeSessionID string `json:"nativeSessionId"`
			TaskID          string `json:"taskId"`
		} `json:"data"`
	}
	if err := nativeRuntimeRequest(ctx, client, http.MethodGet, "/v1/native-sessions/"+url.PathEscape(ident), nil, &reply); err != nil {
		return lifecycleNativeAgentSession{}, err
	}
	if reply.Data.NativeSessionID == "" {
		return lifecycleNativeAgentSession{}, errNativeSessionNotFound
	}
	return lifecycleNativeAgentSession{SessionID: reply.Data.NativeSessionID, TaskID: reply.Data.TaskID}, nil
}

func closeNativeAgentTask(ctx context.Context, client *http.Client, taskID string) error {
	var detail struct {
		Data struct {
			Task struct {
				Revision int `json:"revision"`
			} `json:"task"`
			Attempts []struct {
				ID string `json:"id"`
			} `json:"attempts"`
			SessionClosure *struct {
				State string `json:"state"`
			} `json:"sessionClosure"`
		} `json:"data"`
	}
	if err := nativeRuntimeRequest(ctx, client, http.MethodGet, "/v1/tasks/"+url.PathEscape(taskID), nil, &detail); err != nil {
		return err
	}
	if detail.Data.SessionClosure != nil && (detail.Data.SessionClosure.State == "closed" || detail.Data.SessionClosure.State == "closing") {
		return nil
	}
	runID := ""
	if len(detail.Data.Attempts) > 0 {
		runID = detail.Data.Attempts[0].ID
	}
	return nativeRuntimeRequest(ctx, client, http.MethodPost, "/v1/tasks/"+url.PathEscape(taskID)+"/close-session", map[string]any{
		"revision": detail.Data.Task.Revision,
		"runId":    runID,
	}, nil)
}

func (a *Handler) lifecyclePrepareNativeAgentSession(ctx context.Context, o life.Operation) (any, error) {
	ident := nativeSessionID(o.ResourceID)
	if ident == "" {
		return nil, lifecycleFailure(fmt.Errorf("LIFECYCLE_IDENTITY_CHANGED"))
	}
	rt := lifecycleRuntime(ctx)
	if o.CancelRequested && !o.Has("session-intent") {
		return lifecycleNativeAgentSession{}, nil
	}
	client, err := nativeRuntimeClient(rt)
	if err != nil {
		if o.CancelRequested {
			return nil, lifecycleFailure(fmt.Errorf("LIFECYCLE_RESULT_UNKNOWN: %w", err))
		}
		return nil, nativeAgentFailure(err)
	}
	defer client.CloseIdleConnections()
	if o.CancelRequested {
		existing, err := lookupNativeAgentSession(ctx, client, ident)
		if errors.Is(err, errNativeSessionNotFound) {
			return lifecycleNativeAgentSession{}, nil
		}
		if err != nil {
			return nil, lifecycleFailure(fmt.Errorf("LIFECYCLE_RESULT_UNKNOWN: %w", err))
		}
		return existing, nil
	}
	prepared, err := life.Result[lifecycleWorkspace](o, "workspace")
	if err != nil {
		return nil, err
	}
	if o.Has("session-intent") {
		existing, err := lookupNativeAgentSession(ctx, client, ident)
		if err == nil {
			return existing, nil
		}
		if !errors.Is(err, errNativeSessionNotFound) {
			return nil, nativeAgentFailure(err)
		}
	}
	startupPrompt, err := buildNativeStartupPrompt(o, prepared)
	if err != nil {
		return nil, lifecycleFailure(err)
	}
	if !o.Has("session-intent") {
		o, err = a.lifecycleCheckpoint(o, "session-intent", "agent-native")
		if err != nil {
			return nil, err
		}
	}
	task := o.Intent.Task
	if o.Intent.Launch != nil && o.Intent.Launch.Task != "" {
		task = o.Intent.Launch.Task
	}
	payload := map[string]any{
		"requestKey": "lifecycle:" + o.ID,
		"sessionId":  ident,
		"title":      truncateRunes(strings.TrimSpace(o.Intent.Name), 80),
		"task":       task,
	}
	if prepared.Path != "" {
		payload["directory"] = prepared.Path
	}
	if startupPrompt != "" {
		payload["startupPrompt"] = startupPrompt
	}
	var created struct {
		Data struct {
			Session string `json:"session"`
			TaskID  string `json:"taskId"`
		} `json:"data"`
	}
	if err := nativeRuntimeRequest(ctx, client, http.MethodPost, "/v1/native-sessions", payload, &created); err != nil {
		return nil, nativeAgentFailure(err)
	}
	if created.Data.Session != o.ResourceID {
		return nil, lifecycleFailure(fmt.Errorf("LIFECYCLE_IDENTITY_CHANGED"))
	}
	return lifecycleNativeAgentSession{SessionID: ident, TaskID: created.Data.TaskID}, nil
}

func (a *Handler) lifecycleCompensateNativeAgent(ctx context.Context, o life.Operation) (any, error) {
	if !o.CancelRequested {
		return nil, nil
	}
	if o.Has("session") || o.Has("session-intent") {
		rt := lifecycleRuntime(ctx)
		client, err := nativeRuntimeClient(rt)
		if err != nil {
			return nil, lifecycleFailure(fmt.Errorf("LIFECYCLE_STOP_UNCONFIRMED: %w", err))
		}
		defer client.CloseIdleConnections()
		var session lifecycleNativeAgentSession
		if o.Has("session") {
			session, err = life.Result[lifecycleNativeAgentSession](o, "session")
			if err != nil {
				return nil, err
			}
		} else {
			existing, lookupErr := lookupNativeAgentSession(ctx, client, nativeSessionID(o.ResourceID))
			if lookupErr != nil && !errors.Is(lookupErr, errNativeSessionNotFound) {
				return nil, lifecycleFailure(fmt.Errorf("LIFECYCLE_STOP_UNCONFIRMED: %w", lookupErr))
			}
			session = existing
		}
		if session.TaskID != "" {
			if err := closeNativeAgentTask(ctx, client, session.TaskID); err != nil {
				return nil, lifecycleFailure(fmt.Errorf("LIFECYCLE_STOP_UNCONFIRMED: %w", err))
			}
		}
	}
	return a.lifecycleCompensateWorkspace(ctx, o)
}
