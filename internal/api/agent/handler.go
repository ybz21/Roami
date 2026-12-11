// Package agent serves executor inventory, capabilities, verification and model profiles.
package agent

import agentproviders "github.com/ybz21/Roami/internal/agent/providers"

type Handler struct {
	AgentProviders    *agentproviders.Store
	AgentVerification *AgentVerificationStore
	EnvPairs          func() []string
}

func (a *Handler) envPairs() []string {
	if a == nil || a.EnvPairs == nil {
		return nil
	}
	return a.EnvPairs()
}
