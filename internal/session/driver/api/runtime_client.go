package api

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log"
	"net/http"
	"net/url"
	"os"
	"strings"
	"time"
)

// ErrSessionNotFound indicates the agent-runtime UDS server returned 404 NATIVE_SESSION_NOT_FOUND.
var ErrSessionNotFound = errors.New("NATIVE_SESSION_NOT_FOUND")

// RuntimeAPIError carries a structured error returned by the agent-runtime UDS API.
type RuntimeAPIError struct {
	Status  int
	Code    string
	Message string
}

func (e *RuntimeAPIError) Error() string {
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

// RuntimeSessionRecord is the pure execution record returned by agent-runtime /v1/native-sessions.
type RuntimeSessionRecord struct {
	NativeSessionID string  `json:"nativeSessionId"`
	TaskID          string  `json:"taskId"`
	Title           string  `json:"title"`
	Directory       string  `json:"directory"`
	Lifecycle       string  `json:"lifecycle"`
	TaskState       string  `json:"taskState"`
	Revision        int     `json:"revision"`
	LastActivity    float64 `json:"lastActivity"`
}

// CreatedRuntimeSession is the creation receipt returned by POST /v1/native-sessions.
type CreatedRuntimeSession struct {
	AgentUUID string
	TaskID    string
}

// ConversationMessage is one transcript entry returned by GET /v1/native-sessions/:id/conversation.
type ConversationMessage struct {
	Role    string `json:"role"`
	Content struct {
		Text string `json:"text"`
	} `json:"content"`
}

// CreateSessionInput holds pure runtime execution inputs (no Roami host metadata).
type CreateSessionInput struct {
	RequestKey    string
	Title         string
	Task          string
	Directory     string
	StartupPrompt string
	Env           map[string]string
}

// RuntimeClient is the single shared HTTP-over-UDS client for agent-runtime.
type RuntimeClient struct {
	driver  *Driver
	timeout time.Duration
}

// NewRuntimeClient constructs a UDS client bound to the given home/data directories.
func NewRuntimeClient(homeDir, dataDir string) *RuntimeClient {
	return &RuntimeClient{
		driver:  New(Options{HomeDir: homeDir, DataDir: dataDir}),
		timeout: 15 * time.Second,
	}
}

// SocketExists reports whether the resolved agent-runtime Unix domain socket is present on disk.
func (c *RuntimeClient) SocketExists() (bool, error) {
	bridge, err := c.driver.ResolveRuntime()
	if err != nil {
		return false, err
	}
	_, err = os.Stat(bridge.Paths.Socket)
	if err != nil {
		if os.IsNotExist(err) {
			return false, nil
		}
		return false, err
	}
	return true, nil
}

func (c *RuntimeClient) do(ctx context.Context, method, path string, body any, output any) error {
	bridge, err := c.driver.ResolveRuntime()
	if err != nil {
		return err
	}
	bridge.Transport.DisableKeepAlives = true
	client := &http.Client{
		Transport: bridge.Transport,
		Timeout:   c.timeout,
		CheckRedirect: func(*http.Request, []*http.Request) error {
			return http.ErrUseLastResponse
		},
	}
	defer client.CloseIdleConnections()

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
			return ErrSessionNotFound
		}
		return &RuntimeAPIError{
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

func (c *RuntimeClient) CreateSession(ctx context.Context, in CreateSessionInput) (CreatedRuntimeSession, error) {
	payload := map[string]any{
		"requestKey": in.RequestKey,
		"title":      truncateRunes(strings.TrimSpace(in.Title), 80),
		"task":       in.Task,
	}
	if in.Directory != "" {
		payload["directory"] = in.Directory
	}
	if in.StartupPrompt != "" {
		payload["startupPrompt"] = in.StartupPrompt
	}
	if len(in.Env) > 0 {
		payload["env"] = in.Env
	}
	var created struct {
		Data struct {
			Session         string `json:"session"`
			NativeSessionID string `json:"nativeSessionId"`
			TaskID          string `json:"taskId"`
		} `json:"data"`
	}
	if err := c.do(ctx, http.MethodPost, "/v1/native-sessions", payload, &created); err != nil {
		// Older agent-runtime builds reject unknown "env" with 422 INVALID_REQUEST (extra="forbid").
		var apiErr *RuntimeAPIError
		if len(in.Env) > 0 && errors.As(err, &apiErr) && apiErr.Status == http.StatusUnprocessableEntity && apiErr.Code == "INVALID_REQUEST" {
			log.Printf("agent-runtime rejected env on /v1/native-sessions (%v); retrying without env — upgrade agent-runtime", apiErr)
			delete(payload, "env")
			if retryErr := c.do(ctx, http.MethodPost, "/v1/native-sessions", payload, &created); retryErr != nil {
				return CreatedRuntimeSession{}, retryErr
			}
		} else {
			return CreatedRuntimeSession{}, err
		}
	}
	agentUUID := strings.TrimSpace(created.Data.NativeSessionID)
	if agentUUID == "" {
		agentUUID = strings.TrimPrefix(created.Data.Session, "roami:")
	}
	if agentUUID == "" {
		return CreatedRuntimeSession{}, fmt.Errorf("LIFECYCLE_IDENTITY_CHANGED")
	}
	return CreatedRuntimeSession{AgentUUID: agentUUID, TaskID: created.Data.TaskID}, nil
}

func (c *RuntimeClient) ListSessions(ctx context.Context) ([]RuntimeSessionRecord, error) {
	var reply struct {
		Data []RuntimeSessionRecord `json:"data"`
	}
	if err := c.do(ctx, http.MethodGet, "/v1/native-sessions", nil, &reply); err != nil {
		return nil, err
	}
	return reply.Data, nil
}

func (c *RuntimeClient) GetSession(ctx context.Context, agentUUID string) (RuntimeSessionRecord, error) {
	var reply struct {
		Data RuntimeSessionRecord `json:"data"`
	}
	if err := c.do(ctx, http.MethodGet, "/v1/native-sessions/"+url.PathEscape(agentUUID), nil, &reply); err != nil {
		return RuntimeSessionRecord{}, err
	}
	if reply.Data.NativeSessionID == "" {
		return RuntimeSessionRecord{}, ErrSessionNotFound
	}
	return reply.Data, nil
}

func (c *RuntimeClient) RenameSession(ctx context.Context, agentUUID, label string) error {
	return c.do(ctx, http.MethodPatch, "/v1/native-sessions/"+url.PathEscape(agentUUID), map[string]string{"name": label}, nil)
}

func (c *RuntimeClient) GetConversation(ctx context.Context, agentUUID string, limit int) ([]ConversationMessage, error) {
	if limit <= 0 || limit > 80 {
		limit = 80
	}
	var reply struct {
		Data struct {
			Messages []ConversationMessage `json:"messages"`
		} `json:"data"`
	}
	path := fmt.Sprintf("/v1/native-sessions/%s/conversation?limit=%d", url.PathEscape(agentUUID), limit)
	if err := c.do(ctx, http.MethodGet, path, nil, &reply); err != nil {
		return nil, err
	}
	return reply.Data.Messages, nil
}

func (c *RuntimeClient) SteerTask(ctx context.Context, taskID string, revision int, text, requestKey string) error {
	return c.do(ctx, http.MethodPost, "/v1/tasks/"+url.PathEscape(taskID)+"/steer", map[string]any{
		"text":       text,
		"revision":   revision,
		"requestKey": requestKey,
	}, nil)
}

func (c *RuntimeClient) CancelTask(ctx context.Context, taskID string, revision int) error {
	return c.do(ctx, http.MethodPost, "/v1/tasks/"+url.PathEscape(taskID)+"/cancel", map[string]any{
		"revision": revision,
	}, nil)
}

func (c *RuntimeClient) CloseAndWaitTask(ctx context.Context, taskID string) error {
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
	if err := c.do(ctx, http.MethodGet, "/v1/tasks/"+url.PathEscape(taskID), nil, &detail); err != nil {
		return err
	}
	state := ""
	if detail.Data.SessionClosure != nil {
		state = detail.Data.SessionClosure.State
	}
	if state == "closed" {
		return nil
	}
	if state != "closing" {
		runID := ""
		if len(detail.Data.Attempts) > 0 {
			runID = detail.Data.Attempts[0].ID
		}
		var closed struct {
			Data struct {
				State string `json:"state"`
			} `json:"data"`
		}
		if err := c.do(ctx, http.MethodPost, "/v1/tasks/"+url.PathEscape(taskID)+"/close-session", map[string]any{
			"revision": detail.Data.Task.Revision,
			"runId":    runID,
		}, &closed); err != nil {
			return err
		}
		if closed.Data.State == "closed" {
			return nil
		}
	}
	waitCtx, cancel := context.WithTimeout(ctx, 15*time.Second)
	defer cancel()
	ticker := time.NewTicker(100 * time.Millisecond)
	defer ticker.Stop()
	for {
		var poll struct {
			Data struct {
				SessionClosure *struct {
					State string `json:"state"`
				} `json:"sessionClosure"`
			} `json:"data"`
		}
		if err := c.do(waitCtx, http.MethodGet, "/v1/tasks/"+url.PathEscape(taskID), nil, &poll); err != nil {
			return err
		}
		if poll.Data.SessionClosure != nil {
			switch poll.Data.SessionClosure.State {
			case "closed":
				return nil
			case "failed", "unknown":
				return fmt.Errorf("native session closure %s", poll.Data.SessionClosure.State)
			}
		}
		select {
		case <-waitCtx.Done():
			return waitCtx.Err()
		case <-ticker.C:
		}
	}
}

func truncateRunes(value string, max int) string {
	runes := []rune(value)
	if len(runes) <= max {
		return value
	}
	return string(runes[:max])
}
