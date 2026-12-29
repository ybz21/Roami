package api

import (
	"context"
	"errors"
	"time"

	"github.com/gin-gonic/gin"
	"github.com/ybz21/Roami/internal/api/activity"
	"github.com/ybz21/Roami/internal/api/agent"
	"github.com/ybz21/Roami/internal/api/command"
	"github.com/ybz21/Roami/internal/api/conversations"
	"github.com/ybz21/Roami/internal/api/git"
	"github.com/ybz21/Roami/internal/api/inbox"
	"github.com/ybz21/Roami/internal/api/projects"
	"github.com/ybz21/Roami/internal/api/sessions"
	"github.com/ybz21/Roami/internal/api/settings"
	"github.com/ybz21/Roami/internal/api/town"
	"github.com/ybz21/Roami/internal/application"
	"github.com/ybz21/Roami/internal/townrelay"
)

func (a *API) gitRoutes() *git.Handler {
	return &git.Handler{WT: a.WT, InvalidateProjects: a.projectList.Invalidate}
}

func (a *API) activityRoutes() *activity.Handler {
	return &activity.Handler{Projects: a.Projects, WT: a.WT, Footprints: a.Footprints, GitFootprints: a.GitFootprints, Journal: a.Journal}
}

func (a *API) agentRoutes() *agent.Handler {
	return &agent.Handler{AgentProviders: a.AgentProviders, AgentVerification: a.AgentVerification}
}

func (a *API) commandRoutes() *command.Handler { return &command.Handler{CLI: a.CLI} }

func (a *API) conversationsRoutes() *conversations.Handler {
	return &conversations.Handler{Sessions: a.sessionsRoutes(), Lifecycle: a.Lifecycle}
}

func (a *API) inboxRoutes() *inbox.Handler {
	h := &inbox.Handler{Events: &a.Events, Inbox: a.Inbox, Push: a.Push}
	if a.Prefs != nil {
		h.Prefs = a.Prefs
	}
	return h
}

func (a *API) projectsRoutes() *projects.Handler {
	return &projects.Handler{CLI: a.CLI, Projects: a.Projects, WT: a.WT, Races: a.Races,
		Cache: &a.projectList, Sessions: a.sessionsRoutes()}
}

func (a *API) okrRoutes() *projects.OKRHandler {
	return &projects.OKRHandler{CLI: a.CLI, Projects: a.Projects, ProjectOKR: a.ProjectOKR,
		Meta: legacyMetaReader{meta: a.Meta}, GitHub: a.projectOKRGitHub}
}

func (a *API) searchRoutes() *projects.SearchHandler {
	return &projects.SearchHandler{CLI: a.CLI, Projects: a.Projects, WT: a.WT, FileIndex: a.FileIndex}
}

// Install NativeBackend before starting the background loops, which retain this handler.
func (a *API) sessionsRoutes() *sessions.Handler {
	h := &sessions.Handler{State: &a.sessionState, CLI: a.CLI, Lifecycle: a.Lifecycle, Live: &a.Live,
		Ledger: application.NewSessionLedger(a.Meta), NativeBackend: a.NativeBackend, Projects: a.Projects, WT: a.WT, Races: a.Races,
		Footprints: a.Footprints, PublishEvent: a.inboxRoutes().PublishSessionEvent}
	if a.Prefs != nil {
		h.Prefs = a.Prefs
	}
	return h
}

func (a *API) settingsRoutes() *settings.Handler {
	return &settings.Handler{CLI: a.CLI, Prefs: a.Prefs, Speech: a.Speech, Workspace: a.Workspace}
}

// MountTown attaches /api/town/* routes via a thin read-only adapter over host activity stores.
func (a *API) MountTown(g *gin.RouterGroup, dataDir string) func() {
	store := town.NewStore(dataDir)
	prStore := activity.NewPRFootprintStore(dataDir)
	adapter := townActivityAdapter{git: a.GitFootprints, pr: prStore, journal: a.Journal, ai: a.Footprints}
	handler := town.NewHandler(store, adapter, dataDir)
	handler.Mount(g)
	handler.StartTunnel()
	return handler.Close
}

// MountTownRelay optionally attaches the stateless in-memory /api/city-relay/* gateway routes.
func (a *API) MountTownRelay(g *gin.RouterGroup) func() {
	relay := townrelay.NewRelay(townrelay.Config{})
	relay.Mount(g)
	return relay.Close
}

type townActivityAdapter struct {
	git     *GitFootprintStore
	pr      *activity.PRFootprintStore
	journal *DailyJournalStore
	ai      *AIFootprintStore
}

func (t townActivityAdapter) CommitsSince(ctx context.Context, sinceUnix int64) ([]town.CommitFact, error) {
	if t.git == nil {
		return nil, errors.New("git footprint store unavailable")
	}
	commits, err := t.git.CommitsSince(ctx, sinceUnix)
	if err != nil {
		return nil, err
	}
	out := make([]town.CommitFact, 0, len(commits))
	for _, c := range commits {
		out = append(out, town.CommitFact{
			OID:     c.OID,
			At:      c.At,
			Repo:    c.Repo,
			Subject: c.Subject,
			IsMerge: c.IsMerge,
		})
	}
	return out, nil
}

func (t townActivityAdapter) PRsSince(ctx context.Context, sinceUnix int64) ([]town.PRFact, error) {
	if t.pr == nil {
		return nil, nil
	}
	// Trigger low-frequency background refresh without blocking the HTTP settle handler.
	go func() {
		bgCtx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		_ = t.pr.Sync(bgCtx)
	}()
	prs, err := t.pr.Since(ctx, sinceUnix)
	if err != nil {
		return nil, err
	}
	out := make([]town.PRFact, 0, len(prs))
	for _, p := range prs {
		out = append(out, town.PRFact{
			Repo:   p.Repo,
			Number: p.Number,
			Action: p.Action,
			At:     p.At,
		})
	}
	return out, nil
}

func (t townActivityAdapter) DailyTodosCleared(day string) (bool, int, error) {
	if t.journal == nil {
		return false, 0, errors.New("daily journal store unavailable")
	}
	summary := t.journal.Summary()
	entry := summary[day]
	return entry.Total >= 1 && entry.Done == entry.Total, entry.Total, nil
}

func (t townActivityAdapter) AIDialogueCount(day string) (int, error) {
	if t.ai == nil {
		return 0, errors.New("ai footprint store unavailable")
	}
	events, failed := t.ai.Snapshot()
	if failed && len(events) == 0 {
		return 0, errors.New("ai footprint store degraded")
	}
	total := 0
	for _, e := range events {
		if time.Unix(e.At, 0).In(time.Local).Format("2006-01-02") == day {
			total += e.Dialogues + e.Tasks
		}
	}
	return total, nil
}
