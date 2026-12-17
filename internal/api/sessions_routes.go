package api

import (
	"context"

	"github.com/gin-gonic/gin"
)

func (a *API) ActivePane(c *gin.Context)            { a.sessionsRoutes().ActivePane(c) }
func (a *API) AgentLinkLoop()                       { a.sessionsRoutes().AgentLinkLoop() }
func (a *API) Capture(c *gin.Context)               { a.sessionsRoutes().Capture(c) }
func (a *API) ClosePane(c *gin.Context)             { a.sessionsRoutes().ClosePane(c) }
func (a *API) ContinueSessionReview(c *gin.Context) { a.sessionsRoutes().ContinueSessionReview(c) }
func (a *API) GitBranches(c *gin.Context)           { a.sessionsRoutes().GitBranches(c) }
func (a *API) Keys(c *gin.Context)                  { a.sessionsRoutes().Keys(c) }
func (a *API) KillSession(c *gin.Context)           { a.sessionsRoutes().KillSession(c) }
func (a *API) LifecycleAccept(c *gin.Context)       { a.sessionsRoutes().LifecycleAccept(c) }
func (a *API) LifecycleAction(c *gin.Context)       { a.sessionsRoutes().LifecycleAction(c) }
func (a *API) LifecycleEvents(c *gin.Context)       { a.sessionsRoutes().LifecycleEvents(c) }
func (a *API) LifecycleGet(c *gin.Context)          { a.sessionsRoutes().LifecycleGet(c) }
func (a *API) LifecycleList(c *gin.Context)         { a.sessionsRoutes().LifecycleList(c) }
func (a *API) NewSession(c *gin.Context)            { a.sessionsRoutes().NewSession(c) }
func (a *API) RaceCleanup(c *gin.Context)           { a.sessionsRoutes().RaceCleanup(c) }
func (a *API) RaceCreate(c *gin.Context)            { a.sessionsRoutes().RaceCreate(c) }
func (a *API) RaceCrown(c *gin.Context)             { a.sessionsRoutes().RaceCrown(c) }
func (a *API) RaceDelete(c *gin.Context)            { a.sessionsRoutes().RaceDelete(c) }
func (a *API) RaceList(c *gin.Context)              { a.sessionsRoutes().RaceList(c) }
func (a *API) RenameSession(c *gin.Context)         { a.sessionsRoutes().RenameSession(c) }
func (a *API) Send(c *gin.Context)                  { a.sessionsRoutes().Send(c) }
func (a *API) SessionAnnotations(c *gin.Context)    { a.sessionsRoutes().SessionAnnotations(c) }
func (a *API) SessionCloseWithWorktree(c *gin.Context) {
	a.sessionsRoutes().SessionCloseWithWorktree(c)
}
func (a *API) SessionCwd(c *gin.Context)           { a.sessionsRoutes().SessionCwd(c) }
func (a *API) SessionEventLoop()                   { a.sessionsRoutes().SessionEventLoop() }
func (a *API) SessionFork(c *gin.Context)          { a.sessionsRoutes().SessionFork(c) }
func (a *API) SessionForkWorktree(c *gin.Context)  { a.sessionsRoutes().SessionForkWorktree(c) }
func (a *API) SessionHistory(c *gin.Context)       { a.sessionsRoutes().SessionHistory(c) }
func (a *API) SessionPause(c *gin.Context)         { a.sessionsRoutes().SessionPause(c) }
func (a *API) SessionProcessStop(c *gin.Context)   { a.sessionsRoutes().SessionProcessStop(c) }
func (a *API) SessionProcesses(c *gin.Context)     { a.sessionsRoutes().SessionProcesses(c) }
func (a *API) SessionRestore(c *gin.Context)       { a.sessionsRoutes().SessionRestore(c) }
func (a *API) SessionResume(c *gin.Context)        { a.sessionsRoutes().SessionResume(c) }
func (a *API) SessionReviewHistory(c *gin.Context) { a.sessionsRoutes().SessionReviewHistory(c) }
func (a *API) SessionRoster(ctx context.Context) ([]byte, error) {
	return a.sessionsRoutes().SessionRoster(ctx)
}
func (a *API) SessionTerminalAction(c *gin.Context) { a.sessionsRoutes().SessionTerminalAction(c) }
func (a *API) SessionType(c *gin.Context)           { a.sessionsRoutes().SessionType(c) }
func (a *API) SessionWindows(c *gin.Context)        { a.sessionsRoutes().SessionWindows(c) }
func (a *API) SessionWorktreeStatus(c *gin.Context) { a.sessionsRoutes().SessionWorktreeStatus(c) }
func (a *API) Sessions(c *gin.Context)              { a.sessionsRoutes().Sessions(c) }
func (a *API) SessionsOverview(c *gin.Context)      { a.sessionsRoutes().SessionsOverview(c) }
func (a *API) Spawn(c *gin.Context)                 { a.sessionsRoutes().Spawn(c) }
func (a *API) StartSessionLifecycle(ctx context.Context) func() {
	return a.sessionsRoutes().StartSessionLifecycle(ctx)
}
func (a *API) SyncLoop()                            { a.sessionsRoutes().SyncLoop() }
func (a *API) WorktreeCheckMerged(c *gin.Context)   { a.sessionsRoutes().WorktreeCheckMerged(c) }
func (a *API) WorktreeCleanupMerged(c *gin.Context) { a.sessionsRoutes().WorktreeCleanupMerged(c) }
func (a *API) WorktreeCreate(c *gin.Context)        { a.sessionsRoutes().WorktreeCreate(c) }
func (a *API) WorktreeDiff(c *gin.Context)          { a.sessionsRoutes().WorktreeDiff(c) }
func (a *API) WorktreeFinish(c *gin.Context)        { a.sessionsRoutes().WorktreeFinish(c) }
func (a *API) WorktreeList(c *gin.Context)          { a.sessionsRoutes().WorktreeList(c) }
func (a *API) WorktreeListAll(c *gin.Context)       { a.sessionsRoutes().WorktreeListAll(c) }
func (a *API) WorktreeMerge(c *gin.Context)         { a.sessionsRoutes().WorktreeMerge(c) }
func (a *API) WorktreePrune(c *gin.Context)         { a.sessionsRoutes().WorktreePrune(c) }
func (a *API) WorktreeRemove(c *gin.Context)        { a.sessionsRoutes().WorktreeRemove(c) }
func (a *API) WorktreeSessionCreate(c *gin.Context) { a.sessionsRoutes().WorktreeSessionCreate(c) }
func (a *API) WorktreeSync(c *gin.Context)          { a.sessionsRoutes().WorktreeSync(c) }
