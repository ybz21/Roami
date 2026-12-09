// Package respond maps lifecycle and worktree errors to HTTP responses.
package respond

import (
	"context"
	"database/sql"
	"errors"
	"net/http"
	"strings"
	"time"

	"github.com/gin-gonic/gin"
	life "github.com/ybz21/Roami/internal/session/lifecycle"
	"github.com/ybz21/Roami/internal/worktree"
)

func LifecycleError(c *gin.Context, err error) {
	code := "LIFECYCLE_UNAVAILABLE"
	status := http.StatusServiceUnavailable
	switch {
	case errors.Is(err, life.ErrConflict), errors.Is(err, life.ErrRequestKey):
		code = err.Error()
		status = http.StatusConflict
	case errors.Is(err, sql.ErrNoRows):
		code = "LIFECYCLE_NOT_FOUND"
		status = http.StatusNotFound
	default:
		if strings.HasPrefix(err.Error(), "LIFECYCLE_") {
			code = err.Error()
			status = http.StatusConflict
		}
	}
	c.JSON(status, gin.H{"error": gin.H{"code": code}})
}

func WorktreeContext(c *gin.Context) (context.Context, context.CancelFunc) {
	return context.WithTimeout(c.Request.Context(), 60*time.Second)
}

func WorktreeRemoteContext(c *gin.Context) (context.Context, context.CancelFunc) {
	return context.WithTimeout(c.Request.Context(), worktree.DefaultRemoteBudget().HTTPTimeout())
}

// WorktreeError 把领域错误映射为结构化 JSON（保留 code + extra）。
func WorktreeError(c *gin.Context, err error) {
	if we, ok := err.(*worktree.Err); ok {
		status := http.StatusConflict
		switch we.Code {
		case "BAD_PATH", "BAD_BRANCH", "BAD_BASE", "BAD_STRATEGY", "NOT_GIT_REPO", "BAD_REQUEST":
			status = http.StatusBadRequest
		}
		body := gin.H{"code": we.Code, "message": we.Message}
		for k, v := range we.Extra {
			body[k] = v
		}
		c.JSON(status, gin.H{"error": body})
		return
	}
	c.JSON(http.StatusInternalServerError, gin.H{"error": gin.H{"code": "INTERNAL", "message": err.Error()}})
}
