package service

import "strings"

type gatewayLabels struct {
	Sources      map[string]string `json:"sources,omitempty"`
	Routes       map[string]string `json:"routes,omitempty"`
	DirectOwners map[string]string `json:"directOwners,omitempty"`
}

func sourcePublicationSlug(source ModelSource) string {
	label := source.Connector
	if label == "" && !sourceCredentialValue(source, source.Name) && !strings.ContainsAny(source.Name, "/{}") {
		label = source.Name
	}
	return publicationSlug(label, "source", 36)
}

func routePublicationSlug(model CatalogModel, sources map[string]ModelSource) string {
	if model.Aggregate {
		return publicationSlug(model.Name, "pool", 40)
	}
	if len(model.Candidates) == 1 {
		candidate := model.Candidates[0]
		if model.Name == candidate.Model && !publishableUpstreamID(sources[candidate.SourceID], candidate.Model) {
			return "route"
		}
	}
	return publicationSlug(model.Name, "route", 40)
}

func publicationSlug(label, fallback string, limit int) string {
	slug := gatewaySlug(label, limit)
	if slug == "" || opaqueGatewayKey.MatchString(slug) {
		return fallback
	}
	return slug
}

// Save generated labels so a display-name edit does not rename advertised routes.
func (c ModelCatalog) publicationLabels() gatewayLabels {
	labels := gatewayLabels{Sources: map[string]string{}, Routes: map[string]string{}, DirectOwners: map[string]string{}}
	sources := make(map[string]ModelSource, len(c.Sources))
	for _, source := range c.Sources {
		sources[source.ID] = source
		slug := c.labels.Sources[source.ID]
		if slug == "" {
			slug = sourcePublicationSlug(source)
		}
		labels.Sources[source.ID] = slug
	}
	for _, model := range c.Models {
		slug := c.labels.Routes[model.ID]
		if slug == "" {
			slug = routePublicationSlug(model, sources)
		}
		labels.Routes[model.ID] = slug
		if model.Aggregate || len(model.Candidates) != 1 {
			continue
		}
		key := model.Candidates[0].Identity()
		if _, assigned := labels.DirectOwners[key]; !assigned {
			owner := c.labels.DirectOwners[key]
			if owner == "" || !directOwnerExists(c.Models, owner, key) {
				owner = model.ID
			}
			labels.DirectOwners[key] = owner
		}
	}
	return labels
}

func directOwnerExists(models []CatalogModel, id, identity string) bool {
	for _, model := range models {
		if model.ID == id && !model.Aggregate && len(model.Candidates) == 1 && model.Candidates[0].Identity() == identity {
			return true
		}
	}
	return false
}
