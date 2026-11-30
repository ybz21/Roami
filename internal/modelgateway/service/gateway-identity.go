package service

import (
	"os"
	"regexp"
	"strings"
)

type gatewayIdentity struct {
	Rack    string `json:"rack"`
	Node    string `json:"node"`
	Gateway string `json:"gateway"`
	Prefix  string `json:"prefix"`
}

var slugSeparator = regexp.MustCompile(`[^a-z0-9]+`)

func gatewaySlug(value string, limit int) string {
	slug := slugSeparator.ReplaceAllString(strings.ToLower(value), "-")
	slug = strings.Trim(slug, "-")
	return strings.TrimRight(slug[:min(len(slug), limit)], "-")
}

func localGatewayIdentity() gatewayIdentity {
	segment := func(variable, fallback string) string {
		if value := gatewaySlug(os.Getenv(variable), 24); value != "" {
			return value
		}
		return fallback
	}
	hostname, _ := os.Hostname()
	node := gatewaySlug(hostname, 24)
	if node == "" {
		node = "node"
	}
	id := gatewayIdentity{
		Rack:    segment("ROAMI_MODEL_GATEWAY_RACK", "local"),
		Node:    segment("ROAMI_MODEL_GATEWAY_NODE", node),
		Gateway: segment("ROAMI_MODEL_GATEWAY_NAME", "gateway"),
	}
	id.Prefix = "roami.gateway/" + id.Rack + "/" + id.Node + "/" + id.Gateway
	return id
}

func (id gatewayIdentity) defaultName() string {
	return id.Prefix + "/default"
}
