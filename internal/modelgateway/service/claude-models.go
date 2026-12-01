package service

import (
	"strings"
	"unicode"
)

const claudeModelPrefix = "roami-claude/"

func (n gatewayNames) claudeModelNames(c ModelCatalog, hidden map[ModelCandidate]bool) map[string]string {
	names := make(map[string]string, len(c.Models))
	counts := make(map[string]int, len(c.Models))
	for _, model := range c.Models {
		if !model.IsEnabled() || model.HiddenAtGateway(hidden) {
			continue
		}
		route := n.published[model.ID]
		name := model.GatewayAlias
		switch {
		case route.Upstream != "":
			name = route.Source + "/" + route.Upstream
		case !model.Aggregate && name == "":
			name = strings.TrimSpace(route.displayName(model))
		}
		if name == "" || strings.IndexFunc(name, unicode.IsControl) >= 0 || strings.Contains(name, "`") {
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

// Claude's discovery keeps only IDs containing claude or anthropic.
func (c ModelCatalog) catalogModelID(kind, id string) string {
	if kind == "claude" {
		name := strings.TrimPrefix(id, claudeModelPrefix)
		if trimmed, suffix := strings.CutSuffix(name, "[1m]"); suffix && c.findGatewayModel(name) == nil {
			name = trimmed
		}
		if name != id && name != gatewayDefaultModel && name != c.identity.defaultName() && c.findGatewayModel(name) == nil && c.findGatewayModel(id) != nil {
			return id
		}
		id = name
	}
	if id == c.identity.defaultName() {
		return gatewayDefaultModel
	}
	return id
}
