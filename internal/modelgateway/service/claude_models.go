package service

import (
	"context"
	"strings"
)

const claudeModelPrefix = "roami-claude/"

func (h *Handler) claudeRouteWindow(ctx context.Context, source ModelSource, revision, model string) int {
	for _, detail := range h.routingSourceDirectory(ctx, source, revision).Details {
		if detail.ID == model && detail.Context > 0 {
			return detail.Context
		}
	}
	// Alibaba Token Plan's model list omits the window documented for this snapshot.
	// https://help.aliyun.cn/zh/model-studio/codex
	if strings.TrimRight(source.BaseURL, "/") == "https://token-plan.maas.qianwenaiapi.com/compatible-mode/v1" && model == "deepseek-v4.1-flash-1017" {
		return 1000000
	}
	return 0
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
