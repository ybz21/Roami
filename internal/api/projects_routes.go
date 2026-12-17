package api

import (
	"context"

	"github.com/gin-gonic/gin"
)

func (a *API) ProjectActivity(c *gin.Context)          { a.projectsRoutes().ProjectActivity(c) }
func (a *API) ProjectCreate(c *gin.Context)            { a.projectsRoutes().ProjectCreate(c) }
func (a *API) ProjectDelete(c *gin.Context)            { a.projectsRoutes().ProjectDelete(c) }
func (a *API) ProjectOKRCollect(c *gin.Context)        { a.okrRoutes().ProjectOKRCollect(c) }
func (a *API) ProjectOKRCollector(ctx context.Context) { a.okrRoutes().ProjectOKRCollector(ctx) }
func (a *API) ProjectOKRDashboard(c *gin.Context)      { a.okrRoutes().ProjectOKRDashboard(c) }
func (a *API) ProjectOKRDashboardDocument(c *gin.Context) {
	a.okrRoutes().ProjectOKRDashboardDocument(c)
}
func (a *API) ProjectOKRDashboardSpec(c *gin.Context) {
	a.okrRoutes().ProjectOKRDashboardSpec(c)
}
func (a *API) ProjectOKRDashboardWidgetUpsert(c *gin.Context) {
	a.okrRoutes().ProjectOKRDashboardWidgetUpsert(c)
}
func (a *API) ProjectOKRDashboardWidgetDelete(c *gin.Context) {
	a.okrRoutes().ProjectOKRDashboardWidgetDelete(c)
}
func (a *API) ProjectOKRDashboardHTMLMetrics(c *gin.Context) {
	a.okrRoutes().ProjectOKRDashboardHTMLMetrics(c)
}
func (a *API) ProjectOKREvidence(c *gin.Context)     { a.okrRoutes().ProjectOKREvidence(c) }
func (a *API) ProjectOKRGet(c *gin.Context)          { a.okrRoutes().ProjectOKRGet(c) }
func (a *API) ProjectOKRLegacySwarm(c *gin.Context)  { a.okrRoutes().ProjectOKRLegacySwarm(c) }
func (a *API) ProjectOKRMemory(c *gin.Context)       { a.okrRoutes().ProjectOKRMemory(c) }
func (a *API) ProjectOKRMetricUpsert(c *gin.Context) { a.okrRoutes().ProjectOKRMetricUpsert(c) }
func (a *API) ProjectOKRMetricDelete(c *gin.Context) { a.okrRoutes().ProjectOKRMetricDelete(c) }
func (a *API) ProjectOKRMetricRecord(c *gin.Context) { a.okrRoutes().ProjectOKRMetricRecord(c) }
func (a *API) ProjectOKRMetricRecordBatch(c *gin.Context) {
	a.okrRoutes().ProjectOKRMetricRecordBatch(c)
}
func (a *API) ProjectOKRObserve(c *gin.Context)     { a.okrRoutes().ProjectOKRObserve(c) }
func (a *API) ProjectOKROverview(c *gin.Context)    { a.okrRoutes().ProjectOKROverview(c) }
func (a *API) ProjectOKRReview(c *gin.Context)      { a.okrRoutes().ProjectOKRReview(c) }
func (a *API) ProjectOKRSave(c *gin.Context)        { a.okrRoutes().ProjectOKRSave(c) }
func (a *API) ProjectOKRSwarmRoster(c *gin.Context) { a.okrRoutes().ProjectOKRSwarmRoster(c) }
func (a *API) ProjectOKRSync(c *gin.Context)        { a.okrRoutes().ProjectOKRSync(c) }
func (a *API) ProjectOKRValidate(c *gin.Context)    { a.okrRoutes().ProjectOKRValidate(c) }
func (a *API) ProjectPrefs(c *gin.Context)          { a.projectsRoutes().ProjectPrefs(c) }
func (a *API) ProjectsCatalog(c *gin.Context)       { a.projectsRoutes().ProjectsCatalog(c) }
func (a *API) ProjectsList(c *gin.Context)          { a.projectsRoutes().ProjectsList(c) }
func (a *API) Search(c *gin.Context)                { a.searchRoutes().Search(c) }
func (a *API) SearchContent(c *gin.Context)         { a.searchRoutes().SearchContent(c) }
