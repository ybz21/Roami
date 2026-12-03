package api

import (
	"github.com/gin-gonic/gin"
)

func (a *API) DailyActivity(c *gin.Context) { a.activityRoutes().DailyActivity(c) }
func (a *API) DayActivity(c *gin.Context)   { a.activityRoutes().DayActivity(c) }
