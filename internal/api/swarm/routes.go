// Package swarmapi exposes HTTP REST and SSE endpoints for the Go-native Swarm v2 service.
package swarmapi

import (
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/gin-gonic/gin"
	"github.com/ybz21/Roami/internal/swarm"
)

const (
	// HeaderSwarmMember identifies a Swarm member session calling over the local Unix socket.
	HeaderSwarmMember = "X-Roami-Swarm-Member"
	// HeaderSwarmID optionally pins the caller's Swarm ID for cross-Swarm isolation checks.
	HeaderSwarmID = "X-Roami-Swarm-Id"

	defaultPageLimit = 50
	maxPageLimit     = 500
)

// Options customizes route behavior (primarily for testing SSE heartbeats).
type Options struct {
	HeartbeatInterval time.Duration
}

// Mount attaches /v2/swarms/* routes to an existing authenticated /api RouterGroup.
func Mount(g *gin.RouterGroup, svc *swarm.Service) {
	MountWithOptions(g, svc, Options{})
}

// MountWithOptions attaches /v2/swarms/* routes with custom SSE options.
func MountWithOptions(g *gin.RouterGroup, svc *swarm.Service, opts Options) {
	h := newHandler(svc, opts)
	h.mount(g.Group("/v2/swarms"), false)
}

// MountLocal attaches /api/v2/swarms/* to a local-only Unix socket Gin engine.
// Member sessions (requests carrying X-Roami-Swarm-Member) are blocked from listing
// other Swarms via GET /api/v2/swarms, while external local CLI calls remain allowed.
func MountLocal(r *gin.Engine, svc *swarm.Service) {
	MountLocalWithOptions(r, svc, Options{})
}

// MountLocalWithOptions attaches local Unix socket routes with custom SSE options.
func MountLocalWithOptions(r *gin.Engine, svc *swarm.Service, opts Options) {
	h := newHandler(svc, opts)
	apiGroup := r.Group("/api")
	apiGroup.Use(func(c *gin.Context) { c.Header("Cache-Control", "no-store") })
	h.mount(apiGroup.Group("/v2/swarms"), true)
}

type handler struct {
	svc       *swarm.Service
	heartbeat time.Duration
}

func newHandler(svc *swarm.Service, opts Options) *handler {
	hb := opts.HeartbeatInterval
	if hb <= 0 {
		hb = defaultSSEHeartbeat
	}
	return &handler{svc: svc, heartbeat: hb}
}

func (h *handler) mount(g *gin.RouterGroup, localMode bool) {
	g.Use(func(c *gin.Context) {
		if h.svc == nil {
			writeError(c, http.StatusServiceUnavailable, "SWARM_UNAVAILABLE", "Swarm service is unavailable")
			c.Abort()
			return
		}
		if hdrSwarmID := strings.TrimSpace(c.GetHeader(HeaderSwarmID)); hdrSwarmID != "" {
			if paramID := strings.TrimSpace(c.Param("id")); paramID != "" && hdrSwarmID != paramID {
				writeError(c, http.StatusForbidden, swarm.ErrScopeMismatch.Error(), "swarm scope mismatch")
				c.Abort()
				return
			}
		}
		if localMode && c.Request.Method == http.MethodGet &&
			strings.TrimSuffix(c.Request.URL.Path, "/") == "/api/v2/swarms" &&
			strings.TrimSpace(c.GetHeader(HeaderSwarmMember)) != "" {
			writeError(c, http.StatusForbidden, swarm.ErrScopeMismatch.Error(), "listing swarms is not permitted for member sessions")
			c.Abort()
			return
		}
		c.Next()
	})

	g.GET("", h.listSwarms)
	g.POST("", h.createSwarm)
	g.GET("/:id", h.getSwarm)
	g.PATCH("/:id", h.updateSwarm)
	g.DELETE("/:id", h.deleteSwarm)

	g.GET("/:id/members", h.listMembers)
	g.POST("/:id/members", h.addMember)
	g.GET("/:id/members/:mid", h.getMember)
	g.PATCH("/:id/members/:mid", h.updateMember)
	g.DELETE("/:id/members/:mid", h.retireMember)
	g.POST("/:id/members/:mid/session", h.controlMemberSession)
	g.GET("/:id/members/:mid/inbox", h.pullInbox)

	g.GET("/:id/tasks", h.listTasks)
	g.POST("/:id/tasks", h.createTask)
	g.PATCH("/:id/tasks/:tid", h.updateTask)

	g.GET("/:id/messages", h.listMessages)
	g.POST("/:id/messages", h.sendMessage)

	g.GET("/:id/artifacts", h.listArtifacts)
	g.POST("/:id/artifacts", h.submitArtifact)

	g.GET("/:id/crons", h.listCrons)
	g.POST("/:id/crons", h.addCron)
	g.DELETE("/:id/crons/:cid", h.deleteCron)

	g.GET("/:id/events", h.streamEvents)
}

func (h *handler) listSwarms(c *gin.Context) {
	includeArchived, err := parseOptionalBool(c.Query("includeArchived"), false)
	if err != nil {
		writeServiceError(c, err)
		return
	}
	list, err := h.svc.ListSwarms(c.Request.Context(), swarm.SwarmFilter{
		ProjectID:       strings.TrimSpace(c.Query("projectId")),
		IncludeArchived: includeArchived,
	})
	if err != nil {
		writeServiceError(c, err)
		return
	}
	if list == nil {
		list = []swarm.SwarmSummary{}
	}
	writeData(c, http.StatusOK, list)
}

func (h *handler) createSwarm(c *gin.Context) {
	var req swarm.CreateSwarmRequest
	if !decodeJSON(c, &req) {
		return
	}
	snap, err := h.svc.CreateSwarm(c.Request.Context(), req)
	if err != nil {
		writeServiceError(c, err)
		return
	}
	writeData(c, http.StatusCreated, snap)
}

func (h *handler) getSwarm(c *gin.Context) {
	snap, err := h.svc.GetSwarmSnapshot(c.Request.Context(), c.Param("id"))
	if err != nil {
		writeServiceError(c, err)
		return
	}
	writeData(c, http.StatusOK, snap)
}

func (h *handler) updateSwarm(c *gin.Context) {
	var patch swarm.SwarmPatch
	if !decodeJSON(c, &patch) {
		return
	}
	updated, err := h.svc.UpdateSwarm(c.Request.Context(), c.Param("id"), patch)
	if err != nil {
		writeServiceError(c, err)
		return
	}
	writeData(c, http.StatusOK, updated)
}

func (h *handler) deleteSwarm(c *gin.Context) {
	id := c.Param("id")
	if err := h.svc.DeleteSwarm(c.Request.Context(), id); err != nil {
		writeServiceError(c, err)
		return
	}
	writeData(c, http.StatusOK, gin.H{"id": id, "deleted": true})
}

func (h *handler) listMembers(c *gin.Context) {
	includeRetired, err := parseOptionalBool(c.Query("includeRetired"), false)
	if err != nil {
		writeServiceError(c, err)
		return
	}
	members, err := h.svc.ListMembers(c.Request.Context(), c.Param("id"), includeRetired)
	if err != nil {
		writeServiceError(c, err)
		return
	}
	if members == nil {
		members = []swarm.MemberView{}
	}
	writeData(c, http.StatusOK, members)
}

func (h *handler) addMember(c *gin.Context) {
	var req swarm.AddMemberRequest
	if !decodeJSON(c, &req) {
		return
	}
	view, err := h.svc.AddMember(c.Request.Context(), c.Param("id"), req)
	if err != nil {
		writeServiceError(c, err)
		return
	}
	writeData(c, http.StatusCreated, view)
}

func (h *handler) getMember(c *gin.Context) {
	view, err := h.svc.GetMember(c.Request.Context(), c.Param("id"), c.Param("mid"))
	if err != nil {
		writeServiceError(c, err)
		return
	}
	writeData(c, http.StatusOK, view)
}

func (h *handler) updateMember(c *gin.Context) {
	var req swarm.UpdateMemberRequest
	if !decodeJSON(c, &req) {
		return
	}
	view, err := h.svc.UpdateMember(c.Request.Context(), c.Param("id"), c.Param("mid"), req)
	if err != nil {
		writeServiceError(c, err)
		return
	}
	writeData(c, http.StatusOK, view)
}

func (h *handler) retireMember(c *gin.Context) {
	view, err := h.svc.RetireMember(c.Request.Context(), c.Param("id"), c.Param("mid"))
	if err != nil {
		writeServiceError(c, err)
		return
	}
	writeData(c, http.StatusOK, view)
}

func (h *handler) controlMemberSession(c *gin.Context) {
	var body struct {
		Action string `json:"action"`
	}
	if !decodeJSON(c, &body) {
		return
	}
	view, err := h.svc.ControlMemberSession(c.Request.Context(), c.Param("id"), c.Param("mid"), body.Action)
	if err != nil {
		writeServiceError(c, err)
		return
	}
	writeData(c, http.StatusOK, view)
}

func (h *handler) listTasks(c *gin.Context) {
	needHumanOnly, err := parseOptionalBool(c.Query("needHuman"), false)
	if err != nil {
		writeServiceError(c, err)
		return
	}
	statuses, err := parseTaskStatuses(c.Query("status"))
	if err != nil {
		writeServiceError(c, err)
		return
	}
	tasks, err := h.svc.ListTasks(c.Request.Context(), c.Param("id"), swarm.TaskFilter{
		AssigneeMemberID: strings.TrimSpace(c.Query("assignee")),
		Statuses:         statuses,
		NeedHumanOnly:    needHumanOnly,
	})
	if err != nil {
		writeServiceError(c, err)
		return
	}
	if tasks == nil {
		tasks = []swarm.Task{}
	}
	writeData(c, http.StatusOK, tasks)
}

func (h *handler) createTask(c *gin.Context) {
	var req swarm.CreateTaskRequest
	if !decodeJSON(c, &req) {
		return
	}
	if strings.TrimSpace(req.CreatedBy) == "" {
		if hdr := strings.TrimSpace(c.GetHeader(HeaderSwarmMember)); hdr != "" {
			req.CreatedBy = hdr
		}
	}
	task, err := h.svc.CreateTask(c.Request.Context(), c.Param("id"), req)
	if err != nil {
		writeServiceError(c, err)
		return
	}
	writeData(c, http.StatusCreated, task)
}

func (h *handler) updateTask(c *gin.Context) {
	var req swarm.UpdateTaskRequest
	if !decodeJSON(c, &req) {
		return
	}
	task, err := h.svc.UpdateTask(c.Request.Context(), c.Param("id"), c.Param("tid"), req)
	if err != nil {
		writeServiceError(c, err)
		return
	}
	writeData(c, http.StatusOK, task)
}

func (h *handler) listMessages(c *gin.Context) {
	afterID, err := parseOptionalInt64(c.Query("after"))
	if err != nil {
		writeServiceError(c, err)
		return
	}
	beforeID, err := parseOptionalInt64(c.Query("before"))
	if err != nil {
		writeServiceError(c, err)
		return
	}
	limit, err := parseOptionalLimit(c.Query("limit"), defaultPageLimit)
	if err != nil {
		writeServiceError(c, err)
		return
	}
	recipient := strings.TrimSpace(c.Query("recipient"))
	swarmID := c.Param("id")

	// Request limit+1 rows to compute hasMore accurately without a separate count query.
	msgs, err := h.svc.ListMessages(c.Request.Context(), swarmID, swarm.ListMessagesRequest{
		RecipientMemberID: recipient,
		AfterID:           afterID,
		BeforeID:          beforeID,
		Limit:             limit + 1,
	})
	if err != nil {
		writeServiceError(c, err)
		return
	}
	hasMore := len(msgs) > limit
	if hasMore {
		if afterID > 0 {
			msgs = msgs[:limit]
		} else {
			msgs = msgs[len(msgs)-limit:]
		}
	}
	if msgs == nil {
		msgs = []swarm.Message{}
	}

	payload := gin.H{
		"messages": msgs,
		"hasMore":  hasMore,
	}
	if recipient != "" {
		if member, mErr := h.svc.GetMember(c.Request.Context(), swarmID, recipient); mErr == nil {
			payload["unreadCount"] = member.UnreadCount
		}
	}
	writeData(c, http.StatusOK, payload)
}

func (h *handler) sendMessage(c *gin.Context) {
	var req swarm.SendMessageRequest
	if !decodeJSON(c, &req) {
		return
	}
	if strings.TrimSpace(req.AuthorMemberID) == "" && req.AuthorKind != swarm.AuthorHuman && req.AuthorKind != swarm.AuthorSystem {
		if hdr := strings.TrimSpace(c.GetHeader(HeaderSwarmMember)); hdr != "" {
			req.AuthorMemberID = hdr
		}
	}
	msg, err := h.svc.SendMessage(c.Request.Context(), c.Param("id"), req)
	if err != nil {
		writeServiceError(c, err)
		return
	}
	writeData(c, http.StatusCreated, msg)
}

func (h *handler) pullInbox(c *gin.Context) {
	unreadOnly, err := parseOptionalBool(c.Query("unreadOnly"), true)
	if err != nil {
		writeServiceError(c, err)
		return
	}
	markRead, err := parseOptionalBool(c.Query("markRead"), true)
	if err != nil {
		writeServiceError(c, err)
		return
	}
	msgs, err := h.svc.PullInbox(c.Request.Context(), c.Param("id"), c.Param("mid"), unreadOnly, markRead)
	if err != nil {
		writeServiceError(c, err)
		return
	}
	if msgs == nil {
		msgs = []swarm.Message{}
	}
	writeData(c, http.StatusOK, msgs)
}

func (h *handler) listArtifacts(c *gin.Context) {
	limit, err := parseOptionalLimit(c.Query("limit"), defaultPageLimit)
	if err != nil {
		writeServiceError(c, err)
		return
	}
	artifacts, err := h.svc.ListArtifacts(c.Request.Context(), c.Param("id"), strings.TrimSpace(c.Query("taskId")), limit)
	if err != nil {
		writeServiceError(c, err)
		return
	}
	if artifacts == nil {
		artifacts = []swarm.Artifact{}
	}
	writeData(c, http.StatusOK, artifacts)
}

func (h *handler) submitArtifact(c *gin.Context) {
	var req swarm.SubmitArtifactRequest
	if !decodeJSON(c, &req) {
		return
	}
	if strings.TrimSpace(req.MemberID) == "" {
		if hdr := strings.TrimSpace(c.GetHeader(HeaderSwarmMember)); hdr != "" {
			req.MemberID = hdr
		}
	}
	artifact, err := h.svc.SubmitArtifact(c.Request.Context(), c.Param("id"), req)
	if err != nil {
		writeServiceError(c, err)
		return
	}
	writeData(c, http.StatusCreated, artifact)
}

func (h *handler) listCrons(c *gin.Context) {
	enabledOnly, err := parseOptionalBool(c.Query("enabledOnly"), false)
	if err != nil {
		writeServiceError(c, err)
		return
	}
	crons, err := h.svc.ListCrons(c.Request.Context(), c.Param("id"), enabledOnly)
	if err != nil {
		writeServiceError(c, err)
		return
	}
	if crons == nil {
		crons = []swarm.CronJob{}
	}
	writeData(c, http.StatusOK, crons)
}

func (h *handler) addCron(c *gin.Context) {
	var req swarm.AddCronRequest
	if !decodeJSON(c, &req) {
		return
	}
	if strings.TrimSpace(req.CreatedBy) == "" {
		if hdr := strings.TrimSpace(c.GetHeader(HeaderSwarmMember)); hdr != "" {
			req.CreatedBy = hdr
		}
	}
	job, err := h.svc.AddCron(c.Request.Context(), c.Param("id"), req)
	if err != nil {
		writeServiceError(c, err)
		return
	}
	writeData(c, http.StatusCreated, job)
}

func (h *handler) deleteCron(c *gin.Context) {
	cid := c.Param("cid")
	if err := h.svc.DeleteCron(c.Request.Context(), c.Param("id"), cid); err != nil {
		writeServiceError(c, err)
		return
	}
	writeData(c, http.StatusOK, gin.H{"id": cid, "deleted": true})
}

func decodeJSON(c *gin.Context, dst any) bool {
	if c.Request.Body == nil {
		writeError(c, http.StatusBadRequest, swarm.ErrInvalid.Error(), "request body is required")
		return false
	}
	dec := json.NewDecoder(io.LimitReader(c.Request.Body, 4<<20))
	if err := dec.Decode(dst); err != nil {
		writeError(c, http.StatusBadRequest, swarm.ErrInvalid.Error(), "invalid JSON body: "+err.Error())
		return false
	}
	return true
}

func parseOptionalBool(raw string, defaultVal bool) (bool, error) {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return defaultVal, nil
	}
	val, err := strconv.ParseBool(raw)
	if err != nil {
		return false, errors.Join(swarm.ErrInvalid, err)
	}
	return val, nil
}

func parseOptionalInt64(raw string) (int64, error) {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return 0, nil
	}
	val, err := strconv.ParseInt(raw, 10, 64)
	if err != nil || val < 0 {
		return 0, swarm.ErrInvalid
	}
	return val, nil
}

func parseOptionalLimit(raw string, defaultVal int) (int, error) {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return defaultVal, nil
	}
	val, err := strconv.Atoi(raw)
	if err != nil || val <= 0 {
		return 0, swarm.ErrInvalid
	}
	if val > maxPageLimit {
		val = maxPageLimit
	}
	return val, nil
}

func parseTaskStatuses(raw string) ([]swarm.TaskStatus, error) {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return nil, nil
	}
	parts := strings.Split(raw, ",")
	out := make([]swarm.TaskStatus, 0, len(parts))
	for _, p := range parts {
		s := swarm.TaskStatus(strings.ToLower(strings.TrimSpace(p)))
		switch s {
		case "":
			continue
		case swarm.TaskTodo, swarm.TaskDoing, swarm.TaskDone, swarm.TaskBlocked:
			out = append(out, s)
		default:
			return nil, swarm.ErrInvalid
		}
	}
	return out, nil
}

func writeData(c *gin.Context, status int, data any) {
	c.JSON(status, gin.H{"data": data})
}

func writeError(c *gin.Context, status int, code, message string) {
	c.JSON(status, gin.H{
		"error": gin.H{
			"code":    code,
			"message": message,
		},
	})
}

func writeServiceError(c *gin.Context, err error) {
	status, code := mapServiceError(err)
	if status >= http.StatusInternalServerError {
		_ = c.Error(err)
	}
	writeError(c, status, code, err.Error())
}

func mapServiceError(err error) (int, string) {
	switch {
	case errors.Is(err, swarm.ErrInvalid):
		return http.StatusBadRequest, swarm.ErrInvalid.Error()
	case errors.Is(err, swarm.ErrScopeMismatch):
		return http.StatusForbidden, swarm.ErrScopeMismatch.Error()
	case errors.Is(err, swarm.ErrNotFound):
		return http.StatusNotFound, swarm.ErrNotFound.Error()
	case errors.Is(err, swarm.ErrMemberMissing):
		return http.StatusNotFound, swarm.ErrMemberMissing.Error()
	case errors.Is(err, swarm.ErrTaskMissing):
		return http.StatusNotFound, swarm.ErrTaskMissing.Error()
	case errors.Is(err, swarm.ErrCronMissing):
		return http.StatusNotFound, swarm.ErrCronMissing.Error()
	case errors.Is(err, swarm.ErrConflict):
		return http.StatusConflict, swarm.ErrConflict.Error()
	case errors.Is(err, swarm.ErrLaunchFailed):
		return http.StatusInternalServerError, swarm.ErrLaunchFailed.Error()
	default:
		return http.StatusInternalServerError, "SWARM_INTERNAL_ERROR"
	}
}
