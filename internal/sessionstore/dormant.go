package sessmeta

import (
	"context"
	"database/sql"
	"fmt"
	"os"
	"time"

	"github.com/ybz21/Roami/internal/agent"
)

const dormantPredicate = "d.status='dead' AND d.died_reason='host-restart'"

// RecoveryDir prefers the recorded home and falls back to the agent transcript's cwd.
func (r Row) RecoveryDir() string {
	if dir := r.ExistingHome(); dir != "" {
		return dir
	}
	dir := agent.ConversationDirFor(r.AgentKind, r.AgentUUID)
	if isDir(dir) {
		return dir
	}
	return ""
}

// ExistingHome provides the recorded directory for worktree attribution.
func (r Row) ExistingHome() string {
	if dir := r.Dir(); isDir(dir) {
		return dir
	}
	return ""
}

func isDir(dir string) bool {
	if dir == "" {
		return false
	}
	info, err := os.Stat(dir)
	return err == nil && info.IsDir()
}

type DormantSession struct {
	Row
	RecoveryPath string
}

func (s *Store) Dormant() []DormantSession {
	db, err := s.db()
	if err != nil {
		return nil
	}
	rows, err := DormantLedger(context.Background(), db.DB)
	if err != nil {
		return nil
	}
	var sessions []DormantSession
	for _, row := range rows {
		if dir := row.RecoveryDir(); dir != "" {
			sessions = append(sessions, DormantSession{Row: row, RecoveryPath: dir})
		}
	}
	return sessions
}

// DormantLedger reads unrestored restart records across all epochs.
func DormantLedger(ctx context.Context, db *sql.DB) ([]Row, error) {
	rows, err := db.QueryContext(ctx, `SELECT d.id, COALESCE(d.created_at,''), COALESCE(d.initial_cwd,''),
		COALESCE(d.died_at,''), COALESCE(d.label,''), COALESCE(d.home_dir,''),
		COALESCE(d.repo_root,''), COALESCE(d.agent_session_uuid,''), COALESCE(d.agent_kind,''),
		COALESCE(NULLIF(d.backend,''),'tmux'), COALESCE(d.host_instance_id,''), COALESCE(d.boot_id,'')
		FROM sessions d WHERE `+dormantPredicate+`
		AND NOT EXISTS (SELECT 1 FROM sessions r WHERE r.restored_from = d.id)
		ORDER BY COALESCE(d.died_at,d.created_at) DESC, d.id`)
	if err != nil {
		return nil, err
	}
	var candidates []Row
	for rows.Next() {
		r := Row{Status: "dead", DiedReason: "host-restart"}
		if err := rows.Scan(&r.Session, &r.CreatedAt, &r.InitialCwd, &r.DiedAt,
			&r.Label, &r.Home, &r.RepoRoot, &r.AgentUUID, &r.AgentKind,
			&r.Backend, &r.HostInstanceID, &r.BootID); err != nil {
			rows.Close()
			return nil, err
		}
		candidates = append(candidates, r)
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return nil, err
	}

	return candidates, nil
}

// RecordRevival publishes the new row and absorbs a concurrent SetHome placeholder.
func (s *Store) RecordRevival(source Row, session, dir, label string, started time.Time) error {
	db, err := s.db()
	if err != nil {
		return err
	}
	ids := s.IDs
	if ids == nil {
		ids = tmuxNameToID
	}
	tmuxID, epoch := ids()[session], s.epoch()
	if tmuxID == "" || epoch == "" {
		return fmt.Errorf("无法确认恢复会话 %s 的 tmux 标识", session)
	}
	createdAt := started.Format(time.RFC3339)
	now := s.Now().Format(time.RFC3339)
	result, err := db.Exec(`INSERT INTO sessions
		(id,created_by,created_at,last_seen,initial_cwd,home_dir,repo_root,label,
		 agent_kind,restored_from,backend,tmux_id,tmux_epoch)
		VALUES(?,'revive',?,?,?,?,?,?,?,?,'tmux',?,?)
		ON CONFLICT(id) DO UPDATE SET
			created_by=excluded.created_by,
			created_at=excluded.created_at,
			last_seen=COALESCE(NULLIF(sessions.last_seen,''),excluded.last_seen),
			initial_cwd=excluded.initial_cwd,
			home_dir=COALESCE(NULLIF(sessions.home_dir,''),excluded.home_dir),
			repo_root=COALESCE(NULLIF(sessions.repo_root,''),excluded.repo_root),
			label=COALESCE(NULLIF(sessions.label,''),excluded.label),
			agent_kind=COALESCE(NULLIF(sessions.agent_kind,''),excluded.agent_kind),
			restored_from=excluded.restored_from,
			backend=excluded.backend,
			tmux_id=excluded.tmux_id,
			tmux_epoch=excluded.tmux_epoch
		WHERE sessions.created_by='adopt' AND sessions.status='live'
			AND COALESCE(NULLIF(sessions.backend,''),'tmux')='tmux'
			AND COALESCE(sessions.host_instance_id,'')=''
			AND COALESCE(sessions.initial_cwd,'')=''
			AND COALESCE(sessions.parent_id,'')=''
			AND COALESCE(sessions.restored_from,'')=''
			AND julianday(sessions.created_at)>=julianday(excluded.created_at)
			AND (COALESCE(sessions.tmux_id,'')='' OR
				(sessions.tmux_id=excluded.tmux_id AND sessions.tmux_epoch=excluded.tmux_epoch))`,
		session, createdAt, now, dir, dir, source.RepoRoot, label, source.AgentKind,
		source.Session, tmuxID, epoch)
	if err != nil {
		return err
	}
	n, err := result.RowsAffected()
	if err == nil && n != 1 {
		return fmt.Errorf("恢复会话 %s 的台账标识冲突", session)
	}
	return err
}
