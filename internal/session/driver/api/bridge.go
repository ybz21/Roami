package api

import (
	"context"
	"fmt"
	"net/http"

	agentruntime "github.com/ybz21/Roami/internal/agent/runtime"
)

// RuntimeBridge binds the built-in API session driver to the local Python
// agent-runtime Unix domain socket and storage layout without touching PTYs.
type RuntimeBridge struct {
	Paths     agentruntime.Paths
	Transport *http.Transport
}

// ResolveRuntime resolves the agent-runtime socket/database paths and builds
// an HTTP-over-UDS transport for the built-in model API loop.
func (d *Driver) ResolveRuntime() (RuntimeBridge, error) {
	return ResolveRuntime(d.options.HomeDir, d.options.DataDir)
}

// ResolveRuntime resolves the agent-runtime bridge for explicit home/data dirs.
func ResolveRuntime(homeDir, dataDir string) (RuntimeBridge, error) {
	paths, err := agentruntime.Resolve(homeDir, dataDir)
	if err != nil {
		return RuntimeBridge{}, err
	}
	return RuntimeBridge{
		Paths:     paths,
		Transport: agentruntime.Transport(paths.Socket),
	}, nil
}

// ProbeHealth performs a read-only health check against the built-in
// agent-runtime Unix socket over HTTP.
func ProbeHealth(ctx context.Context, socket string) error {
	if socket == "" {
		return fmt.Errorf("AGENT_RUNTIME_SOCKET_REQUIRED")
	}
	transport := agentruntime.Transport(socket)
	defer transport.CloseIdleConnections()
	client := &http.Client{Transport: transport}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, "http://agent-runtime/health", nil)
	if err != nil {
		return err
	}
	resp, err := client.Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return fmt.Errorf("AGENT_RUNTIME_UNHEALTHY: %d", resp.StatusCode)
	}
	return nil
}
