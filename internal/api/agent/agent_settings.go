package agent

import (
	"net/http"

	"github.com/gin-gonic/gin"
	agentproviders "github.com/ybz21/Roami/internal/agent/providers"
)

func (a *Handler) AgentNativeSettings(c *gin.Context) {
	if a.AgentProviders == nil {
		c.JSON(http.StatusServiceUnavailable, gin.H{"error": gin.H{"code": "MODEL_STORE_UNAVAILABLE"}})
		return
	}
	view, err := a.AgentProviders.NativeSettings(c.Request.Context(), c.Param("kind"))
	if err != nil {
		providerError(c, err)
		return
	}
	c.JSON(http.StatusOK, view)
}

func (a *Handler) SaveAgentNativeSettings(c *gin.Context) {
	if a.AgentProviders == nil {
		c.JSON(http.StatusServiceUnavailable, gin.H{"error": gin.H{"code": "MODEL_STORE_UNAVAILABLE"}})
		return
	}
	var input agentproviders.NativeSettingsUpdate
	if !settingsBody(c, &input) {
		return
	}
	view, err := a.AgentProviders.SaveNativeSettings(c.Request.Context(), c.Param("kind"), input)
	if err != nil {
		providerError(c, err)
		return
	}
	c.JSON(http.StatusOK, view)
}
