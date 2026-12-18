package sessions

import (
	"context"
	"crypto/rand"
	"database/sql"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/gin-gonic/gin"
	"github.com/ybz21/Roami/internal/agent"
	"github.com/ybz21/Roami/internal/api/respond"
	"github.com/ybz21/Roami/internal/worktree"

	agentstartup "github.com/ybz21/Roami/internal/agent/startup"
	"github.com/ybz21/Roami/internal/id"

	life "github.com/ybz21/Roami/internal/session/lifecycle"

	runtime "github.com/ybz21/Roami/internal/runtime"
)

func lifecycleID() string { var b [16]byte; _, _ = rand.Read(b[:]); return hex.EncodeToString(b[:]) }

func (a *Handler) LifecycleAccept(c *gin.Context) {
	if a.Lifecycle == nil {
		respond.LifecycleError(c, fmt.Errorf("unavailable"))
		return
	}
	var b struct {
		Kind       string      `json:"kind"`
		RequestKey string      `json:"requestKey"`
		ResourceID string      `json:"resourceId"`
		Intent     life.Intent `json:"intent"`
	}
	if err := c.ShouldBindJSON(&b); err != nil || len(b.RequestKey) < 8 || len(b.RequestKey) > 200 || (b.Kind != "create" && b.Kind != "close") {
		c.JSON(http.StatusBadRequest, gin.H{"error": gin.H{"code": "BAD_REQUEST"}})
		return
	}
	if b.Kind == "create" {
		if b.Intent.Dir == "" {
			b.Intent.Dir, _ = os.UserHomeDir()
		}
		if !filepath.IsAbs(b.Intent.Dir) || strings.HasPrefix(b.Intent.Parent, "native:") {
			c.JSON(http.StatusBadRequest, gin.H{"error": gin.H{"code": "BAD_REQUEST"}})
			return
		}
		b.Intent.Dir = filepath.Clean(b.Intent.Dir)
		b.Intent.ProjectID = a.resolveSessionProjectID(b.Intent.ProjectID, b.Intent.Dir, "")
		if b.Intent.Parent != "" {
			if !id.Valid(b.Intent.Parent) {
				c.JSON(http.StatusBadRequest, gin.H{"error": gin.H{"code": "BAD_REQUEST"}})
				return
			}
			if _, err := a.Lifecycle.ByKey(b.RequestKey); errors.Is(err, sql.ErrNoRows) {
				identity, e := a.resolveSessionIdentity(c.Request.Context(), b.Intent.Parent)
				if e != nil || identity == "" {
					respond.LifecycleError(c, fmt.Errorf("LIFECYCLE_PARENT_UNAVAILABLE"))
					return
				}
				b.Intent.ParentIdentity = identity
			}
		}
		if b.Intent.Launch != nil && len(b.Intent.Launch.Command) > 8192 {
			c.JSON(http.StatusBadRequest, gin.H{"error": gin.H{"code": "BAD_REQUEST"}})
			return
		}
		if launch := b.Intent.Launch; launch != nil {
			if err := validateScopedLaunch(launch); err != nil {
				respond.LifecycleError(c, err)
				return
			}
		}
		if review := b.Intent.Review; review != nil {
			launch := b.Intent.Launch
			launchValid := launch != nil && strings.TrimSpace(launch.Task) != "" && agent.Get(launch.Agent) != nil &&
				(agent.IsAPI(launch.Agent) || strings.TrimSpace(launch.Command) != "")
			reviewValid := agent.Get(review.Agent) != nil &&
				(agent.IsAPI(review.Agent) || (strings.TrimSpace(review.Command) != "" && len(review.Command) <= 8192))
			if !launchValid || !reviewValid || (review.Trigger != "submit" && review.Trigger != "idle") || launch.AutoReview {
				respond.LifecycleError(c, fmt.Errorf("LIFECYCLE_REVIEW_INVALID"))
				return
			}
			if !agent.IsAPI(review.Agent) {
				if err := validateScopedCommand(review.Agent, review.Command); err != nil {
					respond.LifecycleError(c, err)
					return
				}
			}
		}
		b.ResourceID = id.NewAt(time.Now())
	} else {
		// 关闭以会话名为目标：早于可读 id 格式的旧会话（swarm-*、api …）也必须能关，
		// 用 id.Valid 挡会把它们的关闭请求直接拒在 400。
		if b.ResourceID == "" || len(b.ResourceID) > 256 || (b.Intent.Mode != "keep" && b.Intent.Mode != "discard" && b.Intent.Mode != "merge") {
			c.JSON(http.StatusBadRequest, gin.H{"error": gin.H{"code": "BAD_REQUEST"}})
			return
		}
		if b.Intent.Mode != "keep" && !filepath.IsAbs(b.Intent.Path) {
			respond.LifecycleError(c, fmt.Errorf("LIFECYCLE_CONFIRM_AGAIN"))
			return
		}
		if b.Intent.Mode == "merge" && b.Intent.Snapshot == "" {
			respond.LifecycleError(c, fmt.Errorf("LIFECYCLE_CONFIRM_AGAIN"))
			return
		}
		if b.Intent.SessionIdentity == "" {
			respond.LifecycleError(c, fmt.Errorf("LIFECYCLE_CONFIRM_AGAIN"))
			return
		}
	}
	operation, err := a.Lifecycle.Accept(lifecycleID(), b.ResourceID, b.RequestKey, b.Kind, b.Intent)
	if err != nil {
		respond.LifecycleError(c, err)
		return
	}
	c.JSON(http.StatusAccepted, gin.H{"data": operation})
}

func validateScopedLaunch(launch *life.Launch) error {
	return validateScopedCommand(launch.Agent, launch.Command)
}

func validateScopedCommand(kind, command string) error {
	if kind == "mcode" {
		_, _, err := agent.MCodeInvocation(command)
		return err
	}
	if agent.IsMCodeCommand(command) {
		return fmt.Errorf("LIFECYCLE_MCODE_SCOPED_LAUNCH_REQUIRED")
	}
	return nil
}

func (a *Handler) LifecycleList(c *gin.Context) {
	if a.Lifecycle == nil {
		respond.LifecycleError(c, fmt.Errorf("unavailable"))
		return
	}
	if key := c.Query("requestKey"); key != "" {
		o, err := a.Lifecycle.ByKey(key)
		if err != nil {
			respond.LifecycleError(c, err)
			return
		}
		c.JSON(http.StatusOK, gin.H{"data": o})
		return
	}
	operations, err := a.Lifecycle.List()
	if err != nil {
		respond.LifecycleError(c, err)
		return
	}
	c.JSON(http.StatusOK, gin.H{"data": operations})
}

func (a *Handler) LifecycleGet(c *gin.Context) {
	if a.Lifecycle == nil {
		respond.LifecycleError(c, fmt.Errorf("unavailable"))
		return
	}
	o, err := a.Lifecycle.Get(c.Param("operation"))
	if err != nil {
		respond.LifecycleError(c, err)
		return
	}
	c.JSON(http.StatusOK, gin.H{"data": o})
}

func (a *Handler) LifecycleAction(c *gin.Context) {
	if a.Lifecycle == nil {
		respond.LifecycleError(c, fmt.Errorf("unavailable"))
		return
	}
	var b struct {
		Revision   int64  `json:"revision"`
		RequestKey string `json:"requestKey"`
	}
	if c.ShouldBindJSON(&b) != nil || len(b.RequestKey) < 8 {
		c.JSON(http.StatusBadRequest, gin.H{"error": gin.H{"code": "BAD_REQUEST"}})
		return
	}
	action := c.Param("action")
	id := c.Param("operation")
	var localBase json.RawMessage
	var localBaseErr error
	if action == "continue-with-local-base" {
		current, err := a.Lifecycle.Get(id)
		if err != nil {
			respond.LifecycleError(c, err)
			return
		}
		if current.Revision == b.Revision && canContinueWithLocalBase(&current) {
			ctx, cancel := context.WithTimeout(c.Request.Context(), worktree.DefaultRemoteBudget().LocalOverhead)
			base, err := a.lifecycleLocalBase(ctx, current)
			cancel()
			localBaseErr = err
			if err == nil {
				localBase, localBaseErr = json.Marshal(base)
			}
		}
	}
	o, err := a.Lifecycle.Action(id, b.RequestKey, action, b.Revision, func(o *life.Operation) error {
		if o.Terminal() {
			return life.ErrConflict
		}
		switch action {
		case "continue-without-review":
			if o.Kind != "create" || o.State != "attention" || o.Stage != "review" || o.Intent.Review == nil || o.CancelRequested || o.Has("launch-intent") {
				return life.ErrConflict
			}
			o.Intent.Review = nil
			o.State, o.ErrorCode, o.ErrorDetail = "queued", "", ""
		case "continue-with-local-base":
			if !canContinueWithLocalBase(o) {
				return life.ErrConflict
			}
			if localBaseErr != nil {
				return localBaseErr
			}
			if len(localBase) == 0 {
				return life.ErrConflict
			}
			o.Receipts[workspaceLocalBaseIntent] = localBase
			delete(o.Receipts, workspaceFailureReceipt)
			o.State, o.ErrorCode, o.ErrorDetail = "queued", "", ""
		case "retry":
			if o.State != "attention" || o.ErrorCode == "LIFECYCLE_RESULT_UNKNOWN" {
				return life.ErrConflict
			}
			if o.Kind == "create" && o.Stage == "launch" && o.Has("launch-intent") {
				if !a.canRetryAntigravityLaunch(o) && !a.canRetryCLILaunch(o) {
					return life.ErrConflict
				}
				delete(o.Receipts, "launch-intent")
				delete(o.Receipts, agentstartup.AntigravityAuthorizationReceipt)
			}
			if o.Stage == "workspace" && (o.ErrorCode == life.WorkspaceFetchFailed || o.ErrorCode == worktree.LocalBaseUnavailable ||
				strings.HasPrefix(o.ErrorDetail, "FETCH_FAILED:")) {
				delete(o.Receipts, workspaceFailureReceipt)
				delete(o.Receipts, workspaceLocalBaseIntent)
				o.Receipts[workspaceRefreshIntent] = json.RawMessage(`true`)
			}
			if o.Kind == "close" && o.Intent.Mode == "discard" && o.ErrorCode == "LIFECYCLE_WORKSPACE_CHANGED" && !o.Has("remove") {
				o.Intent.Snapshot = ""
				delete(o.Receipts, "seal")
			}
			o.State, o.ErrorCode, o.ErrorDetail = "queued", "", ""
		case "cancel":
			if o.Kind != "create" {
				return life.ErrConflict
			}
			o.CancelRequested = true
			if o.State == "attention" {
				o.State = "queued"
			}
		case "dismiss":
			if o.State != "attention" {
				return life.ErrConflict
			}
			o.State = "cancelled"
			o.ErrorCode = ""
			o.ErrorDetail = ""
		case "retain":
			if o.Kind != "close" || o.State != "attention" || o.Has("remove") {
				return life.ErrConflict
			}
			o.Intent.Mode = "keep"
			o.State = "queued"
			o.ErrorCode = ""
			o.ErrorDetail = ""
		case "retain-branch":
			if o.Kind != "close" || o.State != "attention" || !o.Has("remove") {
				return life.ErrConflict
			}
			o.Intent.KeepBranch = true
			o.State = "queued"
			o.ErrorCode = ""
			o.ErrorDetail = ""
		default:
			return fmt.Errorf("LIFECYCLE_ACTION_INVALID")
		}
		return nil
	})
	if err != nil {
		respond.LifecycleError(c, err)
		return
	}
	c.JSON(http.StatusAccepted, gin.H{"data": o})
}

func (a *Handler) StartSessionLifecycle(ctx context.Context) func() {
	if a.Lifecycle == nil {
		return func() {}
	}
	if ctx == nil {
		ctx = context.Background()
	}
	a.lifecycleContext = ctx
	worker := &life.Worker{Store: a.Lifecycle, Steps: a.lifecycleSteps}
	return worker.Start(ctx)
}

func lifecycleRuntime(ctx context.Context) runtime.Runtime {
	rt := runtime.New()
	rt.Context = ctx
	return rt
}

func lifecycleFailure(err error) error {
	if err == nil {
		return nil
	}
	code := "LIFECYCLE_STEP_FAILED"
	if strings.HasPrefix(err.Error(), "LIFECYCLE_") {
		code = strings.SplitN(err.Error(), ":", 2)[0]
	}
	return &life.Failure{Code: code, Err: err}
}
