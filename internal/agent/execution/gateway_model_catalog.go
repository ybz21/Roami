package agentexecution

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"strings"
	"time"

	agentproviders "github.com/ybz21/Roami/internal/agent/providers"
	agentruntime "github.com/ybz21/Roami/internal/agent/runtime"
	"github.com/ybz21/Roami/internal/modelgateway/httpapi"
)

func (s Service) resolveGatewayPublishedModelID(ctx context.Context, model string) string {
	if model == "" || strings.HasPrefix(model, "roami.gateway/") || strings.HasPrefix(model, "custom_provider:") || strings.Contains(model, "/") {
		return model
	}
	paths, err := agentruntime.Resolve(s.Runtime.HomeDir, s.Runtime.DataDir)
	if err != nil {
		return model
	}
	socket, err := httpapi.PrivateSocket(paths.Socket)
	if err != nil {
		return model
	}
	transport := agentruntime.Transport(socket)
	defer transport.CloseIdleConnections()
	reqCtx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	request, err := http.NewRequestWithContext(reqCtx, http.MethodGet, "http://roami-gateway/v1/model-gateway/catalog", nil)
	if err != nil {
		return model
	}
	request.Header.Set("X-Roami-Owner", "local")
	response, err := (&http.Client{Transport: transport}).Do(request)
	if err != nil {
		return model
	}
	defer response.Body.Close()
	const limit = 4 << 20
	body, err := io.ReadAll(io.LimitReader(response.Body, limit+1))
	if response.StatusCode != http.StatusOK || err != nil || len(body) > limit {
		return model
	}
	var payload struct {
		Data struct {
			PublishedModelIDs map[string]string `json:"publishedModelIds"`
		} `json:"data"`
	}
	if json.Unmarshal(body, &payload) != nil {
		return model
	}
	if published := payload.Data.PublishedModelIDs[model]; published != "" {
		return published
	}
	return model
}

func (s Service) resolveProviderGatewayModel(ctx context.Context, kind, model string) string {
	if model == "" {
		return model
	}
	view, err := agentproviders.NewStore(s.Runtime.DataDir).View(ctx, kind)
	if err != nil || !agentproviders.HasActiveRoamiGateway(kind, view) {
		return model
	}
	published := s.resolveGatewayPublishedModelID(ctx, model)
	return agentproviders.NativeModelID(kind, published, view)
}
