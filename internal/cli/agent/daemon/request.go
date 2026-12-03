package daemon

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

	agentruntime "github.com/ybz21/Roami/internal/agent/runtime"
	"github.com/ybz21/Roami/internal/cli/webclient"
)

func HasToolContext() bool {
	return os.Getenv("ROAMI_AGENT_CALLER_ROLE") != "" || os.Getenv("ROAMI_AGENT_TURN_ID") != "" || os.Getenv("ROAMI_AGENT_TOOL_CALL_ID") != ""
}

func Request(socket, method, path string, body any) ([]byte, error) {
	var data []byte
	if body != nil {
		var err error
		data, err = json.Marshal(body)
		if err != nil {
			return nil, err
		}
	}
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	marketRequest := strings.HasPrefix(path, "/v1/capability-markets")
	if marketRequest || method == "POST" && strings.HasPrefix(path, "/v1/tool-directory/") && strings.HasSuffix(path, "/call") {
		cancel()
		ctx, cancel = context.WithTimeout(context.Background(), 100*time.Second)
	}
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, method, "http://roami-agent"+path, bytes.NewReader(data))
	if err != nil {
		return nil, err
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("X-Roami-Owner", "local")
	transport := agentruntime.Transport(socket)
	if marketRequest || method == "POST" && strings.HasPrefix(path, "/v1/tool-directory/") && strings.HasSuffix(path, "/call") {
		transport.ResponseHeaderTimeout = 100 * time.Second
	}
	defer transport.CloseIdleConnections()
	response, err := (&http.Client{Transport: transport}).Do(req)
	if err != nil {
		return nil, fmt.Errorf("AGENT_RUNTIME_UNAVAILABLE: %w", err)
	}
	defer response.Body.Close()
	const responseLimit = 4 << 20
	raw, err := io.ReadAll(io.LimitReader(response.Body, responseLimit+1))
	if err != nil {
		return nil, err
	}
	if len(raw) > responseLimit {
		return nil, fmt.Errorf("AGENT_RESPONSE_TOO_LARGE: response exceeds 4 MiB; for history, use --limit with page.olderCursor as --before")
	}
	if response.StatusCode >= 400 {
		if response.StatusCode == http.StatusForbidden && method == "POST" && strings.HasPrefix(path, "/v1/") {
			var denied struct {
				Error struct{ Code string }
			}
			if json.Unmarshal(raw, &denied) == nil && denied.Error.Code == "SWARM_HOST_CREDENTIAL_REQUIRED" {
				return requestTeamMutation(method, path, body)
			}
		}
		return raw, fmt.Errorf("agent HTTP %d", response.StatusCode)
	}
	return raw, nil
}

func requestTeamMutation(method, path string, body any) ([]byte, error) {
	web, err := webclient.ConnectFresh("")
	if err != nil {
		return nil, err
	}
	defer web.Client.CloseIdleConnections()
	if err = web.LoginInteractive(); err != nil {
		return nil, err
	}
	return web.Request(method, "/api/agent"+strings.TrimPrefix(path, "/v1"), body)
}
