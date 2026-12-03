package api

import (
	"github.com/gin-gonic/gin"
)

func (a *API) ChangeWorkspace(c *gin.Context)   { a.settingsRoutes().ChangeWorkspace(c) }
func (a *API) GetPreferences(c *gin.Context)    { a.settingsRoutes().GetPreferences(c) }
func (a *API) GetSpeechConfig(c *gin.Context)   { a.settingsRoutes().GetSpeechConfig(c) }
func (a *API) GetWorkspace(c *gin.Context)      { a.settingsRoutes().GetWorkspace(c) }
func (a *API) MemoryCompression(c *gin.Context) { a.settingsRoutes().MemoryCompression(c) }
func (a *API) MemorySetupScript(c *gin.Context) { a.settingsRoutes().MemorySetupScript(c) }
func (a *API) SessionCompact(c *gin.Context)    { a.settingsRoutes().SessionCompact(c) }
func (a *API) SessionReclaim(c *gin.Context)    { a.settingsRoutes().SessionReclaim(c) }
func (a *API) SetPreferences(c *gin.Context)    { a.settingsRoutes().SetPreferences(c) }
func (a *API) SetSpeechConfig(c *gin.Context)   { a.settingsRoutes().SetSpeechConfig(c) }
func (a *API) SpeechTranscribe(c *gin.Context)  { a.settingsRoutes().SpeechTranscribe(c) }
