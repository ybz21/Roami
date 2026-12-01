package service

import (
	"crypto/sha256"
	"fmt"
	"regexp"
	"slices"
	"strings"
	"unicode"

	modelcatalog "github.com/ybz21/Roami/internal/modelgateway/catalog"
)

type gatewayNames struct {
	qualified map[string]string
	published map[string]publishedRoute
	owners    map[string]int
}

type publishedRoute struct {
	ID       string
	Source   string
	Upstream string
}

func (route publishedRoute) displayName(model CatalogModel) string {
	if route.Source != "" && route.Upstream == "" && model.Name == model.Candidates[0].Model {
		return "Model route"
	}
	return model.Name
}

// Keep published names usable by the local runtime's model input as well as HTTP clients.
const maxPublishedModelLength = 200

var (
	opaqueGatewayKey = regexp.MustCompile(`(?i)^(?:[0-9a-f]{24,}|[0-9a-f]{8}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{12})$`)
	upstreamSegment  = regexp.MustCompile(`^[A-Za-z0-9_.:@+-]+$`)
)

func gatewayDiscriminator(id string) string {
	digest := sha256.Sum256([]byte(id))
	return fmt.Sprintf("%x", digest[:8])
}

func publicationSourceKey(source ModelSource, slug string) string {
	if source.SourceKey != nil && *source.SourceKey != "" && !opaqueGatewayKey.MatchString(*source.SourceKey) {
		return *source.SourceKey
	}
	if slug == "" {
		slug = sourcePublicationSlug(source)
	}
	// A dot distinguishes generated keys from configured source keys.
	return slug + "." + gatewayDiscriminator(source.ID)
}

func sourceCredentialValue(source ModelSource, id string) bool {
	if id == source.APIKey {
		return true
	}
	for _, value := range source.Headers {
		if id == value {
			return true
		}
	}
	return false
}

func publishableUpstreamID(source ModelSource, id string) bool {
	if sourceCredentialValue(source, id) {
		return false
	}
	for _, segment := range strings.Split(id, "/") {
		if !upstreamSegment.MatchString(segment) || segment == "." || segment == ".." || opaqueGatewayKey.MatchString(segment) {
			return false
		}
	}
	return true
}

func (c ModelCatalog) gatewayNames() gatewayNames {
	sources := make(map[string]ModelSource, len(c.Sources))
	for _, source := range c.Sources {
		sources[source.ID] = source
	}
	names := gatewayNames{qualified: map[string]string{}, published: map[string]publishedRoute{}, owners: map[string]int{}}
	for i, model := range c.Models {
		if model.Aggregate || len(model.Candidates) != 1 {
			continue
		}
		candidate := model.Candidates[0]
		source := sources[candidate.SourceID]
		if source.SourceKey == nil || *source.SourceKey == "" || candidate.Model == source.APIKey {
			continue
		}
		// Native clients interpret these placeholders when reading the model catalog.
		if strings.TrimSpace(candidate.Model) != candidate.Model || strings.Contains(candidate.Model, "{env:") || strings.Contains(candidate.Model, "{file:") {
			continue
		}
		name := *source.SourceKey + "/" + candidate.Model
		// Several saved routes can point to the same upstream. The first owns its qualified name.
		if _, taken := names.owners[name]; taken {
			continue
		}
		names.owners[name] = i
		names.qualified[model.ID] = name
	}
	for i, model := range c.Models {
		route := publishedRoute{}
		path := "route"
		if model.Aggregate {
			path = "pool"
		} else if len(model.Candidates) == 1 {
			candidate := model.Candidates[0]
			if source, ok := sources[candidate.SourceID]; ok {
				route.Source = publicationSourceKey(source, c.labels.Sources[source.ID])
				if publishableUpstreamID(source, candidate.Model) {
					route.Upstream = candidate.Model
					id := c.identity.Prefix + "/source/" + route.Source + "/" + route.Upstream
					owner := c.labels.DirectOwners[candidate.Identity()]
					if _, taken := names.owners[id]; !taken && len(id) <= maxPublishedModelLength && (owner == "" || model.MatchesGatewayName(owner)) {
						route.ID = id
					}
				}
			}
		}
		if route.ID == "" {
			base := c.identity.Prefix + "/" + path + "/"
			key := model.GatewayAlias
			if key == "" {
				key = model.ID
			}
			if key != "" && !opaqueGatewayKey.MatchString(key) && len(base+key) <= maxPublishedModelLength {
				route.ID = base + key
			} else {
				slug := c.labels.Routes[model.ID]
				if slug == "" {
					slug = routePublicationSlug(model, sources)
				}
				route.ID = base + slug + "/" + gatewayDiscriminator(model.ID)
			}
		}
		names.owners[route.ID] = i
		names.published[model.ID] = route
	}
	return names
}

func (n gatewayNames) modelLabels(c ModelCatalog, hidden map[ModelCandidate]bool) map[string]string {
	names := make(map[string]string, len(c.Models))
	counts := make(map[string]int, len(c.Models))
	for _, model := range c.Models {
		if !model.IsEnabled() || model.HiddenAtGateway(hidden) {
			continue
		}
		route := n.published[model.ID]
		name := model.GatewayAlias
		switch {
		case model.Aggregate:
			name = strings.TrimSpace(model.Name)
		case route.Upstream != "":
			name = route.Source + "/" + route.Upstream
		case name == "":
			name = strings.TrimSpace(route.displayName(model))
		}
		if name == "" || strings.IndexFunc(name, unicode.IsControl) >= 0 || strings.Contains(name, "`") || strings.Contains(name, "{env:") || strings.Contains(name, "{file:") {
			name = strings.TrimPrefix(route.ID, c.identity.Prefix+"/")
		}
		names[model.ID] = name
		counts[name]++
	}
	for id, name := range names {
		if counts[name] > 1 {
			// The picker identifies a row by its label, including when routes share an upstream.
			names[id] = name + " · " + gatewayDiscriminator(id)
		}
	}
	return names
}

func (n gatewayNames) additionalNames(model CatalogModel) []string {
	names := slices.Clone(model.AdditionalGatewayNames())
	if name := n.qualified[model.ID]; name != "" {
		names = append(names, name)
	}
	if route := n.published[model.ID]; route.ID != "" {
		names = append(names, route.ID)
	}
	return names
}

func (n gatewayNames) find(models []CatalogModel, name string) *CatalogModel {
	if strings.Contains(name, "/") {
		if index, ok := n.owners[name]; ok {
			return &models[index]
		}
		return nil
	}
	return modelcatalog.FindModel(models, name)
}

func (c ModelCatalog) findGatewayModel(name string) *CatalogModel {
	if !strings.Contains(name, "/") {
		return modelcatalog.FindModel(c.Models, name)
	}
	return c.gatewayNames().find(c.Models, name)
}
