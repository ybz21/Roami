package projects

import (
	"bytes"
	"encoding/json"
	"io"
	"net/http"

	"github.com/gin-gonic/gin"
	"github.com/ybz21/Roami/internal/okr"
)

func decodeStrictJSON(c *gin.Context, limit int64, target any) bool {
	raw, err := io.ReadAll(http.MaxBytesReader(c.Writer, c.Request.Body, limit))
	if err != nil {
		okrError(c, okr.ErrInvalid)
		return false
	}
	decoder := json.NewDecoder(bytes.NewReader(raw))
	decoder.DisallowUnknownFields()
	if decoder.Decode(target) != nil || decoder.Decode(new(any)) != io.EOF {
		okrError(c, okr.ErrInvalid)
		return false
	}
	return true
}

func (a *OKRHandler) ProjectOKRDashboardSpec(c *gin.Context) {
	projectID, ok := a.okrProject(c)
	if !ok {
		return
	}
	view, err := a.ProjectOKR.DashboardView(projectID)
	if err != nil {
		okrError(c, err)
		return
	}
	c.Header("Cache-Control", "no-store")
	c.JSON(http.StatusOK, gin.H{"data": view})
}

func (a *OKRHandler) ProjectOKRDashboardWidgetUpsert(c *gin.Context) {
	projectID, ok := a.okrProject(c)
	if !ok {
		return
	}
	var widget okr.DashboardWidget
	if !decodeStrictJSON(c, 64<<10, &widget) {
		return
	}
	if paramID := c.Param("widgetID"); paramID != "" {
		if widget.ID != "" && widget.ID != paramID {
			okrError(c, okr.ErrInvalid)
			return
		}
		widget.ID = paramID
	}
	result, err := a.ProjectOKR.UpsertDashboardWidget(projectID, widget)
	if err != nil {
		okrError(c, err)
		return
	}
	c.JSON(http.StatusOK, gin.H{"data": result})
}

func (a *OKRHandler) ProjectOKRDashboardWidgetDelete(c *gin.Context) {
	projectID, ok := a.okrProject(c)
	if !ok {
		return
	}
	w, err := a.ProjectOKR.DeleteDashboardWidget(projectID, c.Param("widgetID"))
	if err != nil {
		okrError(c, err)
		return
	}
	c.JSON(http.StatusOK, gin.H{"data": w})
}

func (a *OKRHandler) ProjectOKRDashboardHTMLMetrics(c *gin.Context) {
	projectID, ok := a.okrProject(c)
	if !ok {
		return
	}
	var body struct {
		Add    []string `json:"add"`
		Remove []string `json:"remove"`
	}
	if !decodeStrictJSON(c, 64<<10, &body) {
		return
	}
	w, err := a.ProjectOKR.UpdateHTMLDashboardMetrics(projectID, body.Add, body.Remove)
	if err != nil {
		okrError(c, err)
		return
	}
	c.JSON(http.StatusOK, gin.H{"data": w})
}

func (a *OKRHandler) ProjectOKRMetricUpsert(c *gin.Context) {
	projectID, ok := a.okrProject(c)
	if !ok {
		return
	}
	var req okr.UpsertMetricRequest
	if !decodeStrictJSON(c, 64<<10, &req) {
		return
	}
	if paramID := c.Param("metricID"); paramID != "" {
		if req.ID != "" && req.ID != paramID {
			okrError(c, okr.ErrInvalid)
			return
		}
		req.ID = paramID
	}
	result, err := a.ProjectOKR.UpsertMetric(projectID, req)
	if err != nil {
		okrError(c, err)
		return
	}
	c.JSON(http.StatusOK, gin.H{"data": result})
}

func (a *OKRHandler) ProjectOKRMetricDelete(c *gin.Context) {
	projectID, ok := a.okrProject(c)
	if !ok {
		return
	}
	w, err := a.ProjectOKR.DeleteMetric(projectID, c.Param("metricID"))
	if err != nil {
		okrError(c, err)
		return
	}
	c.JSON(http.StatusOK, gin.H{"data": w})
}

func (a *OKRHandler) ProjectOKRMetricRecordBatch(c *gin.Context) {
	projectID, ok := a.okrProject(c)
	if !ok {
		return
	}
	var body struct {
		Items []struct {
			MetricID string   `json:"metricId"`
			Date     string   `json:"date"`
			Value    *float64 `json:"value"`
			Evidence string   `json:"evidence"`
			Note     string   `json:"note"`
		} `json:"items"`
	}
	if !decodeStrictJSON(c, 512<<10, &body) {
		return
	}
	if len(body.Items) == 0 {
		okrError(c, okr.ErrInvalid)
		return
	}
	items := make([]okr.RecordMetricRequest, 0, len(body.Items))
	for _, item := range body.Items {
		if item.Value == nil {
			okrError(c, okr.ErrInvalid)
			return
		}
		items = append(items, okr.RecordMetricRequest{
			MetricID: item.MetricID,
			Date:     item.Date,
			Value:    *item.Value,
			Evidence: item.Evidence,
			Note:     item.Note,
		})
	}
	result, err := a.ProjectOKR.RecordMetricsBatch(projectID, items)
	if err != nil {
		okrError(c, err)
		return
	}
	c.JSON(http.StatusOK, gin.H{"data": result})
}

func (a *OKRHandler) ProjectOKRValidate(c *gin.Context) {
	projectID, ok := a.okrProject(c)
	if !ok {
		return
	}
	report, err := a.ProjectOKR.Validate(projectID)
	if err != nil {
		okrError(c, err)
		return
	}
	c.Header("Cache-Control", "no-store")
	c.JSON(http.StatusOK, gin.H{"data": report})
}
