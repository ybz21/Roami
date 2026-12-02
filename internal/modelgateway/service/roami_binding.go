package service

import (
	"bytes"
	"encoding/json"
	"errors"
	"io"
	"net/http"

	"github.com/ybz21/Roami/internal/agent/runtime"
	modelcatalog "github.com/ybz21/Roami/internal/modelgateway/catalog"
	"github.com/ybz21/Roami/internal/modelgateway/hostroute"
	"github.com/ybz21/Roami/internal/modelgateway/httpapi"
)

func (s *CatalogStore) runtimeModels(r *http.Request, method string, patch map[string]any) (map[string]any, error) {
	var body []byte
	var err error
	if patch != nil {
		body, err = json.Marshal(patch)
		if err != nil {
			return nil, err
		}
	}
	request, err := http.NewRequestWithContext(r.Context(), method, "http://roami-agent/v1/model-settings", bytes.NewReader(body))
	if err != nil {
		return nil, err
	}
	request.Header.Set("Content-Type", "application/json")
	request.Header.Set("X-Roami-Owner", "local")
	transport := agentruntime.Transport(s.agentSocket)
	defer transport.CloseIdleConnections()
	response, err := (&http.Client{Transport: transport}).Do(request)
	if err != nil {
		return nil, errors.New("MODEL_GATEWAY_UNAVAILABLE")
	}
	defer response.Body.Close()
	raw, err := io.ReadAll(io.LimitReader(response.Body, 64<<10))
	if err != nil {
		return nil, err
	}
	var result struct {
		Data  map[string]any `json:"data"`
		Error struct {
			Code string `json:"code"`
		} `json:"error"`
	}
	if json.Unmarshal(raw, &result) != nil {
		return nil, errors.New("MODEL_GATEWAY_UNAVAILABLE")
	}
	if response.StatusCode != 200 {
		if result.Error.Code != "" {
			return nil, errors.New(result.Error.Code)
		}
		return nil, errors.New("MODEL_GATEWAY_UNAVAILABLE")
	}
	return result.Data, nil
}

func (h *Handler) applyRoamiModels(w http.ResponseWriter, r *http.Request) {
	var input struct {
		Main     string `json:"main"`
		Worker   string `json:"worker"`
		Revision string `json:"revision"`
		Restore  bool   `json:"restore"`
		Role     string `json:"role"`
		Model    string `json:"model"`
	}
	if httpapi.DecodeJSON(w, r, &input) != nil {
		httpapi.Reject(w, 400, "INVALID_MODEL_CATALOG")
		return
	}
	if input.Role != "" && (input.Role != "main" && input.Role != "worker" || input.Model == "" || input.Main != "" || input.Worker != "" || input.Restore) || input.Role == "" && input.Model != "" {
		httpapi.Reject(w, 400, "INVALID_MODEL_CONFIG")
		return
	}
	s := h.Catalog
	s.mu.Lock()
	if s.applying || input.Revision != s.value.Revision {
		s.mu.Unlock()
		httpapi.Reject(w, 409, "MODEL_CATALOG_CHANGED")
		return
	}
	if !input.Restore && s.value.AgentKeys["roami"].Disabled {
		s.mu.Unlock()
		httpapi.Reject(w, 403, "MODEL_GATEWAY_KEY_DISABLED")
		return
	}
	if !input.Restore {
		names := []*string{&input.Main, &input.Worker}
		if input.Role != "" {
			names = []*string{&input.Model}
		}
		hidden := modelcatalog.HiddenGatewayMembers(s.value.Models)
		for _, name := range names {
			model := s.value.findGatewayModel(*name)
			if model == nil || !model.IsEnabled() || model.HiddenAtGateway(hidden) {
				s.mu.Unlock()
				httpapi.Reject(w, 400, "INVALID_MODEL_PROTOCOL")
				return
			}
			*name = model.ID
		}
	}
	backup := s.value.RolesBackup
	if input.Restore && backup == nil {
		s.mu.Unlock()
		httpapi.Reject(w, 409, "AGENT_CONFIG_RESTORE_UNAVAILABLE")
		return
	}
	s.applying = true
	key, base := s.credential("roami"), s.baseURL+"/v1"
	catalog := s.snapshot()
	s.mu.Unlock()
	defer func() { s.mu.Lock(); s.applying = false; s.mu.Unlock() }()
	var rolePatch map[string]any
	if input.Role != "" {
		var err error
		rolePatch, err = s.roamiRolePatch(r, catalog, input.Role, input.Model)
		if err != nil {
			httpapi.Reject(w, 409, err.Error())
			return
		}
	}
	if !input.Restore && backup == nil {
		main, e1 := hostroute.Read(s.state.paths, "main")
		worker, e2 := hostroute.Read(s.state.paths, "worker")
		if e1 == nil && e2 == nil {
			if main.Endpoint != worker.Endpoint || main.Key != worker.Key {
				httpapi.Reject(w, 409, "INVALID_MODEL_CONFIG")
				return
			}
			current, err := s.runtimeModels(r, "GET", nil)
			if err != nil {
				httpapi.Reject(w, 503, "MODEL_GATEWAY_UNAVAILABLE")
				return
			}
			backup = map[string]any{"connection": map[string]any{"baseUrl": main.Endpoint, "apiKey": main.Key}}
			for _, role := range []string{"main", "worker"} {
				row, _ := current[role].(map[string]any)
				saved := map[string]any{}
				for _, field := range []string{"model", "images", "reasoningEffort"} {
					if value, ok := row[field]; ok {
						saved[field] = value
					}
				}
				saved["contextWindow"] = row["configuredContextWindow"]
				backup[role] = saved
			}
			s.mu.Lock()
			next := s.snapshot()
			next.RolesBackup = backup
			err = s.persist(next)
			s.mu.Unlock()
			if err != nil {
				httpapi.Reject(w, 503, "MODEL_GATEWAY_STORAGE_FAILED")
				return
			}
		}
	}
	patch := backup
	if !input.Restore {
		patch = map[string]any{"connection": map[string]any{"baseUrl": base, "apiKey": key}, "main": map[string]any{"model": input.Main, "images": false, "contextWindow": nil, "reasoningEffort": nil}, "worker": map[string]any{"model": input.Worker, "images": false, "contextWindow": nil, "reasoningEffort": nil}}
		if rolePatch != nil {
			rolePatch["connection"] = patch["connection"]
			patch = rolePatch
		}
	}
	if _, err := s.runtimeModels(r, "PUT", patch); err != nil {
		httpapi.Reject(w, 503, err.Error())
		return
	}
	s.mu.Lock()
	if err := s.persist(s.snapshot()); err != nil {
		s.mu.Unlock()
		httpapi.Reject(w, 503, "MODEL_GATEWAY_STORAGE_FAILED")
		return
	}
	view := s.view(r.Context())
	s.mu.Unlock()
	httpapi.WriteJSON(w, 200, map[string]any{"data": view})
}

func (s *CatalogStore) roamiRolePatch(r *http.Request, catalog ModelCatalog, selectedRole, model string) (map[string]any, error) {
	current, err := s.runtimeModels(r, "GET", nil)
	if err != nil {
		return nil, err
	}
	patch := map[string]any{selectedRole: map[string]any{"model": model, "images": false, "contextWindow": nil, "reasoningEffort": nil}}
	other := "worker"
	if selectedRole == "worker" {
		other = "main"
	}
	route, err := hostroute.Read(s.state.paths, other)
	if err != nil {
		return nil, err
	}
	matched := ""
	if route.Endpoint == s.baseURL+"/v1" {
		if candidate := catalog.findGatewayModel(route.Model); candidate != nil {
			matched = candidate.ID
		}
	}
	for _, candidate := range catalog.Models {
		if matched != "" {
			break
		}
		if candidate.Strategy != "fixed" || len(candidate.Candidates) != 1 {
			continue
		}
		upstream := candidate.Candidates[0]
		for _, source := range catalog.Sources {
			if source.ID == upstream.SourceID && source.Protocol == "openai-completions" && source.BaseURL == route.Endpoint && source.APIKey == route.Key && upstream.Model == route.Model {
				matched = candidate.ID
				break
			}
		}
	}
	if matched == "" {
		return nil, errors.New("MODEL_ROLE_REQUIRES_BINDING")
	}
	row, ok := current[other].(map[string]any)
	if !ok {
		return nil, errors.New("MODEL_GATEWAY_UNAVAILABLE")
	}
	// Changing the shared endpoint must not reset the other role's overrides.
	patch[other] = map[string]any{"model": matched, "images": row["images"], "contextWindow": row["configuredContextWindow"], "reasoningEffort": row["reasoningEffort"]}
	return patch, nil
}
