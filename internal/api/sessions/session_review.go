package sessions

import (
	"context"
	"errors"
	"net/http"
	"time"

	"github.com/gin-gonic/gin"
	"github.com/google/uuid"
	sessionbackend "github.com/ybz21/Roami/internal/session/backend"
	sessionreview "github.com/ybz21/Roami/internal/session/review"
)

func (a *Handler) SessionReviewHistory(c *gin.Context) {
	rt := lifecycleRuntime(c.Request.Context())
	pair, err := sessionreview.Open(rt).FindPair(rt, c.Param("name"))
	if err != nil {
		c.JSON(http.StatusNotFound, gin.H{"error": gin.H{"code": "SESSION_REVIEW_NOT_FOUND"}})
		return
	}
	type verdict struct {
		Round   int    `json:"round"`
		Version string `json:"version"`
		Verdict string `json:"verdict"`
		Result  string `json:"result"`
	}
	rows := make([]verdict, 0, len(pair.Rounds))
	for i, round := range pair.Rounds {
		if round.Verdict != "" {
			rows = append(rows, verdict{i + 1, round.Version, round.Verdict, round.Result})
		}
	}
	c.JSON(http.StatusOK, gin.H{"data": gin.H{"rounds": rows}})
}

func (a *Handler) SubmitSessionReview(c *gin.Context) {
	ctx, cancel := context.WithTimeout(c.Request.Context(), 10*time.Second)
	defer cancel()
	rt := lifecycleRuntime(ctx)
	store := sessionreview.Open(rt)
	pair, err := store.FindPair(rt, c.Param("name"))
	if err != nil {
		c.JSON(http.StatusNotFound, gin.H{"error": gin.H{"code": "SESSION_REVIEW_NOT_FOUND"}})
		return
	}
	if !pair.Active() {
		c.JSON(http.StatusConflict, gin.H{"error": gin.H{"code": "SESSION_REVIEW_SUBMIT_FAILED"}})
		return
	}
	if pair.Phase == "reviewing" {
		c.JSON(http.StatusConflict, gin.H{"error": gin.H{"code": "SESSION_REVIEW_BUSY"}})
		return
	}
	childDirs := sessionreview.ChildWorktrees(rt, pair.Author.Session, pair.Directory)
	round, err := store.SubmitRequest(ctx, pair.Author.Session, childDirs, "Review requested manually.", true, func(reviewer, body string) error {
		return a.submitReviewMessage(ctx, reviewer, body)
	})
	if err != nil {
		code := "SESSION_REVIEW_SUBMIT_FAILED"
		if errors.Is(err, sessionreview.ErrNoChanges) {
			code = "SESSION_REVIEW_NO_CHANGES"
		}
		c.JSON(http.StatusConflict, gin.H{"error": gin.H{"code": code}})
		return
	}
	c.JSON(http.StatusOK, gin.H{"data": gin.H{"version": round.Version}})
}

func (a *Handler) submitReviewMessage(ctx context.Context, sessionID, body string) error {
	if a.NativeBackend == nil {
		return errors.New("session backend unavailable")
	}
	_, err := a.NativeBackend.Submit(ctx, sessionbackend.Target{SessionID: sessionID}, sessionbackend.SubmitReq{
		RequestID:      "review-" + uuid.NewString(),
		Payload:        body,
		SubmitEnter:    true,
		BracketedPaste: true,
	})
	return err
}
