package agentexecution

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/url"
	"os"
	"strings"

	"github.com/ybz21/Roami/internal/agent/providers"
	"github.com/ybz21/Roami/internal/agent/runtime"
	"github.com/ybz21/Roami/internal/modelgateway/catalog"
	"github.com/ybz21/Roami/internal/modelgateway/directory"
	"github.com/ybz21/Roami/internal/modelgateway/httpapi"
)

type claudeGatewayCatalog struct {
	BaseURL             string                 `json:"baseUrl"`
	Revision            string                 `json:"revision"`
	Models              []catalog.CatalogModel `json:"models"`
	QualifiedModelIDs   map[string]string      `json:"qualifiedModelIds"`
	PublishedModelIDs   map[string]string      `json:"publishedModelIds"`
	PublishedModelNames map[string]string      `json:"publishedModelNames"`
	contextWindows      map[string]int
}

type claudeScopedRoutes struct {
	primary, classifier string
	compactWindows      map[string]int
	gatewayURL          string
}

type claudeGatewayProfile struct {
	Environment   map[string]string `json:"env"`
	ModelSettings map[string]struct {
		AutoCompactWindow int `json:"autoCompactWindow"`
	} `json:"modelSettings"`
}

func (s Service) claudeRecoveryGateway(ctx context.Context, model string) (string, error) {
	gateway, err := s.claudeGateway(ctx, model, false)
	return strings.TrimRight(gateway.BaseURL, "/"), err
}

func (s Service) claudeGateway(ctx context.Context, model string, allowMetered bool) (claudeGatewayCatalog, error) {
	return s.claudeGatewayRoutes(ctx, allowMetered, false, model)
}

func (s Service) claudeGatewayRoutes(ctx context.Context, allowMetered, loadContextWindows bool, requested ...string) (claudeGatewayCatalog, error) {
	unavailable := errors.New("SESSION_RECOVERY_MODEL_NOT_AVAILABLE")
	for _, model := range requested {
		if !catalog.ValidID(model) {
			return claudeGatewayCatalog{}, unavailable
		}
	}
	paths, err := agentruntime.Resolve(s.Runtime.HomeDir, s.Runtime.DataDir)
	if err != nil {
		return claudeGatewayCatalog{}, errors.New("SESSION_RECOVERY_GATEWAY_UNAVAILABLE")
	}
	socket, err := httpapi.PrivateSocket(paths.Socket)
	if err != nil {
		return claudeGatewayCatalog{}, errors.New("SESSION_RECOVERY_GATEWAY_UNAVAILABLE")
	}
	transport := agentruntime.Transport(socket)
	defer transport.CloseIdleConnections()
	client := &http.Client{Transport: transport}
	var models struct {
		Data struct {
			Models   []directory.Row `json:"models"`
			Revision string          `json:"revision"`
		} `json:"data"`
	}
	path := "/v1/model-gateway/models"
	query := url.Values{}
	if !allowMetered {
		query.Set("free", "true")
	}
	if loadContextWindows {
		query["contextRoute"] = requested
	}
	if len(query) != 0 {
		path += "?" + query.Encode()
	}
	if err := recoveryGatewayRead(ctx, client, path, &models); err != nil {
		return claudeGatewayCatalog{}, err
	}
	eligible := make(map[string]bool, len(models.Data.Models))
	contextWindows := make(map[string]int, len(models.Data.Models))
	for _, row := range models.Data.Models {
		eligible[row.ID] = configuredGatewayModel(row, allowMetered)
		if eligible[row.ID] {
			window := row.ContextWindow
			if row.MinKnownContext > 0 {
				window = row.MinKnownContext
			}
			contextWindows[row.ID] = window
		}
	}
	for _, model := range requested {
		if !eligible[model] {
			return claudeGatewayCatalog{}, unavailable
		}
	}
	var gateway struct {
		Data claudeGatewayCatalog `json:"data"`
	}
	if err := recoveryGatewayRead(ctx, client, "/v1/model-gateway/catalog", &gateway); err != nil {
		return claudeGatewayCatalog{}, err
	}
	if gateway.Data.BaseURL == "" || models.Data.Revision == "" || models.Data.Revision != gateway.Data.Revision {
		return claudeGatewayCatalog{}, errors.New("SESSION_RECOVERY_GATEWAY_UNAVAILABLE")
	}
	gateway.Data.contextWindows = contextWindows
	return gateway.Data, nil
}

func configuredGatewayModel(row directory.Row, allowMetered bool) bool {
	return row.Configured && row.Enabled && !row.GatewayHidden &&
		(allowMetered || row.FreeOnly || row.Pricing == "confirmed-free")
}

func validateClassifierLaunch(spec Spec) error {
	if spec.ClassifierModel == "" && !spec.AllowMetered {
		return nil
	}
	if spec.Executor != "claude" || !spec.Persistent || !catalog.ValidID(spec.Model) ||
		!catalog.ValidID(spec.ClassifierModel) || spec.SessionID != "" && (spec.ResumeFrom == "" || spec.ResumeProvider == "") {
		return errors.New("INVALID_CLAUDE_CLASSIFIER_LAUNCH")
	}
	return nil
}

func (s Service) claudeLaunchRoutes(ctx context.Context, spec Spec, binding SessionBinding) (claudeScopedRoutes, error) {
	gateway, err := s.claudeGatewayRoutes(ctx, spec.AllowMetered, true, spec.Model, spec.ClassifierModel)
	if err != nil {
		return claudeScopedRoutes{}, err
	}
	var profile claudeGatewayProfile
	base := strings.TrimRight(gateway.BaseURL, "/")
	envBase := strings.TrimRight(os.Getenv("ANTHROPIC_BASE_URL"), "/")
	if json.Unmarshal(readClaudeModelSettings(binding), &profile) != nil ||
		strings.TrimRight(profile.Environment["ANTHROPIC_BASE_URL"], "/") != base ||
		!matchesClaudeGatewayOverride(envBase, base) {
		return claudeScopedRoutes{}, errors.New("SESSION_RECOVERY_GATEWAY_PROFILE_REQUIRED")
	}
	models := claudePickerModels(gateway)
	inference, approval := models[spec.Model], models[spec.ClassifierModel]
	if inference.NativeID == "" || approval.NativeID == "" {
		return claudeScopedRoutes{}, claudePickerUnavailable
	}
	return claudeScopedRoutes{
		primary: inference.NativeID, classifier: approval.NativeID,
		compactWindows: profile.compactWindows(gateway, models),
		gatewayURL:     claudeGatewayURL(base, spec.AllowMetered),
	}, nil
}

func claudeGatewayURL(base string, allowMetered bool) string {
	if allowMetered {
		return base
	}
	return base + httpapi.ClaudeFreeOnlyPath
}

func matchesClaudeGatewayOverride(override, base string) bool {
	return override == "" || override == base || override == claudeGatewayURL(base, false)
}

func (profile claudeGatewayProfile) compactWindows(gateway claudeGatewayCatalog, models map[string]claudePickerModel) map[string]int {
	windows := map[string]int{}
	for logical, window := range gateway.contextWindows {
		// Claude's per-model settings accept windows between 100K and 1M.
		if window < 100000 {
			continue
		}
		model := models[logical]
		if model.NativeID == "" {
			continue
		}
		window = min(window, 1000000)
		if configured := profile.ModelSettings[model.NativeID].AutoCompactWindow; configured >= 100000 {
			window = min(window, configured)
		}
		windows[model.NativeID] = window
	}
	return windows
}

func recoveryGatewayRead(ctx context.Context, client *http.Client, path string, output any) error {
	unavailable := errors.New("SESSION_RECOVERY_GATEWAY_UNAVAILABLE")
	request, err := http.NewRequestWithContext(ctx, http.MethodGet, "http://roami-gateway"+path, nil)
	if err != nil {
		return unavailable
	}
	request.Header.Set("X-Roami-Owner", "local")
	response, err := client.Do(request)
	if err != nil {
		return unavailable
	}
	defer response.Body.Close()
	const limit = 4 << 20
	body, err := io.ReadAll(io.LimitReader(response.Body, limit+1))
	if response.StatusCode != http.StatusOK || err != nil || len(body) > limit || json.Unmarshal(body, output) != nil {
		return unavailable
	}
	return nil
}

func (s Service) claudeRecoveryModel(ctx context.Context, model string, binding SessionBinding) (claudeScopedRoutes, error) {
	gateway, err := s.claudeGatewayRoutes(ctx, false, true, model)
	if err != nil {
		return claudeScopedRoutes{}, err
	}
	base := strings.TrimRight(gateway.BaseURL, "/")
	view, err := agentproviders.NewStore(s.Runtime.DataDir).View(ctx, "claude")
	nativeModel := agentproviders.NativeModelID("claude", model, view)
	override := strings.TrimRight(os.Getenv("ANTHROPIC_BASE_URL"), "/")
	if err != nil || strings.TrimRight(view.Current.BaseURL, "/") != base || !matchesClaudeGatewayOverride(override, base) || nativeModel != agentproviders.ClaudeGatewayModelID(model) {
		return claudeScopedRoutes{}, errors.New("SESSION_RECOVERY_GATEWAY_PROFILE_REQUIRED")
	}
	routes := claudeScopedRoutes{primary: nativeModel, gatewayURL: claudeGatewayURL(base, false)}
	var profile claudeGatewayProfile
	if json.Unmarshal(readClaudeModelSettings(binding), &profile) == nil &&
		strings.TrimRight(profile.Environment["ANTHROPIC_BASE_URL"], "/") == base {
		routes.compactWindows = profile.compactWindows(gateway, claudePickerModels(gateway))
	}
	return routes, nil
}
