// Package projects serves the project catalog, OKRs and global search.
package projects

import (
	"context"
	"database/sql"
	"time"

	"github.com/ybz21/Roami/internal/api/conversations"
	"github.com/ybz21/Roami/internal/api/race"
	"github.com/ybz21/Roami/internal/api/sessions"
	"github.com/ybz21/Roami/internal/okr"
	"github.com/ybz21/Roami/internal/project"
	"github.com/ybz21/Roami/internal/search"
	sessionbackend "github.com/ybz21/Roami/internal/session/backend"
	"github.com/ybz21/Roami/internal/worktree"
)

type contextualCommand interface {
	RunCtx(context.Context, ...string) (string, error)
}

type sessionReader interface {
	ObserveNativeSummaries(context.Context) ([]sessionbackend.SessionSummary, error)
	NativeAgentPanes(context.Context, []sessionbackend.SessionSummary) []conversations.Pane
	CaptureAgentScreen(context.Context, string, int, bool) string
	SessionRunning(name, agent, screen string, waiting bool) bool
	SessionActivity(sessions.RosterItem) int64
	PersistSessionProject(session, projectID string)
}

type Handler struct {
	CLI             contextualCommand
	Projects        *project.Store
	WT              *worktree.Service
	Races           *race.Store
	Cache           *ListCache
	Sessions        sessionReader
	repoWaitTimeout time.Duration // optional; defaults to 5s when <= 0
}

// LegacyMetaReader exposes only read-only metadata queries needed to inspect archived legacy swarms.
type LegacyMetaReader interface {
	OK() bool
	QueryContext(ctx context.Context, query string, args ...any) (*sql.Rows, error)
	QueryRowContext(ctx context.Context, query string, args ...any) *sql.Row
	DBPath() string
}

type OKRHandler struct {
	CLI        contextualCommand
	Meta       LegacyMetaReader
	ProjectOKR *okr.Store
	Projects   *project.Store
	GitHub     okr.GitHub
}

type SearchHandler struct {
	CLI interface {
		Run(...string) (string, error)
	}
	Projects  *project.Store
	WT        *worktree.Service
	FileIndex *search.FileIndex
}
