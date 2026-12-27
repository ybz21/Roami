// Package activity serves Git history and AI usage summaries.
package activity

import (
	"context"

	"github.com/ybz21/Roami/internal/project"
	"github.com/ybz21/Roami/internal/worktree"
)

type repositories interface {
	ResolveRepo(context.Context, string) (worktree.Repo, error)
	AllActivityCommits(context.Context, worktree.Repo) ([]worktree.ActivityCommit, error)
}

type Handler struct {
	Projects interface {
		Entries() map[string]project.Entry
	}
	WT            repositories
	GitFootprints *GitFootprintStore
	Footprints    *AIFootprintStore
	Journal       *DailyJournalStore
}
