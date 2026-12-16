package api

import (
	"context"
	"net/http"

	agentruntime "github.com/ybz21/Roami/internal/agent/runtime"
)

// RuntimeBridge binds the built-in API session driver to the local Python
// agent-runtime Unix domain socket and storage layout without touching PTYs.
type RuntimeBridge struct {
	Paths     agentruntime.Paths
	Transport *agentruntime.LocalTransport
}

// ResolveRuntime resolves the agent-runtime socket/database paths and builds
// an HTTP-over-UDS transport for the built-in model API loop.
func (d *Driver) ResolveRuntime() (RuntimeBridge, error) {
	paths, err := agentruntime.Resolve(d.options.HomeDir, d.options.DataDir)
	if err != nil {
		return RuntimeBridge{}, err
	}
	return RuntimeBridge{
		Paths:     paths,
		Transport: agentruntime.Transport(paths.Socket),
	}, nil
}

// ProbeReady checks whether the built-in agent-runtime HTTP service is ready on
// its Unix domain socket using the local owner status endpoint.
func ProbeReady(ctx context.Context, socket string) bool {
	if socket == "" {
		return false
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, "http://roami-agent/v1/status", nil)
	if err != nil {
		return false
	}
	req.Header.Set("X-Roami-Owner", "local")
	transport := agentruntime.Transport(socket)
	defer transport.CloseIdleConnections()
	resp, err := (&http.Client{Transport: transport}).Do(req)
	if err != nil {
		return false
	}
	defer resp.Body.Close()
	return resp.StatusCode == http.StatusOK
}
