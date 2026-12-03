package api

import (
	"github.com/gin-gonic/gin"
)

func (a *API) GitAction(c *gin.Context)     { a.gitRoutes().GitAction(c) }
func (a *API) GitCommit(c *gin.Context)     { a.gitRoutes().GitCommit(c) }
func (a *API) GitDiff(c *gin.Context)       { a.gitRoutes().GitDiff(c) }
func (a *API) GitDiscard(c *gin.Context)    { a.gitRoutes().GitDiscard(c) }
func (a *API) GitGraph(c *gin.Context)      { a.gitRoutes().GitGraph(c) }
func (a *API) GitInitialize(c *gin.Context) { a.gitRoutes().GitInitialize(c) }
func (a *API) GitIsRepo(c *gin.Context)     { a.gitRoutes().GitIsRepo(c) }
func (a *API) GitOp(c *gin.Context)         { a.gitRoutes().GitOp(c) }
func (a *API) GitPR(c *gin.Context)         { a.gitRoutes().GitPR(c) }
func (a *API) GitRefs(c *gin.Context)       { a.gitRoutes().GitRefs(c) }
func (a *API) GitShow(c *gin.Context)       { a.gitRoutes().GitShow(c) }
func (a *API) GitStage(c *gin.Context)      { a.gitRoutes().GitStage(c) }
func (a *API) GitStatus(c *gin.Context)     { a.gitRoutes().GitStatus(c) }
func (a *API) GitUnstage(c *gin.Context)    { a.gitRoutes().GitUnstage(c) }
