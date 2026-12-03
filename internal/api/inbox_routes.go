package api

import (
	"context"

	"github.com/gin-gonic/gin"
)

func (a *API) DeliverAgentNotice(ctx context.Context, notice AgentNotice) AgentDeliveryOutcome {
	return a.inboxRoutes().DeliverAgentNotice(ctx, notice)
}
func (a *API) EventsWS(c *gin.Context)        { a.inboxRoutes().EventsWS(c) }
func (a *API) InboxList(c *gin.Context)       { a.inboxRoutes().InboxList(c) }
func (a *API) InboxRead(c *gin.Context)       { a.inboxRoutes().InboxRead(c) }
func (a *API) PushSubscribe(c *gin.Context)   { a.inboxRoutes().PushSubscribe(c) }
func (a *API) PushTest(c *gin.Context)        { a.inboxRoutes().PushTest(c) }
func (a *API) PushUnsubscribe(c *gin.Context) { a.inboxRoutes().PushUnsubscribe(c) }
func (a *API) PushVAPID(c *gin.Context)       { a.inboxRoutes().PushVAPID(c) }
