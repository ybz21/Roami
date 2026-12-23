package sessions

import (
	"context"
	"errors"
	"log"
	"time"

	sessionreview "github.com/ybz21/Roami/internal/session/review"
)

const (
	reviewCheckInterval = 15 * time.Second
	reviewIdleWindow    = 15 * time.Second
	reviewChecksPerTick = 4
)

type idleReviewProbe struct {
	idleSince time.Time
	nextCheck time.Time
}

func (a *Handler) driveSessionReviews(sessions map[string]string, authors, paused map[string]bool, probes map[string]idleReviewProbe, now time.Time) {
	ctx, stop := context.WithTimeout(context.Background(), 5*time.Second)
	defer stop()
	rt := lifecycleRuntime(ctx)
	store := sessionreview.Open(rt)
	active := make(map[string]bool)
	remaining := reviewChecksPerTick

	sessionIdle := func(sessionID string) bool {
		if paused[sessionID] {
			return false
		}
		snap, ok := a.Live.get(sessionID)
		return ok && !snap.Busy && !snap.Waiting
	}

	store.ForAuthors(authors, func(pair sessionreview.Pair) {
		author, reviewer := pair.Author.Session, pair.Reviewer.Session
		if !pair.Active() || ctx.Err() != nil {
			return
		}
		active[author] = true
		if sessions[author] == "" || sessions[reviewer] == "" {
			if a.hasActiveCreateLifecycle(author) {
				return
			}
			if err := store.Interrupt(ctx, author, "session_unavailable"); err != nil {
				log.Printf("session review %s: %v", author, err)
			}
			return
		}
		probe := probes[author]
		defer func() { probes[author] = probe }()

		if sessionIdle(author) {
			if probe.idleSince.IsZero() {
				probe.idleSince = now
			}
		} else {
			probe.idleSince = time.Time{}
			return
		}

		if remaining == 0 || !pair.CanAutoRequest() || now.Before(probe.nextCheck) ||
			now.Sub(probe.idleSince) < reviewIdleWindow || !sessionIdle(reviewer) {
			return
		}
		remaining--
		probe.nextCheck = now.Add(reviewCheckInterval)

		summary := "The author is idle with new changes. Review the patch against the original task."
		if n := len(pair.Rounds); n > 0 && pair.Rounds[n-1].Verdict == "changes_requested" {
			summary += "\n\nPrevious findings:\n" + pair.Rounds[n-1].Result
		}
		childDirs := sessionreview.ChildWorktrees(rt, author, pair.Directory)
		if _, err := store.SubmitRequest(ctx, author, childDirs, summary, false, func(target, body string) error {
			return a.submitReviewMessage(ctx, target, body)
		}); err != nil && !errors.Is(err, sessionreview.ErrNoChanges) && !errors.Is(err, sessionreview.ErrAlreadyReviewed) {
			log.Printf("session review %s: %v", author, err)
		}
	})

	for author := range probes {
		if !active[author] {
			delete(probes, author)
		}
	}
}

func (a *Handler) hasActiveCreateLifecycle(resourceID string) bool {
	if a.Lifecycle == nil || resourceID == "" {
		return false
	}
	ops, err := a.Lifecycle.List()
	if err != nil {
		return false
	}
	for _, op := range ops {
		if op.Kind == "create" && op.ResourceID == resourceID && !op.Terminal() {
			return true
		}
	}
	return false
}
