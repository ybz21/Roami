package api

import (
	"github.com/gin-gonic/gin"
)

func (a *API) AgentCapabilities(c *gin.Context)        { a.agentRoutes().AgentCapabilities(c) }
func (a *API) AgentModelOptions(c *gin.Context)        { a.agentRoutes().AgentModelOptions(c) }
func (a *API) AgentModelProfiles(c *gin.Context)       { a.agentRoutes().AgentModelProfiles(c) }
func (a *API) AgentNativeSettings(c *gin.Context)      { a.agentRoutes().AgentNativeSettings(c) }
func (a *API) AgentRegistry(c *gin.Context)            { a.agentRoutes().AgentRegistry(c) }
func (a *API) AgentSettings(c *gin.Context)            { a.agentRoutes().AgentSettings(c) }
func (a *API) ApplyAgentModelProfile(c *gin.Context)   { a.agentRoutes().ApplyAgentModelProfile(c) }
func (a *API) CheckProfessionalAgent(c *gin.Context)   { a.agentRoutes().CheckProfessionalAgent(c) }
func (a *API) DeleteAgentModelProfile(c *gin.Context)  { a.agentRoutes().DeleteAgentModelProfile(c) }
func (a *API) InstallProfessionalAgent(c *gin.Context) { a.agentRoutes().InstallProfessionalAgent(c) }
func (a *API) ProfessionalAgents(c *gin.Context)       { a.agentRoutes().ProfessionalAgents(c) }
func (a *API) RestoreAgentModelProfile(c *gin.Context) { a.agentRoutes().RestoreAgentModelProfile(c) }
func (a *API) SaveAgentModelProfile(c *gin.Context)    { a.agentRoutes().SaveAgentModelProfile(c) }
func (a *API) SaveAgentNativeSettings(c *gin.Context)  { a.agentRoutes().SaveAgentNativeSettings(c) }
func (a *API) SaveAgentSettings(c *gin.Context)        { a.agentRoutes().SaveAgentSettings(c) }
func (a *API) UpgradeProfessionalAgent(c *gin.Context) { a.agentRoutes().UpgradeProfessionalAgent(c) }
func (a *API) UseOfficialAgentModel(c *gin.Context)    { a.agentRoutes().UseOfficialAgentModel(c) }
func (a *API) VerifyProfessionalAgent(c *gin.Context)  { a.agentRoutes().VerifyProfessionalAgent(c) }
