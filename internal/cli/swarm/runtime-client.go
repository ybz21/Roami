package swarm

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"os"
	"strings"
	"time"

	"github.com/ybz21/Roami/internal/agent/runtime"
	"github.com/ybz21/Roami/internal/cli/webclient"
	"github.com/ybz21/Roami/internal/runtime"
)

const memberCredentialHeader = "X-Roami-Member-Credential"

type runtimeClient struct {
	http      *http.Client
	transport *agentruntime.LocalTransport
}
type runtimeError struct {
	status int
	code   string
}

func (e *runtimeError) Error() string {
	hint := ""
	switch e.code {
	case "SWARM_PLAN_CHANGED":
		hint = "; run status and use the current --revision"
	case "REQUEST_KEY_CONFLICT":
		hint = "; reuse the original payload, or use a new --key for a new command"
	case "TASK_REVISION_CHANGED", "TASK_RESULT_SUPERSEDED":
		hint = "; inspect the original task before continuing"
	case "SWARM_STOP_REQUIRED":
		hint = "; confirm the current execution has stopped before changing dependencies"
	}
	return fmt.Sprintf("%s (HTTP %d)%s", e.code, e.status, hint)
}
func newRuntimeClient(rt runtime.Runtime) (*runtimeClient, error) {
	paths, err := agentruntime.Resolve(rt.HomeDir, rt.DataDir)
	if err != nil {
		return nil, err
	}
	transport := agentruntime.Transport(paths.Socket)
	return &runtimeClient{http: &http.Client{Transport: transport}, transport: transport}, nil
}
func (c *runtimeClient) close() { c.transport.CloseIdleConnections() }
func (c *runtimeClient) open(ctx context.Context, method, path string, body any) (*http.Response, error) {
	return openRequest(ctx, c.http, method, "http://roami-agent"+path, body, true, "")
}

func openRequest(ctx context.Context, client *http.Client, method, endpoint string, body any, local bool, credential string) (*http.Response, error) {
	var raw []byte
	var err error
	if body != nil {
		raw, err = json.Marshal(body)
		if err != nil {
			return nil, err
		}
	}
	request, err := http.NewRequestWithContext(ctx, method, endpoint, bytes.NewReader(raw))
	if err != nil {
		return nil, err
	}
	if local {
		request.Header.Set("X-Roami-Owner", "local")
	}
	if credential != "" {
		request.Header.Set(memberCredentialHeader, credential)
	}
	request.Header.Set("Content-Type", "application/json")
	if strings.Contains(endpoint, "/events?") {
		request.Header.Set("Accept", "text/event-stream")
	}
	response, err := client.Do(request)
	if err != nil {
		return nil, fmt.Errorf("AGENT_RUNTIME_UNAVAILABLE: %w", err)
	}
	if response.StatusCode >= 400 {
		defer response.Body.Close()
		data, _ := io.ReadAll(io.LimitReader(response.Body, 65536))
		var message struct {
			Error struct {
				Code string `json:"code"`
			} `json:"error"`
		}
		_ = json.Unmarshal(data, &message)
		if message.Error.Code == "" {
			message.Error.Code = "SWARM_REQUEST_REJECTED"
		}
		return nil, &runtimeError{status: response.StatusCode, code: message.Error.Code}
	}
	return response, nil
}
func (c *runtimeClient) request(ctx context.Context, method, path string, body any) (json.RawMessage, error) {
	ctx, cancel := context.WithTimeout(ctx, 30*time.Second)
	defer cancel()
	return readResponse(c.open(ctx, method, path, body))
}

type memberSession struct {
	SwarmID      string `json:"swarmId"`
	MemberID     string `json:"memberId"`
	MemberName   string `json:"memberName"`
	TaskID       string `json:"taskId"`
	RunID        string `json:"runId"`
	TaskRevision int    `json:"taskRevision"`
	Credential   string `json:"credential"`
}

func (c *runtimeClient) discoverMemberSession(ctx context.Context, swarmID string) (memberSession, error) {
	pane := os.Getenv("ROAMI_PANE")
	if pane == "" {
		return memberSession{}, fmt.Errorf("SWARM_MEMBER_CREDENTIAL_REQUIRED: run this command from the current managed execution")
	}
	payload := map[string]any{"pane": pane}
	if swarmID != "" {
		payload["swarmId"] = swarmID
	}
	if sessionID := os.Getenv("ROAMI_SESSION"); sessionID != "" {
		payload["sessionId"] = sessionID
	}
	raw, err := readResponse(c.open(ctx, "POST", "/v1/swarms/member-session", payload))
	if err != nil {
		return memberSession{}, err
	}
	var session memberSession
	if err := responseData(raw, &session); err != nil || session.Credential == "" || session.SwarmID == "" {
		return memberSession{}, fmt.Errorf("INVALID_SWARM_MEMBER_CREDENTIAL")
	}
	return session, nil
}

func (c *runtimeClient) requestMemberWithCredential(ctx context.Context, team, route string, body map[string]any, credential string) (json.RawMessage, error) {
	ctx, cancel := context.WithTimeout(ctx, 30*time.Second)
	defer cancel()
	return readResponse(openRequest(ctx, c.http, "POST", "http://roami-agent"+team+route, body, true, credential))
}

func (c *runtimeClient) requestMember(ctx context.Context, team, route string, body map[string]any) (json.RawMessage, error) {
	ctx, cancel := context.WithTimeout(ctx, 30*time.Second)
	defer cancel()
	pane := os.Getenv("ROAMI_PANE")
	if pane == "" {
		return nil, fmt.Errorf("SWARM_MEMBER_CREDENTIAL_REQUIRED: run this command from the current managed execution")
	}
	identity := map[string]any{"taskId": body["taskId"], "runId": body["runId"], "taskRevision": body["taskRevision"], "pane": pane}
	raw, err := readResponse(c.open(ctx, "POST", team+"/member-credential", identity))
	if err != nil {
		return nil, err
	}
	var proof struct {
		Credential string `json:"credential"`
	}
	if err := responseData(raw, &proof); err != nil || proof.Credential == "" {
		return nil, fmt.Errorf("INVALID_SWARM_MEMBER_CREDENTIAL")
	}
	return readResponse(openRequest(ctx, c.http, "POST", "http://roami-agent"+team+route, body, true, proof.Credential))
}

func requestHuman(ctx context.Context, path string, body any) (json.RawMessage, error) {
	return requestHumanWithTimeout(ctx, path, body, 30*time.Second)
}

func requestHumanWithTimeout(ctx context.Context, path string, body any, timeout time.Duration) (json.RawMessage, error) {
	return requestHumanMethod(ctx, http.MethodPost, path, body, timeout)
}

func requestHumanMethod(ctx context.Context, method, path string, body any, timeout time.Duration) (json.RawMessage, error) {
	web, err := webclient.ConnectFresh("")
	if err != nil {
		return nil, err
	}
	defer web.Client.CloseIdleConnections()
	web.Client.Timeout = timeout
	endpoint := web.Origin + "/api/agent" + strings.TrimPrefix(path, "/v1")
	raw, err := readResponse(openRequest(ctx, web.Client, method, endpoint, body, false, ""))
	if rejected, ok := err.(*runtimeError); ok && rejected.status == http.StatusUnauthorized {
		if err = web.LoginInteractive(); err != nil {
			return nil, err
		}
		return readResponse(openRequest(ctx, web.Client, method, endpoint, body, false, ""))
	}
	return raw, err
}

func readResponse(response *http.Response, err error) (json.RawMessage, error) {
	if err != nil {
		return nil, err
	}
	defer response.Body.Close()
	decoder := json.NewDecoder(response.Body)
	var raw json.RawMessage
	if err := decoder.Decode(&raw); err != nil {
		return nil, fmt.Errorf("INVALID_SWARM_RESPONSE: %w", err)
	}
	if err := decoder.Decode(new(json.RawMessage)); err != io.EOF {
		return nil, fmt.Errorf("INVALID_SWARM_RESPONSE")
	}
	return raw, nil
}
func responseData(raw json.RawMessage, target any) error {
	var envelope struct {
		Data json.RawMessage `json:"data"`
	}
	if err := json.Unmarshal(raw, &envelope); err != nil {
		return err
	}
	if len(envelope.Data) == 0 || string(envelope.Data) == "null" {
		return fmt.Errorf("INVALID_SWARM_RESPONSE")
	}
	return json.Unmarshal(envelope.Data, target)
}
func writeJSON(w io.Writer, value any) error { return json.NewEncoder(w).Encode(value) }
