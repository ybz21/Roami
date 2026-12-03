package pty

import (
	"net/http"
	"regexp"

	"github.com/gin-gonic/gin"
	"github.com/ybz21/Roami/internal/agent/startup"
	"github.com/ybz21/Roami/internal/cli/nativeattach"
	"github.com/ybz21/Roami/internal/terminal/tmux"
)

var authorizationColorReply = regexp.MustCompile(`\x1b\](?:4;[0-9]+|1[0-9]);rgb:[a-fA-F0-9/]+(?:\x07|\x1b\\)`)

// An authorization connection is bound to one dispatch. It never falls
// through to normal terminal input, including after a failed or retried launch.
func antigravityAuthorization(c *gin.Context, name string) (func([]byte) error, bool) {
	if c.Query("startupAuthorization") != "1" {
		return nil, true
	}
	deny := func() (func([]byte) error, bool) {
		c.AbortWithStatus(http.StatusConflict)
		return nil, false
	}
	if name != c.Param("name") || c.Query("pane") != "" {
		return deny()
	}
	store, err := runtime.New().LifecycleStore()
	if err != nil {
		return deny()
	}
	ref, err := store.PendingCreation(name)
	if err != nil {
		return deny()
	}
	op, err := store.Get(ref.OperationID)
	if err != nil || op.State != "running" || op.Stage != "launch" || op.CancelRequested ||
		op.Intent.Launch == nil || op.Intent.Launch.Agent != "antigravity" {
		return deny()
	}
	interaction := agentstartup.AntigravityStartupInteraction(op.Receipts[agentstartup.AntigravityAuthorizationReceipt])
	if !interaction.AcceptsStartupInput() {
		return deny()
	}
	attempt, ok := agentstartup.DecodeAntigravityAttempt(op.Receipts["launch-intent"])
	if !ok {
		return deny()
	}
	path := attempt.OutcomePath(store.LockDir)
	return func(data []byte) error {
		data = authorizationColorReply.ReplaceAll(nativeattach.FilterAutoReplies(data), nil)
		if len(data) == 0 {
			return nil
		}
		return agentstartup.WriteAntigravityAuthorization(path, interaction, data)
	}, true
}
