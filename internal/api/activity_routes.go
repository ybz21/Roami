package api

import (
	"github.com/gin-gonic/gin"
)

func (a *API) DailyActivity(c *gin.Context) { a.activityRoutes().DailyActivity(c) }
func (a *API) DayActivity(c *gin.Context)   { a.activityRoutes().DayActivity(c) }
func (a *API) DailyJournal(c *gin.Context)  { a.activityRoutes().DailyJournal(c) }
func (a *API) CreateTodo(c *gin.Context)    { a.activityRoutes().CreateTodo(c) }
func (a *API) UpdateTodo(c *gin.Context)    { a.activityRoutes().UpdateTodo(c) }
func (a *API) DeleteTodo(c *gin.Context)    { a.activityRoutes().DeleteTodo(c) }
func (a *API) SetDailyNote(c *gin.Context)  { a.activityRoutes().SetDailyNote(c) }
