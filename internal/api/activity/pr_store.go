package activity

import (
	"context"
	"database/sql"
	"encoding/json"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"github.com/ybz21/Roami/internal/storage"
)

const (
	PRActionAuthored = "authored"
	PRActionReviewed = "reviewed"
	PRActionMerged   = "merged"

	defaultPRSyncInterval = 15 * time.Minute
	defaultPRSyncTimeout  = 5 * time.Second
)

// PRFootprint is one idempotent GitHub PR activity record keyed by (repo, number, action).
type PRFootprint struct {
	Repo   string `json:"repo"`
	Number int    `json:"number"`
	Action string `json:"action"` // "authored" | "reviewed" | "merged"
	At     int64  `json:"at"`
}

// PRFootprintStore persists GitHub PR footprints in a dedicated SQLite archive
// and performs low-frequency, rate-limited syncs via the local gh CLI.
type PRFootprintStore struct {
	managed *storage.DB
	db      *sql.DB
	err     error

	syncMu       sync.Mutex
	lastSync     time.Time
	syncInterval time.Duration
	syncTimeout  time.Duration
	now          func() time.Time
	runGH        func(ctx context.Context, args ...string) ([]byte, error)
}

func NewPRFootprintStore(dataDir string) *PRFootprintStore {
	s := &PRFootprintStore{
		syncInterval: defaultPRSyncInterval,
		syncTimeout:  defaultPRSyncTimeout,
		now:          time.Now,
		runGH:        defaultRunGH,
	}
	paths, e := storage.ResolvePaths(dataDir, dataDir)
	if e != nil {
		s.err = e
		return s
	}
	if _, s.err = paths.Ensure(); s.err != nil {
		return s
	}
	prPath := filepath.Join(paths.Database, "archive", "pr-footprints.db")
	s.managed, s.err = storage.OpenManaged(paths, storage.DatabaseDescriptor{
		ID:    "pr-footprints",
		Kind:  "archive",
		Path:  prPath,
		Owner: "pr-footprints",
	}, []storage.Step{
		{
			Version: 1,
			Name:    "pr-footprints",
			SQL: `CREATE TABLE IF NOT EXISTS pr_footprints (
				repo   TEXT NOT NULL,
				number INTEGER NOT NULL,
				action TEXT NOT NULL,
				at     INTEGER NOT NULL,
				PRIMARY KEY (repo, number, action)
			);
			CREATE INDEX IF NOT EXISTS pr_footprints_at ON pr_footprints(at);`,
		},
	}, storage.Options{})
	if s.err == nil {
		s.db = s.managed.DB
	}
	return s
}

func defaultRunGH(ctx context.Context, args ...string) ([]byte, error) {
	return exec.CommandContext(ctx, "gh", args...).Output()
}

func (s *PRFootprintStore) Close() error {
	if s == nil || s.db == nil {
		return nil
	}
	return s.db.Close()
}

func validPRAction(action string) bool {
	switch action {
	case PRActionAuthored, PRActionReviewed, PRActionMerged:
		return true
	default:
		return false
	}
}

// Record idempotently stores PR footprints deduplicated by (repo, number, action).
func (s *PRFootprintStore) Record(ctx context.Context, prs []PRFootprint) error {
	if s == nil {
		return nil
	}
	if s.err != nil {
		return s.err
	}
	if len(prs) == 0 {
		return nil
	}
	return s.managed.Tx(func(tx *sql.Tx) error {
		stmt, err := tx.PrepareContext(ctx, `INSERT OR IGNORE INTO pr_footprints (repo, number, action, at) VALUES (?, ?, ?, ?)`)
		if err != nil {
			return err
		}
		defer stmt.Close()
		for _, pr := range prs {
			repo := strings.TrimSpace(pr.Repo)
			if repo == "" || pr.Number <= 0 || pr.At <= 0 || !validPRAction(pr.Action) {
				continue
			}
			if _, err := stmt.ExecContext(ctx, repo, pr.Number, pr.Action, pr.At); err != nil {
				return err
			}
		}
		return nil
	})
}

// Since returns all recorded PR footprints with timestamp >= sinceUnix.
func (s *PRFootprintStore) Since(ctx context.Context, sinceUnix int64) ([]PRFootprint, error) {
	if s == nil {
		return []PRFootprint{}, nil
	}
	if s.err != nil {
		return nil, s.err
	}
	rows, err := s.db.QueryContext(ctx, `SELECT repo, number, action, at FROM pr_footprints WHERE at >= ? ORDER BY at, repo, number, action`, sinceUnix)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []PRFootprint{}
	for rows.Next() {
		var pr PRFootprint
		if err := rows.Scan(&pr.Repo, &pr.Number, &pr.Action, &pr.At); err != nil {
			return nil, err
		}
		out = append(out, pr)
	}
	return out, rows.Err()
}

type ghSearchPR struct {
	Repository struct {
		NameWithOwner string `json:"nameWithOwner"`
	} `json:"repository"`
	Number    int    `json:"number"`
	CreatedAt string `json:"createdAt"`
	ClosedAt  string `json:"closedAt"`
	UpdatedAt string `json:"updatedAt"`
}

// Sync performs a low-frequency incremental pull via local gh CLI.
// If gh is missing, unauthenticated, offline, rate-limited, or times out, Sync degrades gracefully and returns nil.
func (s *PRFootprintStore) Sync(ctx context.Context) error {
	if s == nil || s.err != nil || s.runGH == nil {
		return nil
	}
	s.syncMu.Lock()
	now := s.now()
	if !s.lastSync.IsZero() && now.Sub(s.lastSync) < s.syncInterval {
		s.syncMu.Unlock()
		return nil
	}
	s.lastSync = now
	s.syncMu.Unlock()

	timeout := s.syncTimeout
	if timeout <= 0 {
		timeout = defaultPRSyncTimeout
	}
	syncCtx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()

	queries := []struct {
		action string
		args   []string
	}{
		{
			action: PRActionMerged,
			args:   []string{"search", "prs", "--author=@me", "--merged", "--limit=30", "--json=repository,number,closedAt,updatedAt"},
		},
		{
			action: PRActionAuthored,
			args:   []string{"search", "prs", "--author=@me", "--limit=30", "--json=repository,number,createdAt,updatedAt"},
		},
		{
			action: PRActionReviewed,
			args:   []string{"search", "prs", "--reviewed-by=@me", "--limit=30", "--json=repository,number,updatedAt"},
		},
	}

	collected := []PRFootprint{}
	for _, q := range queries {
		out, err := s.runGH(syncCtx, q.args...)
		if err != nil {
			// Offline, unauthenticated, missing gh binary, or timeout: degrade gracefully.
			if syncCtx.Err() != nil {
				break
			}
			continue
		}
		var items []ghSearchPR
		if err := json.Unmarshal(out, &items); err != nil {
			continue
		}
		for _, item := range items {
			repo := strings.TrimSpace(item.Repository.NameWithOwner)
			at := parseGHTimestamp(q.action, item)
			if repo == "" || item.Number <= 0 || at <= 0 {
				continue
			}
			collected = append(collected, PRFootprint{
				Repo:   repo,
				Number: item.Number,
				Action: q.action,
				At:     at,
			})
		}
	}
	if len(collected) == 0 {
		return nil
	}
	// Best-effort persist; ignore write errors on degraded sync path? No, return nil if ctx cancelled, else persist.
	if err := s.Record(ctx, collected); err != nil {
		return nil
	}
	return nil
}

func parseGHTimestamp(action string, item ghSearchPR) int64 {
	var candidates []string
	switch action {
	case PRActionMerged:
		candidates = []string{item.ClosedAt, item.UpdatedAt}
	case PRActionAuthored:
		candidates = []string{item.CreatedAt, item.UpdatedAt}
	case PRActionReviewed:
		candidates = []string{item.UpdatedAt, item.ClosedAt, item.CreatedAt}
	}
	for _, raw := range candidates {
		raw = strings.TrimSpace(raw)
		if raw == "" {
			continue
		}
		if ts, err := time.Parse(time.RFC3339, raw); err == nil {
			return ts.Unix()
		}
	}
	return 0
}
