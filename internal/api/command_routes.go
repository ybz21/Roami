package api

import (
	"github.com/gin-gonic/gin"
)

func (a *API) Env(c *gin.Context)                 { a.commandRoutes().Env(c) }
func (a *API) EnvDelete(c *gin.Context)           { a.commandRoutes().EnvDelete(c) }
func (a *API) EnvPush(c *gin.Context)             { a.commandRoutes().EnvPush(c) }
func (a *API) EnvPushPreview(c *gin.Context)      { a.commandRoutes().EnvPushPreview(c) }
func (a *API) EnvSet(c *gin.Context)              { a.commandRoutes().EnvSet(c) }
func (a *API) PluginAudit(c *gin.Context)         { a.commandRoutes().PluginAudit(c) }
func (a *API) PluginConfig(c *gin.Context)        { a.commandRoutes().PluginConfig(c) }
func (a *API) PluginConfigSet(c *gin.Context)     { a.commandRoutes().PluginConfigSet(c) }
func (a *API) PluginDaemonStart(c *gin.Context)   { a.commandRoutes().PluginDaemonStart(c) }
func (a *API) PluginFindings(c *gin.Context)      { a.commandRoutes().PluginFindings(c) }
func (a *API) PluginInstall(c *gin.Context)       { a.commandRoutes().PluginInstall(c) }
func (a *API) PluginNotifications(c *gin.Context) { a.commandRoutes().PluginNotifications(c) }
func (a *API) PluginRestore(c *gin.Context)       { a.commandRoutes().PluginRestore(c) }
func (a *API) PluginRun(c *gin.Context)           { a.commandRoutes().PluginRun(c) }
func (a *API) PluginSetEnabled(enable bool) gin.HandlerFunc {
	return func(c *gin.Context) {
		a.commandRoutes().PluginSetEnabled(c, enable)
	}
}
func (a *API) PluginStatus(c *gin.Context)    { a.commandRoutes().PluginStatus(c) }
func (a *API) PluginTrack(c *gin.Context)     { a.commandRoutes().PluginTrack(c) }
func (a *API) PluginUI(c *gin.Context)        { a.commandRoutes().PluginUI(c) }
func (a *API) PluginUninstall(c *gin.Context) { a.commandRoutes().PluginUninstall(c) }
func (a *API) Plugins(c *gin.Context)         { a.commandRoutes().Plugins(c) }
func (a *API) PluginsRemoved(c *gin.Context)  { a.commandRoutes().PluginsRemoved(c) }
func (a *API) TaskCollect(c *gin.Context)     { a.commandRoutes().TaskCollect(c) }
func (a *API) TaskKill(c *gin.Context)        { a.commandRoutes().TaskKill(c) }
func (a *API) TaskStatus(c *gin.Context)      { a.commandRoutes().TaskStatus(c) }
func (a *API) Tasks(c *gin.Context)           { a.commandRoutes().Tasks(c) }
