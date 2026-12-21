package server

import (
	"context"
	"sync"

	"github.com/gin-gonic/gin"
	"github.com/ybz21/Roami/internal/api"
	"github.com/ybz21/Roami/internal/cron"
)

type backgroundLifecycle struct {
	cancel context.CancelFunc
	done   chan struct{}
}

var backgroundWorkers sync.Map

func startBackgroundWorkers(engine *gin.Engine, handler *api.API, cfg Config) (*cron.Service, *swarmV2Runtime) {
	parent := cfg.Lifecycle
	if parent == nil {
		parent = context.Background()
	}
	ctx, cancel := context.WithCancel(parent)
	worker := &backgroundLifecycle{cancel: cancel, done: make(chan struct{})}
	backgroundWorkers.Store(engine, worker)
	cronService, cronDone := startCron(ctx, cfg)
	swarmV2, swarmV2Done := startSwarmV2(ctx, cfg, handler)
	memoryPatrolDone := startMemoryPatrol(ctx, cfg)
	stopSessions := handler.StartSessionLifecycle(ctx)
	collectorDone := make(chan struct{})
	go func() {
		defer close(collectorDone)
		handler.ProjectOKRCollector(ctx)
	}()
	go func() {
		<-ctx.Done()
		cancel()
		stopSessions()
		<-collectorDone
		<-memoryPatrolDone
		<-swarmV2Done
		<-cronDone
		close(worker.done)
		backgroundWorkers.Delete(engine)
	}()
	return cronService, swarmV2
}

// Close cancels and joins the background workers for this engine. Managed SQLite connections
// remain owned by the platform pool, which may also serve another engine in this process.
func Close(engine *gin.Engine) {
	if value, ok := backgroundWorkers.LoadAndDelete(engine); ok {
		worker := value.(*backgroundLifecycle)
		worker.cancel()
		<-worker.done
	}
}
