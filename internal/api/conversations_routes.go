package api

import (
	"github.com/gin-gonic/gin"
)

func (a *API) AntigravityTranscript(c *gin.Context) { a.conversationsRoutes().AntigravityTranscript(c) }
func (a *API) ClaudeStatus(c *gin.Context)          { a.conversationsRoutes().ClaudeStatus(c) }
func (a *API) ClaudeTranscript(c *gin.Context)      { a.conversationsRoutes().ClaudeTranscript(c) }
func (a *API) ClaudeTranscriptFromRoot(c *gin.Context, projectsRoot, workdir, providerSessionID string) {
	a.conversationsRoutes().ClaudeTranscriptFromRoot(c, projectsRoot, workdir, providerSessionID)
}
func (a *API) CodexStatus(c *gin.Context)        { a.conversationsRoutes().CodexStatus(c) }
func (a *API) CodexTranscript(c *gin.Context)    { a.conversationsRoutes().CodexTranscript(c) }
func (a *API) OpenCodeStatus(c *gin.Context)     { a.conversationsRoutes().OpenCodeStatus(c) }
func (a *API) OpenCodeTranscript(c *gin.Context) { a.conversationsRoutes().OpenCodeTranscript(c) }
func (a *API) MCodeTranscript(c *gin.Context)    { a.conversationsRoutes().MCodeTranscript(c) }
func (a *API) MCodeTranscriptFromRoot(c *gin.Context, mcodeHome, workdir, providerSessionID string, createdAfterMS int64) string {
	return a.conversationsRoutes().MCodeTranscriptFromRoot(c, mcodeHome, workdir, providerSessionID, createdAfterMS)
}
func (a *API) PiTranscript(c *gin.Context)      { a.conversationsRoutes().PiTranscript(c) }
func (a *API) SessionTranscript(c *gin.Context) { a.conversationsRoutes().SessionTranscript(c) }
func (a *API) SessionAgents(c *gin.Context)     { a.conversationsRoutes().SessionAgents(c) }
