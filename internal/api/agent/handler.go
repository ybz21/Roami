// Package agent serves executor inventory, capabilities, verification and model profiles.
package agent

import agentproviders "github.com/ybz21/Roami/internal/agent/providers"

type Handler struct {
	AgentProviders    *agentproviders.Store
	AgentVerification *AgentVerificationStore
}
