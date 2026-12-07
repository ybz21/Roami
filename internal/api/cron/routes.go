package cronapi

import (
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"strconv"

	"github.com/gin-gonic/gin"
	"github.com/ybz21/Roami/internal/cron"
)

func Mount(api *gin.RouterGroup, service *cron.Service) {
	g := api.Group("/cron")
	if service == nil {
		g.Use(func(c *gin.Context) {
			c.AbortWithStatusJSON(http.StatusServiceUnavailable, gin.H{"code": "CRON_UNAVAILABLE", "error": "Scheduled tasks are unavailable"})
		})
	}
	g.GET("/status", func(c *gin.Context) {
		data, err := service.Status()
		respond(c, data, err)
	})
	g.GET("/jobs", func(c *gin.Context) {
		jobs, err := service.List()
		respond(c, gin.H{"jobs": jobs, "count": len(jobs)}, err)
	})
	g.POST("/jobs", writeJob(service, cron.Create))
	g.PUT("/jobs/:name", writeJob(service, cron.Update))
	g.DELETE("/jobs/:name", func(c *gin.Context) {
		name := c.Param("name")
		respond(c, gin.H{"removed": name}, service.Remove(name))
	})
	g.POST("/jobs/:name/enable", toggle(service, true))
	g.POST("/jobs/:name/disable", toggle(service, false))
	g.POST("/jobs/:name/run", func(c *gin.Context) {
		run, err := service.RunNow(c.Request.Context(), c.Param("name"))
		respond(c, run, err)
	})
	g.GET("/jobs/:name/runs", func(c *gin.Context) {
		limit, err := strconv.Atoi(c.DefaultQuery("limit", "20"))
		if err != nil || limit <= 0 {
			respond(c, nil, cron.ErrInvalid)
			return
		}
		name := c.Param("name")
		if _, err := service.Get(name); err != nil {
			respond(c, nil, err)
			return
		}
		runs, err := service.Runs(name, limit)
		respond(c, gin.H{"runs": runs, "count": len(runs)}, err)
	})
	g.POST("/preview", func(c *gin.Context) {
		body := struct {
			Cron     string `json:"cron"`
			Timezone string `json:"timezone"`
			Count    int    `json:"count"`
		}{Count: 5}
		if c.ShouldBindJSON(&body) != nil {
			respond(c, nil, cron.ErrInvalid)
			return
		}
		data, err := service.Preview(body.Cron, body.Timezone, body.Count)
		respond(c, data, err)
	})
	g.POST("/tick", func(c *gin.Context) {
		var body struct {
			Names []string `json:"names"`
		}
		if err := json.NewDecoder(c.Request.Body).Decode(&body); err != nil && !errors.Is(err, io.EOF) {
			respond(c, nil, cron.ErrInvalid)
			return
		}
		fired, err := service.Tick(c.Request.Context(), body.Names)
		respond(c, gin.H{"fired": fired, "count": len(fired)}, err)
	})
}

func writeJob(s *cron.Service, mode cron.WriteMode) gin.HandlerFunc {
	return func(c *gin.Context) {
		var body struct {
			cron.Config
			Enabled *bool `json:"enabled"`
		}
		if c.ShouldBindJSON(&body) != nil {
			respond(c, nil, cron.ErrInvalid)
			return
		}
		if mode == cron.Update {
			name := c.Param("name")
			if body.Name != "" && body.Name != name {
				respond(c, nil, cron.ErrInvalid)
				return
			}
			body.Name = name
		}
		job, err := s.AddOrUpdate(body.Config, cron.WriteOptions{Mode: mode, Enabled: body.Enabled})
		respond(c, job, err)
	}
}

func toggle(s *cron.Service, enabled bool) gin.HandlerFunc {
	return func(c *gin.Context) {
		job, err := s.SetEnabled(c.Param("name"), enabled)
		respond(c, job, err)
	}
}

func respond(c *gin.Context, data any, err error) {
	if err == nil {
		c.JSON(http.StatusOK, gin.H{"data": data})
		return
	}
	status, code, message := http.StatusInternalServerError, "CRON_UNAVAILABLE", "Scheduled tasks are unavailable"
	switch {
	case errors.Is(err, cron.ErrInvalid):
		status, code, message = http.StatusBadRequest, cron.ErrInvalid.Error(), err.Error()
	case errors.Is(err, cron.ErrNotFound):
		status, code, message = http.StatusNotFound, cron.ErrNotFound.Error(), err.Error()
	case errors.Is(err, cron.ErrExists):
		status, code, message = http.StatusConflict, cron.ErrExists.Error(), err.Error()
	default:
		_ = c.Error(err)
	}
	c.JSON(status, gin.H{"code": code, "error": message})
}
