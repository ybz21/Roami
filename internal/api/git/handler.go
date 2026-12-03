// Package git serves repository operations and history.
package git

import (
	"context"

	"github.com/ybz21/Roami/internal/worktree"
)

type repositories interface {
	RepositoryState(context.Context, string) (worktree.RepositoryState, error)
	InitializeRepository(context.Context, string) (worktree.RepositoryState, error)
}

type Handler struct {
	WT                 repositories
	InvalidateProjects func()
}
