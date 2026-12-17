package projects

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"log"
	"net/http"
	"path/filepath"

	"github.com/gin-gonic/gin"
	"github.com/ybz21/Roami/internal/okr"
	"github.com/ybz21/Roami/internal/project"
	"github.com/ybz21/Roami/internal/storage"
)

func OpenProjectOKR(dataDir string, projects *project.Store) *okr.Store {
	if projects == nil {
		return nil
	}
	paths, err := storage.ResolvePaths("", dataDir)
	if err == nil {
		var store *okr.Store
		store, err = okr.Open(paths)
		if err == nil {
			store.SetProjects(func() map[string]string {
				result := map[string]string{}
				for id, entry := range projects.Entries() {
					result[id] = entry.Dir
				}
				return result
			})
			return store
		}
	}
	log.Printf("project OKR storage unavailable: %v", err)
	return nil
}

func okrError(c *gin.Context, err error) {
	var capacity *okr.MemoryCapacityError
	if errors.As(err, &capacity) {
		c.JSON(http.StatusConflict, gin.H{"error": "OKR_MEMORY_CAPACITY", "currentBytes": capacity.CurrentBytes, "requestedBytes": capacity.RequestedBytes, "limitBytes": capacity.LimitBytes})
		return
	}
	status, code := http.StatusInternalServerError, "OKR_STORAGE_FAILED"
	switch {
	case errors.Is(err, okr.ErrInvalid):
		status, code = http.StatusBadRequest, "OKR_INVALID"
	case errors.Is(err, okr.ErrPending):
		status, code = http.StatusConflict, "OKR_FILES_PENDING"
	case errors.Is(err, okr.ErrOperationExpired):
		status, code = http.StatusConflict, "OKR_OPERATION_EXPIRED"
	case errors.Is(err, okr.ErrOperationReconcile):
		status, code = http.StatusConflict, "OKR_OPERATION_RECONCILE"
	case errors.Is(err, okr.ErrConflict):
		status, code = http.StatusConflict, "OKR_CONFLICT"
	case errors.Is(err, okr.ErrNotFound):
		status, code = http.StatusNotFound, "OKR_NOT_FOUND"
	case errors.Is(err, okr.ErrSource), errors.Is(err, context.DeadlineExceeded):
		status, code = http.StatusBadGateway, "OKR_SOURCE_FAILED"
	}
	if status == http.StatusInternalServerError {
		log.Printf("project OKR request: %v", err)
		c.JSON(status, gin.H{"error": code})
		return
	}
	c.JSON(status, gin.H{"error": code, "message": err.Error()})
}

func (a *OKRHandler) okrProject(c *gin.Context) (string, bool) {
	if a.Projects != nil {
		if project, ok := a.Projects.Entry(c.Param("key")); ok {
			if a.ProjectOKR == nil {
				c.JSON(http.StatusServiceUnavailable, gin.H{"error": "OKR_UNAVAILABLE"})
				return "", false
			}
			return project.ID, true
		}
	}
	c.JSON(http.StatusNotFound, gin.H{"error": "PROJECT_NOT_FOUND"})
	return "", false
}

// Reject omitted/null revisions, history replacement, and trailing JSON before any mutation.
func decodeOKR(c *gin.Context, target any) bool {
	b, err := io.ReadAll(http.MaxBytesReader(c.Writer, c.Request.Body, 1<<20))
	var envelope struct {
		Revision *int64 `json:"revision"`
	}
	if err != nil || json.Unmarshal(b, &envelope) != nil || envelope.Revision == nil || *envelope.Revision < 0 {
		okrError(c, okr.ErrInvalid)
		return false
	}
	decoder := json.NewDecoder(bytes.NewReader(b))
	decoder.DisallowUnknownFields()
	if decoder.Decode(target) != nil {
		okrError(c, okr.ErrInvalid)
		return false
	}
	return true
}

func (a *OKRHandler) ProjectOKRGet(c *gin.Context) {
	projectID, ok := a.okrProject(c)
	if !ok {
		return
	}
	w, err := a.ProjectOKR.Get(projectID)
	if err != nil {
		okrError(c, err)
		return
	}
	c.JSON(http.StatusOK, gin.H{"data": w})
}

func (a *OKRHandler) ProjectOKRSwarmRoster(c *gin.Context) {
	projectID, ok := a.okrProject(c)
	if !ok {
		return
	}
	roster, err := a.ProjectOKR.SwarmRoster(projectID)
	if err != nil {
		okrError(c, err)
		return
	}
	c.JSON(http.StatusOK, gin.H{"data": roster})
}

func (a *OKRHandler) ProjectOKROverview(c *gin.Context) {
	if a.ProjectOKR == nil {
		c.JSON(http.StatusServiceUnavailable, gin.H{"error": "OKR_UNAVAILABLE"})
		return
	}
	items, err := a.ProjectOKR.Overviews()
	if err != nil {
		okrError(c, err)
		return
	}
	type itemWithProject struct {
		okr.Overview
		ProjectName string `json:"projectName"`
	}
	visible := make([]itemWithProject, 0, len(items))
	for _, item := range items {
		if a.Projects != nil {
			if project, ok := a.Projects.Entry(item.ProjectID); ok && project.ID == item.ProjectID {
				name := project.DisplayName
				if name == "" {
					name = filepath.Base(project.Dir)
				}
				visible = append(visible, itemWithProject{Overview: item, ProjectName: name})
			}
		}
	}
	c.JSON(http.StatusOK, gin.H{"data": visible})
}

func (a *OKRHandler) ProjectOKRSave(c *gin.Context) {
	projectID, ok := a.okrProject(c)
	if !ok {
		return
	}
	var config okr.Config
	if !decodeOKR(c, &config) {
		return
	}
	w, err := a.ProjectOKR.SaveValidated(projectID, config, func(effective *okr.Config) error {
		return a.validateOKRTeamBinding(c.Request.Context(), projectID, "", effective)
	})
	if err != nil {
		okrError(c, err)
		return
	}
	c.JSON(http.StatusOK, gin.H{"data": w})
}

func (a *OKRHandler) ProjectOKRObserve(c *gin.Context) {
	projectID, ok := a.okrProject(c)
	if !ok {
		return
	}
	var b struct {
		OperationKey *string             `json:"operationKey,omitempty"`
		Batch        *okr.ConnectorBatch `json:"batch"`
		Revision     int64               `json:"revision"`
		MetricID     string              `json:"metricId"`
		Date         string              `json:"date"`
		Value        *float64            `json:"value"`
		Note         string              `json:"note"`
	}
	if !decodeOKR(c, &b) {
		return
	}
	if b.Batch != nil {
		if b.OperationKey != nil || b.MetricID != "" || b.Date != "" || b.Value != nil || b.Note != "" {
			okrError(c, okr.ErrInvalid)
			return
		}
		w, err := a.ProjectOKR.RecordConnectorBatch(projectID, b.Revision, *b.Batch)
		if err != nil {
			okrError(c, err)
			return
		}
		c.JSON(http.StatusOK, gin.H{"data": w})
		return
	}
	if b.Value == nil {
		okrError(c, okr.ErrInvalid)
		return
	}
	var w *okr.Workspace
	var err error
	if b.OperationKey != nil {
		w, err = a.ProjectOKR.ObserveOnce(projectID, *b.OperationKey, b.Revision, b.MetricID, b.Date, *b.Value, b.Note)
	} else {
		w, err = a.ProjectOKR.Observe(projectID, b.Revision, b.MetricID, b.Date, *b.Value, b.Note)
	}
	if err != nil {
		okrError(c, err)
		return
	}
	c.JSON(http.StatusOK, gin.H{"data": w})
}

func (a *OKRHandler) ProjectOKRMetricRecord(c *gin.Context) {
	projectID, ok := a.okrProject(c)
	if !ok {
		return
	}
	raw, err := io.ReadAll(http.MaxBytesReader(c.Writer, c.Request.Body, 64<<10))
	if err != nil {
		okrError(c, okr.ErrInvalid)
		return
	}
	var body struct {
		MetricID string   `json:"metricId"`
		Date     string   `json:"date"`
		Value    *float64 `json:"value"`
		Evidence string   `json:"evidence"`
		Note     string   `json:"note"`
	}
	decoder := json.NewDecoder(bytes.NewReader(raw))
	decoder.DisallowUnknownFields()
	if decoder.Decode(&body) != nil || decoder.Decode(new(any)) != io.EOF || body.Value == nil {
		okrError(c, okr.ErrInvalid)
		return
	}
	result, err := a.ProjectOKR.RecordMetric(projectID, okr.RecordMetricRequest{
		MetricID: body.MetricID,
		Date:     body.Date,
		Value:    *body.Value,
		Evidence: body.Evidence,
		Note:     body.Note,
	})
	if err != nil {
		okrError(c, err)
		return
	}
	c.JSON(http.StatusOK, gin.H{"data": result})
}

func (a *OKRHandler) ProjectOKRCollect(c *gin.Context) {
	projectID, ok := a.okrProject(c)
	if !ok {
		return
	}
	var b struct {
		Revision int64 `json:"revision"`
	}
	if !decodeOKR(c, &b) {
		return
	}
	w, err := a.ProjectOKR.Collect(c.Request.Context(), a.GitHub, projectID, b.Revision, false)
	if err != nil {
		okrError(c, err)
		return
	}
	c.JSON(http.StatusOK, gin.H{"data": w})
}

func (a *OKRHandler) ProjectOKRReview(c *gin.Context) {
	projectID, ok := a.okrProject(c)
	if !ok {
		return
	}
	var b struct {
		OperationKey *string `json:"operationKey,omitempty"`
		Revision     int64   `json:"revision"`
		Summary      string  `json:"summary"`
		Actions      string  `json:"actions"`
	}
	if !decodeOKR(c, &b) {
		return
	}
	var w *okr.Workspace
	var err error
	if b.OperationKey != nil {
		w, err = a.ProjectOKR.ReviewOnce(projectID, *b.OperationKey, b.Revision, b.Summary, b.Actions)
	} else {
		w, err = a.ProjectOKR.Review(projectID, b.Revision, b.Summary, b.Actions)
	}
	if err != nil {
		okrError(c, err)
		return
	}
	c.JSON(http.StatusOK, gin.H{"data": w})
}

func (a *OKRHandler) ProjectOKREvidence(c *gin.Context) {
	projectID, ok := a.okrProject(c)
	if !ok {
		return
	}
	w, err := a.ProjectOKR.Evidence(projectID, c.Param("reviewID"))
	if err != nil {
		okrError(c, err)
		return
	}
	c.JSON(http.StatusOK, gin.H{"data": w})
}

func (a *OKRHandler) ProjectOKRCollector(ctx context.Context) {
	if a.ProjectOKR == nil || a.Projects == nil {
		return
	}
	a.ProjectOKR.RunCollector(ctx, a.GitHub, func(projectID string) bool {
		entry, ok := a.Projects.Entry(projectID)
		return ok && entry.ID == projectID
	})
}

func (a *OKRHandler) ProjectOKRSync(c *gin.Context) {
	projectID, ok := a.okrProject(c)
	if !ok {
		return
	}
	var body struct {
		Revision       int64  `json:"revision"`
		ConversationID string `json:"conversationId,omitempty"`
	}
	if !decodeOKR(c, &body) {
		return
	}
	// Validate the stable managed swarm reference before confirming edited definitions.
	w, err := a.ProjectOKR.SyncValidated(projectID, body.Revision, func(config *okr.Config) error {
		return a.validateOKRTeamBinding(c.Request.Context(), projectID, body.ConversationID, config)
	})
	if err != nil {
		okrError(c, err)
		return
	}
	c.JSON(http.StatusOK, gin.H{"data": w})
}

func (a *OKRHandler) ProjectOKRMemory(c *gin.Context) {
	projectID, ok := a.okrProject(c)
	if !ok {
		return
	}
	var body struct {
		OperationKey   *string          `json:"operationKey,omitempty"`
		Content        *string          `json:"content"`
		ExpectedSha256 string           `json:"expectedSha256"`
		Revision       *int64           `json:"revision,omitempty"`
		Mode           string           `json:"mode,omitempty"`
		Edits          []okr.MemoryEdit `json:"edits,omitempty"`
	}
	raw, err := io.ReadAll(http.MaxBytesReader(c.Writer, c.Request.Body, 1<<20))
	if err != nil || !validMemoryJSONUnicode(raw) {
		okrError(c, okr.ErrInvalid)
		return
	}
	decoder := json.NewDecoder(bytes.NewReader(raw))
	decoder.DisallowUnknownFields()
	if decoder.Decode(&body) != nil || decoder.Decode(new(any)) != io.EOF {
		okrError(c, okr.ErrInvalid)
		return
	}
	var w *okr.Workspace
	var revision []int64
	if body.Revision != nil {
		if *body.Revision < 0 {
			okrError(c, okr.ErrInvalid)
			return
		}
		revision = []int64{*body.Revision}
	}
	switch body.Mode {
	case "", "replace":
		if body.OperationKey != nil || body.Content == nil || body.Edits != nil {
			err = okr.ErrInvalid
		} else {
			w, err = a.ProjectOKR.WriteMemory(projectID, *body.Content, body.ExpectedSha256, revision...)
		}
	case "append":
		if body.Content == nil || body.Edits != nil {
			err = okr.ErrInvalid
		} else if body.OperationKey != nil {
			w, err = a.ProjectOKR.AppendMemoryOnce(projectID, *body.OperationKey, *body.Content, body.ExpectedSha256, revision...)
		} else {
			w, err = a.ProjectOKR.AppendMemory(projectID, *body.Content, body.ExpectedSha256, revision...)
		}
	case "edit":
		if body.OperationKey == nil || body.Content != nil || body.Edits == nil {
			err = okr.ErrInvalid
		} else {
			w, err = a.ProjectOKR.EditMemoryOnce(projectID, *body.OperationKey, body.ExpectedSha256, body.Edits, revision...)
		}
	default:
		err = okr.ErrInvalid
	}
	if err != nil {
		okrError(c, err)
		return
	}
	if body.Mode == "edit" {
		c.JSON(http.StatusOK, gin.H{"data": gin.H{"projectId": projectID, "projectFiles": gin.H{
			"memoryEditsSupported": true,
			"teamMemorySha256":     w.ProjectFiles.TeamMemorySha256,
			"operationReceipt":     w.ProjectFiles.OperationReceipt,
		}}})
		return
	}
	c.JSON(http.StatusOK, gin.H{"data": w})
}
