package sessionreview

import (
	"context"
	"errors"
	"fmt"
	"regexp"
	"strings"

	"github.com/ybz21/Roami/internal/runtime"
)

// Optional legacy prefix "rN rev=<64hex>" is stripped when present, never required.
var optionalVerdictPrefix = regexp.MustCompile(`^r[1-9][0-9]*(?:\s+rev=[0-9a-f]{7,64})?\s+`)

func (s *Store) SubmitRequest(ctx context.Context, author string, childDirs []string, summary string, allowReviewed bool, send func(reviewer, body string) error) (Round, error) {
	var created Round
	err := s.Change(ctx, author, func(p *Pair) (bool, error) {
		if !p.Active() || !p.CanRequest() {
			return false, errors.New("this review is not accepting a new request")
		}
		round := len(p.Rounds) + 1
		version, err := s.Snapshot(ctx, *p, childDirs, round, allowReviewed)
		if err != nil {
			return false, err
		}
		summary = strings.TrimSpace(summary)
		if summary == "" {
			summary = "Review the changes in this patch against the original task."
		}
		body := fmt.Sprintf(
			"[review.request] r%d\n\n%s\n\nBaseline: %s\nRead-only patch: %s\nReview the changes in this patch and leave the workspace unchanged. Send one verdict and end your turn:\n  roami session send %s '[review.approved] <brief verification summary>'\n  roami session send %s '[review.changes_requested] <file:line, issue, and fix>'",
			round, summary, p.Base, s.SnapshotPath(author, round), author, author,
		)
		if err := send(p.Reviewer.Session, body); err != nil {
			return false, err
		}
		created = Round{Version: version, Request: summary}
		p.Rounds = append(p.Rounds, created)
		p.Phase = "reviewing"
		return true, nil
	})
	return created, err
}

func (s *Store) SubmitVerdict(ctx context.Context, author, verdict, body string, send func(author, body string) error) error {
	return s.Change(ctx, author, func(p *Pair) (bool, error) {
		if !p.Active() || p.Phase != "reviewing" || len(p.Rounds) == 0 {
			return false, errors.New("no review round is awaiting a verdict")
		}
		detail := strings.TrimSpace(optionalVerdictPrefix.ReplaceAllString(strings.TrimSpace(body), ""))
		if detail == "" {
			return false, errors.New("review verdict requires details")
		}
		roundNum := len(p.Rounds)
		msg := fmt.Sprintf("[review.%s] r%d\n\n%s", verdict, roundNum, detail)
		if err := send(p.Author.Session, msg); err != nil {
			return false, err
		}
		round := &p.Rounds[roundNum-1]
		round.Verdict = verdict
		round.Result = detail
		if verdict == "approved" {
			p.Phase = "approved"
		} else {
			p.Phase = "changes"
		}
		return true, nil
	})
}

func (s *Store) HandleCLIMessage(ctx context.Context, rt runtime.Runtime, source, target, text string, send func(to, body string) error) (bool, error) {
	if !strings.HasPrefix(text, "[review.") {
		return false, nil
	}
	if strings.IndexFunc(text, func(r rune) bool { return r < ' ' && r != '\n' && r != '\t' || r == 127 }) >= 0 {
		return true, errors.New("review messages cannot contain terminal control characters")
	}
	header, body, ok := strings.Cut(text, "]")
	if !ok || strings.TrimSpace(body) == "" {
		return true, errors.New("review message requires a type and text")
	}
	if source == "" {
		return true, errors.New("cannot verify the source review session")
	}
	pair, err := s.FindPair(rt, source)
	if err != nil {
		return true, errors.New("review message does not match a bound session pair")
	}
	switch header {
	case "[review.request":
		if source != pair.Author.Session || target != pair.Reviewer.Session {
			return true, errors.New("review request must be sent from author to reviewer")
		}
		childDirs := ChildWorktrees(rt, pair.Author.Session, pair.Directory)
		_, err := s.SubmitRequest(ctx, pair.Author.Session, childDirs, body, true, send)
		return true, err
	case "[review.approved", "[review.changes_requested":
		if source != pair.Reviewer.Session || target != pair.Author.Session {
			return true, errors.New("review verdict must be sent from reviewer to author")
		}
		verdict := strings.TrimPrefix(header, "[review.")
		return true, s.SubmitVerdict(ctx, pair.Author.Session, verdict, body, send)
	default:
		return true, errors.New("unknown review message type")
	}
}
