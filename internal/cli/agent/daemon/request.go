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
		return raw, fmt.Errorf("agent HTTP %d", response.StatusCode)
	}
	return raw, nil
}
