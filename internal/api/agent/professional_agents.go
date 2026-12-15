package agent

import (
	"context"
	"errors"
	"net/http"
	"sync"
	"time"

	"github.com/gin-gonic/gin"
	"github.com/ybz21/Roami/internal/agent"
	agentinventory "github.com/ybz21/Roami/internal/agent/inventory"
	agentproviders "github.com/ybz21/Roami/internal/agent/providers"
)

// A claude-code platform tarball is ~94 MB; on slow mirrors 5 minutes never finishes.
const professionalMaintenanceTimeout = 15 * time.Minute

// agentMaintenanceResponse maps maintenance codes to HTTP status and passes the
// captured npm line through so the UI can say why an install or upgrade failed.
func agentMaintenanceResponse(err error) (int, gin.H) {
	code, detail := "AGENT_OPERATION_FAILED", ""
	var maint *agentinventory.MaintenanceError
	if errors.As(err, &maint) {
		code, detail = maint.Code, maint.Detail
	} else if err != nil {
		code = err.Error()
	}
	status := http.StatusInternalServerError
	switch code {
	case "INVALID_AGENT_KIND":
		status = http.StatusBadRequest
	case "AGENT_NOT_INSTALLED", "AGENT_UPGRADE_UNSUPPORTED", "AGENT_MAINTENANCE_BUSY":
		status = http.StatusConflict
	case "AGENT_INSTALL_TIMEOUT", "AGENT_UPGRADE_TIMEOUT":
		status = http.StatusGatewayTimeout
	}
	body := gin.H{"code": code}
	if detail != "" {
		body["message"] = detail
	}
	return status, gin.H{"error": body}
}

func (a *Handler) ProfessionalAgents(c *gin.Context) {
	rows := agentinventory.DiscoverProfessionalAgents(c.Request.Context())
	a.annotateProfessionalQuotas(c.Request.Context(), rows, true)
	a.annotateAgentVerification(c.Request.Context(), rows)
	c.JSON(http.StatusOK, gin.H{"agents": rows})
}

func (a *Handler) annotateProfessionalQuotas(ctx context.Context, rows []agentinventory.ProfessionalAgent, fast bool) {
	var kinds []string
	for _, row := range rows {
		if row.Models {
			kinds = append(kinds, row.Kind)
		}
	}
	var connections map[string]agentproviders.QuotaObservation
	if a.AgentProviders != nil {
		connections = a.AgentProviders.QuotaConnections(ctx, kinds)
	}
	var pending sync.WaitGroup
	for i := range rows {
		row := &rows[i]
		row.Settings = agentproviders.HasNativeSettings(row.Kind)
		observation := connections[row.Kind]
		row.ModelPreset = observation.Preset
		if !row.Installed {
			continue
		}
		pending.Add(1)
		go func() {
			defer pending.Done()
			if fast {
				row.Quota = agentinventory.ReadQuotaFast(ctx, *row, observation.Connection)
			} else {
				row.Quota = agentinventory.ReadQuota(ctx, *row, observation.Connection)
			}
			switch row.Quota.Reason {
			case "login_required":
				row.Authentication = "required"
			case "login_expired":
				row.Authentication = "expired"
			}
		}()
	}
	pending.Wait()
}

func (a *Handler) InstallProfessionalAgent(c *gin.Context) {
	kind := c.Param("kind")
	registered := agent.Get(kind)
	if registered == nil || !agent.Describe(registered).CanInstall {
		c.JSON(http.StatusBadRequest, gin.H{"error": gin.H{"code": "INVALID_AGENT_KIND"}})
		return
	}
	ctx, cancel := context.WithTimeout(c.Request.Context(), professionalMaintenanceTimeout)
	defer cancel()
	if err := agentinventory.InstallProfessionalAgent(ctx, registered.Kind()); err != nil {
		status, body := agentMaintenanceResponse(err)
		c.JSON(status, body)
		return
	}
	c.JSON(http.StatusOK, gin.H{"installed": true})
}

func (a *Handler) CheckProfessionalAgent(c *gin.Context) {
	row, err := agentinventory.CheckProfessionalAgent(c.Request.Context(), c.Param("kind"))
	if err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": gin.H{"code": "INVALID_AGENT_KIND"}})
		return
	}
	rows := []agentinventory.ProfessionalAgent{row}
	a.annotateProfessionalQuotas(c.Request.Context(), rows, false)
	a.annotateAgentVerification(c.Request.Context(), rows)
	c.JSON(http.StatusOK, gin.H{"agent": rows[0]})
}

func (a *Handler) UpgradeProfessionalAgent(c *gin.Context) {
	ctx, cancel := context.WithTimeout(c.Request.Context(), professionalMaintenanceTimeout)
	defer cancel()
	row, err := agentinventory.UpgradeProfessionalAgent(ctx, c.Param("kind"))
	if err != nil {
		status, body := agentMaintenanceResponse(err)
		c.JSON(status, body)
		return
	}
	rows := []agentinventory.ProfessionalAgent{row}
	a.annotateProfessionalQuotas(c.Request.Context(), rows, false)
	a.annotateAgentVerification(c.Request.Context(), rows)
	c.JSON(http.StatusOK, gin.H{"agent": rows[0]})
}

// AgentRegistry is metadata only: no provider, version or quota probes.
func (a *Handler) AgentRegistry(c *gin.Context) {
	c.JSON(http.StatusOK, gin.H{"agents": agent.Descriptors()})
}

func (a *Handler) AgentSettings(c *gin.Context) {
	if c.Param("kind") != "antigravity" {
		c.JSON(http.StatusBadRequest, gin.H{"error": gin.H{"code": "INVALID_AGENT_KIND"}})
		return
	}
	mode, explicit, err := agent.ReadAntigravityAltScreenMode()
	if err != nil {
		c.JSON(http.StatusInternalServerError, gin.H{"error": gin.H{"code": "AGENT_SETTINGS_READ_FAILED"}})
		return
	}
	if !explicit {
		mode = agent.AntigravityAltScreenAlways
	}
	c.JSON(http.StatusOK, gin.H{"altScreenMode": mode, "explicit": explicit})
}

func (a *Handler) SaveAgentSettings(c *gin.Context) {
	if c.Param("kind") != "antigravity" {
		c.JSON(http.StatusBadRequest, gin.H{"error": gin.H{"code": "INVALID_AGENT_KIND"}})
		return
	}
	var req struct {
		AltScreenMode string `json:"altScreenMode"`
	}
	if err := c.ShouldBindJSON(&req); err != nil || !agent.ValidAntigravityAltScreenMode(req.AltScreenMode) {
		c.JSON(http.StatusBadRequest, gin.H{"error": gin.H{"code": "INVALID_AGENT_SETTINGS"}})
		return
	}
	if err := agent.WriteAntigravityAltScreenMode(req.AltScreenMode); err != nil {
		c.JSON(http.StatusInternalServerError, gin.H{"error": gin.H{"code": "AGENT_SETTINGS_WRITE_FAILED"}})
		return
	}
	c.JSON(http.StatusOK, gin.H{"altScreenMode": req.AltScreenMode, "explicit": true})
}
