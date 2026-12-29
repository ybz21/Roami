package activity

import (
	"context"
	"database/sql"
	"os"
	"os/exec"
	"strconv"
	"strings"
	"time"

	"github.com/ybz21/Roami/internal/storage"
	"github.com/ybz21/Roami/internal/worktree"
)

// GitFootprintStore owns a separate archive; meta.db schema remains CLI-owned.
type GitFootprintStore struct {
	managed *storage.DB
	db      *sql.DB
	err     error
}

// GitCommitRecord is a stored git commit with merge metadata.
type GitCommitRecord struct {
	OID     string
	At      int64
	Repo    string
	Subject string
	IsMerge bool
}

func NewGitFootprintStore(dataDir string) *GitFootprintStore {
	s := &GitFootprintStore{}
	paths, e := storage.ResolvePaths(dataDir, dataDir)
	if e != nil {
		s.err = e
		return s
	}
	if _, s.err = paths.Ensure(); s.err != nil {
		return s
	}
	s.managed, s.err = storage.OpenManaged(paths, storage.DatabaseDescriptor{ID: "git-archive", Kind: "archive", Path: paths.ArchivePath(), Owner: "git-archive"}, []storage.Step{
		{
			Version: 1,
			Name:    "git-archive",
			SQL:     `CREATE TABLE IF NOT EXISTS git_commits (oid TEXT PRIMARY KEY, at INTEGER NOT NULL, repo TEXT NOT NULL DEFAULT '', subject TEXT NOT NULL DEFAULT '', is_merge INTEGER NOT NULL DEFAULT 0)`,
			Fn: func(tx *sql.Tx, _ storage.Options) error {
				for _, name := range []string{"repo", "subject"} {
					if e := archiveColumn(tx, name); e != nil {
						return e
					}
				}
				_, e := tx.Exec(`CREATE INDEX IF NOT EXISTS git_commits_at ON git_commits(at)`)
				return e
			},
		},
		{
			Version: 2,
			Name:    "git-commits-is-merge",
			Fn: func(tx *sql.Tx, _ storage.Options) error {
				return ensureGitCommitsIsMergeColumn(tx)
			},
		},
	}, storage.Options{})
	if s.err == nil {
		s.db = s.managed.DB
	}

	return s
}

func archiveColumn(tx *sql.Tx, name string) error {
	cols, e := storage.Columns(tx, "git_commits")
	if e != nil {
		return e
	}
	if cols[name] {
		return nil
	}
	_, e = tx.Exec("ALTER TABLE git_commits ADD COLUMN " + name + " TEXT NOT NULL DEFAULT ''")
	return e
}

func ensureGitCommitsIsMergeColumn(tx *sql.Tx) error {
	rows, err := tx.Query(`PRAGMA table_info(git_commits)`)
	if err != nil {
		return err
	}
	hasIsMerge := false
	for rows.Next() {
		var cid int
		var name, colType string
		var notNull int
		var dflt sql.NullString
		var pk int
		if err := rows.Scan(&cid, &name, &colType, &notNull, &dflt, &pk); err != nil {
			_ = rows.Close()
			return err
		}
		if name == "is_merge" {
			hasIsMerge = true
		}
	}
	if err := rows.Err(); err != nil {
		_ = rows.Close()
		return err
	}
	if err := rows.Close(); err != nil {
		return err
	}
	if hasIsMerge {
		return nil
	}
	_, err = tx.Exec(`ALTER TABLE git_commits ADD COLUMN is_merge INTEGER NOT NULL DEFAULT 0`)
	return err
}

func gitCmdInRepo(ctx context.Context, repoDir string, args ...string) *exec.Cmd {
	fullArgs := make([]string, 0, len(args)+2)
	fullArgs = append(fullArgs, "-C", repoDir)
	fullArgs = append(fullArgs, args...)
	cmd := exec.CommandContext(ctx, "git", fullArgs...)
	env := make([]string, 0, len(os.Environ()))
	for _, kv := range os.Environ() {
		if strings.HasPrefix(kv, "GIT_DIR=") ||
			strings.HasPrefix(kv, "GIT_WORK_TREE=") ||
			strings.HasPrefix(kv, "GIT_INDEX_FILE=") ||
			strings.HasPrefix(kv, "GIT_COMMON_DIR=") {
			continue
		}
		env = append(env, kv)
	}
	cmd.Env = env
	return cmd
}

// CollectRepoCommits scans all reachable commits in repoDir and marks merge commits (parent count > 1).
func CollectRepoCommits(ctx context.Context, repoDir string) ([]GitCommitRecord, error) {
	cmd := gitCmdInRepo(ctx, repoDir, "log", "--all", "--format=%H%x09%ct%x09%P%x09%s")
	out, err := cmd.Output()
	if err != nil {
		return nil, err
	}
	records := []GitCommitRecord{}
	for _, line := range strings.Split(strings.TrimRight(string(out), "\n"), "\n") {
		if line == "" {
			continue
		}
		parts := strings.SplitN(line, "\t", 4)
		if len(parts) < 3 {
			continue
		}
		at, err := strconv.ParseInt(parts[1], 10, 64)
		if err != nil {
			continue
		}
		subject := ""
		if len(parts) == 4 {
			subject = parts[3]
		}
		records = append(records, GitCommitRecord{
			OID:     parts[0],
			At:      at,
			Repo:    repoDir,
			Subject: subject,
			IsMerge: len(strings.Fields(parts[2])) > 1,
		})
	}
	return records, nil
}

func detectMergeOIDs(ctx context.Context, repoDir string, oids []string) map[string]bool {
	merges := map[string]bool{}
	if repoDir == "" || len(oids) == 0 {
		return merges
	}
	info, err := os.Stat(repoDir)
	if err != nil || !info.IsDir() {
		return merges
	}
	const batchSize = 200
	for start := 0; start < len(oids); start += batchSize {
		end := start + batchSize
		if end > len(oids) {
			end = len(oids)
		}
		args := make([]string, 0, 3+end-start)
		args = append(args, "log", "--no-walk", "--format=%H%x09%P")
		args = append(args, oids[start:end]...)
		out, err := gitCmdInRepo(ctx, repoDir, args...).Output()
		if err != nil {
			continue
		}
		for _, line := range strings.Split(strings.TrimRight(string(out), "\n"), "\n") {
			parts := strings.SplitN(line, "\t", 2)
			if len(parts) == 2 && len(strings.Fields(parts[1])) > 1 {
				merges[parts[0]] = true
			}
		}
	}
	return merges
}

func (s *GitFootprintStore) Import(ctx context.Context, commits []worktree.ActivityCommit) error {
	if s.err != nil {
		return s.err
	}
	byRepo := map[string][]string{}
	for _, c := range commits {
		if c.Repo != "" && c.OID != "" {
			byRepo[c.Repo] = append(byRepo[c.Repo], c.OID)
		}
	}
	mergeOIDs := map[string]bool{}
	for repo, oids := range byRepo {
		for oid := range detectMergeOIDs(ctx, repo, oids) {
			mergeOIDs[oid] = true
		}
	}
	records := make([]GitCommitRecord, 0, len(commits))
	for _, c := range commits {
		records = append(records, GitCommitRecord{
			OID:     c.OID,
			At:      c.At,
			Repo:    c.Repo,
			Subject: c.Subject,
			IsMerge: mergeOIDs[c.OID],
		})
	}
	return s.ImportRecords(ctx, records)
}

func (s *GitFootprintStore) ImportRecords(ctx context.Context, commits []GitCommitRecord) error {
	if s.err != nil {
		return s.err
	}
	return s.managed.Tx(func(tx *sql.Tx) error {
		stmt, err := tx.PrepareContext(ctx, `INSERT INTO git_commits (oid, at, repo, subject, is_merge) VALUES (?, ?, ?, ?, ?) ON CONFLICT(oid) DO UPDATE SET repo = CASE WHEN git_commits.repo='' AND excluded.repo<>'' THEN excluded.repo ELSE git_commits.repo END, subject = CASE WHEN git_commits.repo='' AND excluded.repo<>'' THEN excluded.subject ELSE git_commits.subject END, is_merge = CASE WHEN excluded.is_merge <> 0 THEN 1 ELSE git_commits.is_merge END`)
		if err != nil {
			return err
		}
		defer stmt.Close()
		for _, commit := range commits {
			isMerge := 0
			if commit.IsMerge {
				isMerge = 1
			}
			if _, err := stmt.ExecContext(ctx, commit.OID, commit.At, commit.Repo, commit.Subject, isMerge); err != nil {
				return err
			}
		}
		return nil
	})
}

func (s *GitFootprintStore) CommitsSince(ctx context.Context, sinceUnix int64) ([]GitCommitRecord, error) {
	if s.err != nil {
		return nil, s.err
	}
	rows, err := s.db.QueryContext(ctx, `SELECT oid, at, repo, subject, is_merge FROM git_commits WHERE at >= ? ORDER BY at, oid`, sinceUnix)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	commits := []GitCommitRecord{}
	for rows.Next() {
		var commit GitCommitRecord
		var isMerge int
		if err := rows.Scan(&commit.OID, &commit.At, &commit.Repo, &commit.Subject, &isMerge); err != nil {
			return nil, err
		}
		commit.IsMerge = isMerge != 0
		commits = append(commits, commit)
	}
	return commits, rows.Err()
}

func (s *GitFootprintStore) Recent(ctx context.Context) ([]worktree.ActivityCommit, error) {
	if s.err != nil {
		return nil, s.err
	}
	rows, err := s.db.QueryContext(ctx, `SELECT oid, at FROM git_commits WHERE at >= ? ORDER BY at, oid`, time.Now().AddDate(0, 0, -370).Unix())
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	commits := []worktree.ActivityCommit{}
	for rows.Next() {
		var commit worktree.ActivityCommit
		if err := rows.Scan(&commit.OID, &commit.At); err != nil {
			return nil, err
		}
		commits = append(commits, commit)
	}
	return commits, rows.Err()
}

type GitDayFootprint struct {
	OID     string `json:"oid"`
	At      int64  `json:"at"`
	Repo    string `json:"repo"`
	Subject string `json:"subject"`
	IsMerge bool   `json:"-"`
}

func (s *GitFootprintStore) Day(ctx context.Context, from, to int64) ([]GitDayFootprint, error) {
	if s.err != nil {
		return nil, s.err
	}
	rows, err := s.db.QueryContext(ctx, `SELECT oid, at, repo, subject, is_merge FROM git_commits WHERE at >= ? AND at < ? ORDER BY at DESC, oid`, from, to)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	commits := []GitDayFootprint{}
	for rows.Next() {
		var commit GitDayFootprint
		var isMerge int
		if err := rows.Scan(&commit.OID, &commit.At, &commit.Repo, &commit.Subject, &isMerge); err != nil {
			return nil, err
		}
		commit.IsMerge = isMerge != 0
		commits = append(commits, commit)
	}
	return commits, rows.Err()
}
