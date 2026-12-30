package api

import (
	"context"
	"database/sql"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"sync"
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
	"github.com/ybz21/Roami/internal/project"
	"github.com/ybz21/Roami/internal/storage"
	"github.com/ybz21/Roami/internal/townrelay"
	"github.com/ybz21/Roami/internal/worktree"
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
	bgCtx, bgCancel := context.WithCancel(context.Background())
	adapter := townActivityAdapter{
		dataDir: dataDir,
		git:     a.GitFootprints,
		gitSync: newTownGitSync(bgCtx, a.Projects, a.WT, a.GitFootprints),
		pr:      prStore,
		journal: a.Journal,
		ai:      a.Footprints,
	}
	handler := town.NewHandler(store, adapter, dataDir)
	handler.Mount(g)
	handler.StartTunnel()
	return func() {
		bgCancel()
		_ = prStore.Close()
		handler.Close()
	}
}

// MountTownRelay optionally attaches the stateless in-memory /api/city-relay/* gateway routes.
func (a *API) MountTownRelay(g *gin.RouterGroup) func() {
	relay := townrelay.NewRelay(townrelay.Config{})
	relay.Mount(g)
	return relay.Close
}

const (
	townGitSyncInterval = 60 * time.Second
	townGitSyncWait     = 1500 * time.Millisecond
)

type townGitSync struct {
	mu       sync.Mutex
	lastSync time.Time
	inFlight chan struct{}
	interval time.Duration
	parent   context.Context
	projects *project.Store
	wt       *worktree.Service
	git      *GitFootprintStore
}

func newTownGitSync(parent context.Context, projects *project.Store, wt *worktree.Service, git *GitFootprintStore) *townGitSync {
	if projects == nil || wt == nil || git == nil {
		return nil
	}
	return &townGitSync{
		interval: townGitSyncInterval,
		parent:   parent,
		projects: projects,
		wt:       wt,
		git:      git,
	}
}

// SyncIfStale triggers a deduplicated background git commit scan when older than interval,
// waiting briefly so fast local repos are reflected immediately on the first settle.
func (s *townGitSync) SyncIfStale(ctx context.Context, wait time.Duration) {
	if s == nil {
		return
	}
	s.mu.Lock()
	if s.inFlight != nil {
		ch := s.inFlight
		s.mu.Unlock()
		waitSyncChannel(ctx, ch, wait)
		return
	}
	if !s.lastSync.IsZero() && time.Since(s.lastSync) < s.interval {
		s.mu.Unlock()
		return
	}
	entries := s.projects.Entries()
	if len(entries) == 0 {
		s.lastSync = time.Now()
		s.mu.Unlock()
		return
	}
	ch := make(chan struct{})
	s.inFlight = ch
	s.mu.Unlock()

	go func() {
		defer func() {
			s.mu.Lock()
			s.lastSync = time.Now()
			s.inFlight = nil
			close(ch)
			s.mu.Unlock()
		}()
		baseCtx := s.parent
		if baseCtx == nil {
			baseCtx = context.Background()
		}
		scanCtx, cancel := context.WithTimeout(baseCtx, 15*time.Second)
		defer cancel()
		commits := make([]worktree.ActivityCommit, 0)
		repos, seen := map[string]bool{}, map[string]bool{}
		for _, entry := range entries {
			if scanCtx.Err() != nil {
				break
			}
			if _, err := os.Stat(entry.Dir); err != nil {
				continue
			}
			repoCtx, repoCancel := context.WithTimeout(scanCtx, 3*time.Second)
			repo, err := s.wt.ResolveRepo(repoCtx, entry.Dir)
			if err != nil {
				repoCancel()
				continue
			}
			if repos[repo.CommonDir] {
				repoCancel()
				continue
			}
			repos[repo.CommonDir] = true
			items, err := s.wt.AllActivityCommits(repoCtx, repo)
			repoCancel()
			if err != nil {
				continue
			}
			for _, c := range items {
				if !seen[c.OID] {
					seen[c.OID] = true
					commits = append(commits, c)
				}
			}
		}
		if len(commits) > 0 && scanCtx.Err() == nil {
			_ = s.git.Import(scanCtx, commits)
		}
	}()

	waitSyncChannel(ctx, ch, wait)
}

func waitSyncChannel(ctx context.Context, ch <-chan struct{}, wait time.Duration) {
	if wait <= 0 {
		return
	}
	timer := time.NewTimer(wait)
	defer timer.Stop()
	select {
	case <-ch:
	case <-timer.C:
	case <-ctx.Done():
	}
}

type townActivityAdapter struct {
	dataDir string
	git     *GitFootprintStore
	gitSync *townGitSync
	pr      *activity.PRFootprintStore
	journal *DailyJournalStore
	ai      *AIFootprintStore
}

func (t townActivityAdapter) CommitsSince(ctx context.Context, sinceUnix int64) ([]town.CommitFact, error) {
	if t.git == nil {
		return nil, errors.New("git footprint store unavailable")
	}
	if t.gitSync != nil {
		t.gitSync.SyncIfStale(ctx, townGitSyncWait)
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
	footprintCount := 0
	var footprintErr error
	if t.ai == nil {
		footprintErr = errors.New("ai footprint store unavailable")
	} else {
		events, failed := t.ai.Snapshot()
		if failed && len(events) == 0 {
			footprintErr = errors.New("ai footprint store degraded")
		} else {
			for _, e := range events {
				if time.Unix(e.At, 0).In(time.Local).Format("2006-01-02") == day {
					footprintCount += e.Dialogues + e.Tasks
				}
			}
		}
	}

	gatewayCount, gatewayOK := gatewayDialogueCount(t.dataDir, day)
	if footprintErr != nil && !gatewayOK {
		return 0, footprintErr
	}
	if gatewayCount > footprintCount {
		return gatewayCount, nil
	}
	return footprintCount, nil
}

// gatewayDialogueCount reads non-failed LLM request counts for local calendar day from model gateway's SQLite ledger.
// Strictly read-only: returns (0, false) if gateway.db does not exist yet.
func gatewayDialogueCount(dataDir, day string) (int, bool) {
	if strings.TrimSpace(dataDir) == "" {
		return 0, false
	}
	dayStart, err := time.ParseInLocation("2006-01-02", day, time.Local)
	if err != nil {
		return 0, false
	}
	paths, err := storage.ResolvePaths(dataDir, dataDir)
	if err != nil {
		return 0, false
	}
	dbPath := filepath.Join(paths.Database, "models", "gateway.db")
	if _, err := os.Stat(dbPath); err != nil {
		return 0, false
	}
	db, err := sql.Open("sqlite", "file:"+dbPath+"?mode=ro&_pragma=busy_timeout(2000)")
	if err != nil {
		return 0, false
	}
	defer db.Close()

	startMs := dayStart.UnixMilli()
	endMs := dayStart.AddDate(0, 0, 1).UnixMilli()
	var liveCalls int
	errLive := db.QueryRow(
		`SELECT COUNT(*) FROM gateway_calls WHERE started_ms >= ? AND started_ms < ? AND state != 'failed'`,
		startMs, endMs,
	).Scan(&liveCalls)
	if errLive != nil && !strings.Contains(strings.ToLower(errLive.Error()), "no such table") {
		return 0, false
	}

	var archivedCalls int
	errArchived := db.QueryRow(
		`SELECT COALESCE(SUM(CASE WHEN requests > failed THEN requests - failed ELSE 0 END), 0) FROM gateway_daily_usage WHERE day = ?`,
		day,
	).Scan(&archivedCalls)
	if errArchived != nil && !strings.Contains(strings.ToLower(errArchived.Error()), "no such table") {
		return liveCalls, errLive == nil
	}

	if errLive != nil && errArchived != nil {
		return 0, false
	}
	return liveCalls + archivedCalls, true
}
