package service

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"net/http"
	"sort"
	"sync"
	"time"

	"github.com/ybz21/Roami/internal/agent/providers"
	modelcatalog "github.com/ybz21/Roami/internal/modelgateway/catalog"
	"github.com/ybz21/Roami/internal/modelgateway/directory"
	"github.com/ybz21/Roami/internal/modelgateway/httpapi"
	"github.com/ybz21/Roami/internal/modelgateway/routing"
)

type sourceDirectoryEntry struct {
	Fingerprint string
	Details     []agentproviders.SourceModelDetail
	ObservedAt  time.Time
	Problem     string
}

func sourceDirectoryFingerprint(source ModelSource) string {
	raw, _ := json.Marshal(struct {
		ID, Connector, PluginSourceID, PluginRevision, BaseURL, Protocol, AuthMode, Credential string
		SkipTLSVerification                                                                    bool              `json:",omitempty"`
		Headers                                                                                map[string]string `json:",omitempty"`
	}{source.ID, source.Connector, source.PluginSourceID, source.PluginRevision, source.BaseURL, source.Protocol, source.AuthMode, source.APIKey, source.SkipTLSVerification, source.Headers})
	digest := sha256.Sum256(raw)
	return hex.EncodeToString(digest[:])
}
func (s *CatalogStore) rememberSourceDetails(source ModelSource, revision string, details []agentproviders.SourceModelDetail) {
	s.rememberSourceDirectory(source, revision, sourceDirectoryEntry{Fingerprint: sourceDirectoryFingerprint(source), Details: details, ObservedAt: time.Now()})
}
func (s *CatalogStore) rememberSourceDirectory(source ModelSource, revision string, entry sourceDirectoryEntry) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if revision != s.value.Revision {
		return
	}
	// Unsaved discovery must never replace a configured source's evidence.
	for _, saved := range s.value.Sources {
		if saved.ID == source.ID && sourceDirectoryFingerprint(saved) == entry.Fingerprint {
			if s.directory == nil {
				s.directory = map[string]sourceDirectoryEntry{}
			}
			s.directory[source.ID] = entry
		}
	}
}

func (h *Handler) routingSourceDirectory(ctx context.Context, source ModelSource, revision string) sourceDirectoryEntry {
	s := h.Catalog
	fingerprint := sourceDirectoryFingerprint(source)
	cached := func() (sourceDirectoryEntry, bool) {
		s.mu.Lock()
		entry := s.directory[source.ID]
		s.mu.Unlock()
		ttl := 15 * time.Minute
		if entry.Problem != "" {
			ttl = time.Minute
		}
		return entry, entry.Fingerprint == fingerprint && time.Since(entry.ObservedAt) < ttl
	}
	if entry, ok := cached(); ok {
		return entry
	}
	result := s.directoryReads.DoChan(revision+"/"+fingerprint, func() (any, error) {
		if entry, ok := cached(); ok {
			return entry, nil
		}
		callCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 6*time.Second)
		defer cancel()
		_, details, err := h.fetchSourceModels(callCtx, source)
		entry := sourceDirectoryEntry{Fingerprint: fingerprint, Details: details, ObservedAt: time.Now()}
		if err != nil {
			entry.Details, entry.Problem = nil, "directory"
			if err.Error() == "MODEL_LIST_UNAUTHORIZED" {
				entry.Problem = "authorization"
			}
		}
		s.rememberSourceDirectory(source, revision, entry)
		return entry, nil
	})
	select {
	case <-ctx.Done():
		return sourceDirectoryEntry{Problem: "directory"}
	case result := <-result:
		return result.Val.(sourceDirectoryEntry)
	}
}
func (s *CatalogStore) directoryRows(catalog ModelCatalog, all bool) []directory.Row {
	pricing, _ := s.state.accounting.Configuration()
	details, pluginFree := s.cachedModelDetails(catalog)
	return directory.Build(catalog.Models, catalog.Sources, details, pluginFree, pricing.Pricing, all)
}

func (s *CatalogStore) cachedModelDetails(catalog ModelCatalog) (map[ModelCandidate]agentproviders.SourceModelDetail, map[ModelCandidate]bool) {
	details := map[ModelCandidate]agentproviders.SourceModelDetail{}
	pluginFree := map[ModelCandidate]bool{}
	for _, source := range catalog.Sources {
		s.mu.Lock()
		entry := s.directory[source.ID]
		s.mu.Unlock()
		if entry.Fingerprint == sourceDirectoryFingerprint(source) && time.Since(entry.ObservedAt) < 15*time.Minute {
			for _, detail := range entry.Details {
				details[ModelCandidate{SourceID: source.ID, Model: detail.ID}] = detail
			}
		}
		if source.PluginSourceID != "" && s.plugins != nil {
			if saved, err := s.plugins.ReadSource(source.PluginSourceID); err == nil {
				if provider, err := s.plugins.CachedProvider(saved); err == nil && !provider.FellBack {
					for _, model := range provider.Models {
						candidate := ModelCandidate{SourceID: source.ID, Model: model.ID}
						if provider.SignedIn && routing.AccountPricingModel(&model, len(provider.Accounts)).Free {
							pluginFree[candidate] = true
						}
						if _, exists := details[candidate]; exists {
							continue
						}
						tools, reasoning := model.Tools, model.Reasoning
						detail := agentproviders.SourceModelDetail{ID: model.ID, Name: model.Name, Context: model.Context, Output: model.Output, Tools: &tools, Reasoning: &reasoning, InputModalities: []string{"text"}}
						if model.Image {
							detail.InputModalities = append(detail.InputModalities, "image")
						}
						if model.Free {
							zero := 0.0
							detail.InputPrice = &zero
							detail.OutputPrice = &zero
						}
						details[candidate] = detail
					}
				}
			}
		}
	}
	return details, pluginFree
}

func contextRouteSources(catalog ModelCatalog, routes []string) []ModelSource {
	models := make(map[string]CatalogModel, len(catalog.Models))
	for _, model := range catalog.Models {
		models[model.ID] = model
	}
	hidden := modelcatalog.HiddenGatewayMembers(catalog.Models)
	names := catalog.gatewayNames()
	visited, sourceIDs := map[string]bool{}, map[string]bool{}
	var visit func(CatalogModel)
	visit = func(model CatalogModel) {
		if visited[model.ID] || !model.IsEnabled() {
			return
		}
		visited[model.ID] = true
		for _, candidate := range model.Candidates {
			if candidate.SourceID == groupSource {
				if member, exists := models[candidate.Model]; exists {
					visit(member)
				}
			} else {
				sourceIDs[candidate.SourceID] = true
			}
		}
	}
	for _, route := range routes {
		if model := names.find(catalog.Models, route); model != nil && !model.HiddenAtGateway(hidden) {
			visit(*model)
		}
	}
	sources := make([]ModelSource, 0, len(sourceIDs))
	for _, source := range catalog.Sources {
		if sourceIDs[source.ID] {
			sources = append(sources, source)
		}
	}
	return sources
}

func (h *Handler) refreshModelDirectory(ctx context.Context, revision string, sources []ModelSource, force bool) []string {
	ctx, cancel := context.WithTimeout(ctx, 12*time.Second)
	defer cancel()
	var wait sync.WaitGroup
	var mu sync.Mutex
	failures := []string{}
	gate := make(chan struct{}, 4)
	for _, source := range sources {
		wait.Add(1)
		go func(source ModelSource) {
			defer wait.Done()
			failed := false
			select {
			case gate <- struct{}{}:
				defer func() { <-gate }()
				if !force {
					failed = h.routingSourceDirectory(ctx, source, revision).Problem != ""
				} else if _, details, err := h.fetchSourceModels(ctx, source); err != nil {
					failed = true
				} else {
					h.Catalog.rememberSourceDetails(source, revision, details)
				}
			case <-ctx.Done():
				failed = true
			}
			if failed {
				mu.Lock()
				failures = append(failures, source.ID)
				mu.Unlock()
			}
		}(source)
	}
	wait.Wait()
	sort.Strings(failures)
	return failures
}

func (h *Handler) modelDirectoryManagement(w http.ResponseWriter, r *http.Request) bool {
	if r.URL.Path != "/v1/model-gateway/models" {
		return false
	}
	if r.Method != "GET" {
		httpapi.Reject(w, 405, "MODEL_GATEWAY_ROUTE_NOT_FOUND")
		return true
	}
	if h.Catalog == nil {
		httpapi.Reject(w, 503, "MODEL_GATEWAY_UNAVAILABLE")
		return true
	}
	s := h.Catalog
	s.mu.Lock()
	catalog := s.snapshot()
	s.mu.Unlock()
	query := r.URL.Query()
	names := catalog.gatewayNames()
	requested := query.Get("route")
	var selected *CatalogModel
	if requested != "" {
		selected = names.find(catalog.Models, requested)
	}
	failures := []string{}
	if query.Get("refresh") == "true" {
		sources := catalog.Sources
		if requested != "" {
			sources = contextRouteSources(catalog, []string{requested})
		}
		failures = h.refreshModelDirectory(r.Context(), catalog.Revision, sources, true)
	} else if routes := query["contextRoute"]; len(routes) != 0 {
		failures = h.refreshModelDirectory(r.Context(), catalog.Revision, contextRouteSources(catalog, routes), false)
	}
	rows := s.directoryRows(catalog, query.Get("all") == "true")
	filtered := []directory.Row{}
	includeHidden := query.Get("includeHidden") == "true"
	for _, row := range rows {
		if requested != "" && (selected == nil || !row.Configured || row.ID != selected.ID) {
			continue
		}
		if row.GatewayHidden && !includeHidden {
			continue
		}
		if query.Get("enabled") == "true" && (!row.Configured || !row.Enabled) {
			continue
		}
		if query.Get("free") == "true" && !row.FreeOnly && row.Pricing != "confirmed-free" {
			continue
		}
		if capability := query.Get("capability"); capability != "" && row.Capabilities[capability].Support != "supported" {
			continue
		}
		if row.Configured && row.Enabled && !row.GatewayHidden {
			route := names.published[row.ID]
			row.GatewayModelID, row.SourceKey = route.ID, route.Source
		}
		filtered = append(filtered, row)
	}
	s.mu.Lock()
	changed := s.value.Revision != catalog.Revision
	s.mu.Unlock()
	if changed {
		httpapi.Reject(w, 409, "MODEL_CATALOG_CHANGED")
		return true
	}
	httpapi.WriteJSON(w, 200, map[string]any{"data": map[string]any{"revision": catalog.Revision, "gateway": catalog.identity, "models": filtered, "refreshFailures": failures}})
	return true
}
