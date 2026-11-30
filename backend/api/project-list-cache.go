package api

import (
	"context"
	"sync"
	"time"

	"github.com/gin-gonic/gin"
)

const (
	projectListTTL     = 5 * time.Second
	projectListRetry   = time.Second
	projectListTimeout = 20 * time.Second
)

type projectListCache struct {
	// Catalog writes can wait for SQLite while snapshot readers keep using mu.
	catalogMu  sync.Mutex
	mu         sync.Mutex
	generation uint64
	body       gin.H
	freshUntil time.Time
	retryAfter time.Time
	refresh    *projectListRefresh
}

type projectListRefresh struct {
	done        chan struct{}
	invalidated chan struct{}
	cancel      context.CancelFunc
	body        gin.H
}

func (a *API) cachedProjects(ctx context.Context) gin.H {
	cache := &a.projectList
	for ctx.Err() == nil {
		cache.mu.Lock()
		now := time.Now()
		body := cache.body
		generation := cache.generation
		refresh := cache.refresh
		if refresh == nil && (body == nil || (!now.Before(cache.freshUntil) && !now.Before(cache.retryAfter))) {
			// Other readers still need the result if this client disconnects.
			refreshCtx, cancel := context.WithTimeout(context.Background(), projectListTimeout)
			refresh = &projectListRefresh{
				done: make(chan struct{}), invalidated: make(chan struct{}), cancel: cancel,
			}
			cache.refresh = refresh
			go a.refreshProjects(refreshCtx, generation, refresh)
		}
		cache.mu.Unlock()

		if body != nil {
			return body
		}
		select {
		case <-ctx.Done():
			return nil
		case <-refresh.invalidated:
			continue
		case <-refresh.done:
		}
		cache.mu.Lock()
		current := generation == cache.generation
		cache.mu.Unlock()
		if current {
			return refresh.body
		}
	}
	return nil
}

func (a *API) refreshProjects(ctx context.Context, generation uint64, refresh *projectListRefresh) {
	defer refresh.cancel()
	_, body, complete := a.readProjects(ctx, "", generation)

	cache := &a.projectList
	cache.mu.Lock()
	defer cache.mu.Unlock()
	refresh.body = body
	if cache.refresh == refresh {
		cache.refresh = nil
		if complete && ctx.Err() == nil {
			cache.body = body
			cache.freshUntil = time.Now().Add(projectListTTL)
		} else {
			cache.retryAfter = time.Now().Add(projectListRetry)
		}
	}
	close(refresh.done)
}

func (c *projectListCache) invalidate() {
	c.catalogMu.Lock()
	defer c.catalogMu.Unlock()
	c.invalidateCatalogLocked()
}

func (c *projectListCache) invalidateCatalogLocked() {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.generation++
	c.body = nil
	c.retryAfter = time.Time{}
	if c.refresh != nil {
		c.refresh.cancel()
		close(c.refresh.invalidated)
		c.refresh = nil
	}
}

func (c *projectListCache) revision() uint64 {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.generation
}

// List reads also maintain the catalog. Fence those writes against explicit changes.
func (c *projectListCache) apply(ctx context.Context, generation uint64, update func()) {
	c.catalogMu.Lock()
	defer c.catalogMu.Unlock()
	if c.revision() == generation && ctx.Err() == nil {
		update()
	}
}
