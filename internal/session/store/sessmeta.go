// Package sessmeta 是通用 SessionMeta 数据层：meta.db 的 sessions 表。
// 只存「创建关系」等通用信息（parent/created_by/created_at/initial_cwd），
// 不存 worktree 字段——session↔worktree 归属由上层现算。
// parent 即 subSession 的 PPID：终端宿主会话表保持平坦，树是本表的投影。
//
// 主键是**持久会话 id**（2026-0728-1150-xxxx）：不可变、跨宿主重启唯一且永不复用。
// **会话死了不删行，只置 `status='dead'`。** 会话历史（在哪个目录、谁建的、日志
// 在哪）是用户数据，行数由 Prune 按保留条数收口。
package sessmeta

import (
	"database/sql"
	"fmt"
	"path/filepath"
	"sort"
	"time"

	"github.com/ybz21/Roami/internal/storage"
)

type Store struct {
	HomeDir string
	// DataDir 是旧 JSON 台账所在目录（ROAM_DATA 可与 HomeDir 不同）。
	DataDir string
	Now     func() time.Time
	// MemStat 给一个会话名，返回它的峰值内存（字节）与 cgroup OOM 次数。
	MemStat func(session string) (peakRSS, oomKills int64, ok bool)
}

// Row 一行会话元数据。Session/Parent 都是持久会话 id。
type Row struct {
	Session        string `json:"session"`
	Parent         string `json:"parent,omitempty"`
	CreatedBy      string `json:"created_by,omitempty"`
	CreatedAt      string `json:"created_at,omitempty"`
	InitialCwd     string `json:"initial_cwd,omitempty"`
	Status         string `json:"status,omitempty"`           // live | dead
	DiedAt         string `json:"died_at,omitempty"`          //
	DiedReason     string `json:"died_reason,omitempty"`      // killed | host-restart
	Label          string `json:"label,omitempty"`            // 展示名快照
	Home           string `json:"home,omitempty"`             // 归属目录
	RepoRoot       string `json:"repo_root,omitempty"`        // 所属仓库根（建会话时算好的）
	ProjectID      string `json:"project_id,omitempty"`       // 所属项目 ID（建会话或首次归属时落库）
	AgentUUID      string `json:"agent_uuid,omitempty"`       // agent 那一侧的对话 id
	AgentKind      string `json:"agent_kind,omitempty"`       // claude | codex 等：恢复时敲哪个命令
	LastSeen       string `json:"last_seen,omitempty"`        // 最后一次被对账看见（host-restart 的 died_at 取它）
	Backend        string `json:"backend,omitempty"`          // native
	HostInstanceID string `json:"host_instance_id,omitempty"` // 原生宿主实例 ID（用于分宿主对账）
	BootID         string `json:"boot_id,omitempty"`          // 机器启动批次（多宿主重启休眠聚合）
}

// DisplayLabel 这一行该显示成什么名字。
func (r Row) DisplayLabel() string {
	if r.Label != "" && r.Label != r.Session {
		return r.Label
	}
	if dir := r.Dir(); dir != "" {
		return filepath.Base(dir)
	}
	return r.Session
}

// Dir 会话的归属目录：钉死的 home 优先，退回建会话时的 cwd。
func (r Row) Dir() string {
	if r.Home != "" {
		return r.Home
	}
	return r.InitialCwd
}

func New(homeDir string) *Store { return &Store{HomeDir: homeDir, Now: time.Now} }

func (s *Store) path() string {
	p, _ := storage.ResolvePaths(s.HomeDir, s.DataDir)
	return p.MainPath()
}

func (s *Store) db() (*storage.DB, error) {
	return storage.Open(s.HomeDir, storage.Options{DataDir: s.DataDir, Now: s.Now})
}

// Put 落一行会话元数据（按持久 id 覆盖）。
func (s *Store) Put(r Row) error {
	if r.Session == "" {
		return fmt.Errorf("sessmeta: 会话名为空")
	}
	db, err := s.db()
	if err != nil {
		return err
	}
	if r.CreatedAt == "" {
		r.CreatedAt = s.Now().Format(time.RFC3339)
	}
	backend := r.Backend
	if backend == "" {
		backend = "native"
	}
	// 显式列 upsert，不能用 INSERT OR REPLACE：避免把别处写入的 home_dir / repo_root / label 抹成 NULL。
	_, err = db.Exec(`INSERT INTO sessions
		(id,parent_id,created_by,created_at,initial_cwd,status,died_at,died_reason,backend,host_instance_id,boot_id,project_id,label)
		VALUES(?,?,?,?,?,'live',NULL,NULL,?,NULLIF(?,''),NULLIF(?,''),NULLIF(?,''),NULLIF(?,''))
		ON CONFLICT(id) DO UPDATE SET
			parent_id=excluded.parent_id,
			created_by=excluded.created_by,
			created_at=excluded.created_at,
			initial_cwd=excluded.initial_cwd,
			status='live', died_at=NULL, died_reason=NULL,
			backend=excluded.backend, host_instance_id=excluded.host_instance_id, boot_id=excluded.boot_id,
			project_id=COALESCE(NULLIF(excluded.project_id,''), project_id),
			label=COALESCE(NULLIF(label,''),excluded.label)`,
		r.Session, nullable(r.Parent), r.CreatedBy, r.CreatedAt, r.InitialCwd,
		backend, r.HostInstanceID, r.BootID, r.ProjectID, r.Label)
	return err
}

// SetProject records the owning project ID on a session row without clobbering other fields.
func (s *Store) SetProject(session, projectID string) error {
	if session == "" || projectID == "" {
		return nil
	}
	db, err := s.db()
	if err != nil {
		return err
	}
	_, err = db.Exec(`INSERT INTO sessions(id,created_by,created_at,project_id,backend)
		VALUES(?,'adopt',?,?,'native')
		ON CONFLICT(id) DO UPDATE SET project_id=excluded.project_id`,
		session, s.Now().Format(time.RFC3339), projectID)
	return err
}

// SetHome 记会话的归属目录台账事实（键是持久会话 id，会话死了也要留着）。
func (s *Store) SetHome(session, home, repoRoot string) error {
	if session == "" {
		return fmt.Errorf("sessmeta: 会话名为空")
	}
	db, err := s.db()
	if err != nil {
		return err
	}
	_, err = db.Exec(`INSERT INTO sessions(id,created_by,created_at,home_dir,repo_root,backend)
		VALUES(?,'adopt',?,NULLIF(?,''),NULLIF(?,''),'native')
		ON CONFLICT(id) DO UPDATE SET
			home_dir=COALESCE(NULLIF(excluded.home_dir,''), home_dir),
			repo_root=COALESCE(NULLIF(excluded.repo_root,''), repo_root)`,
		session, s.Now().Format(time.RFC3339), home, repoRoot)
	if err != nil {
		return err
	}
	// Best-effort project_id backfill for CLI-created sessions when the projects table is present.
	if storage.HasTable(db.DB, "projects") {
		_, _ = db.Exec(`UPDATE sessions
			SET project_id = COALESCE(
				(SELECT p.id FROM projects p WHERE ? <> '' AND p.dir = ? LIMIT 1),
				(SELECT p.id FROM projects p
				 WHERE ? <> '' AND (? = p.dir OR substr(?, 1, length(rtrim(p.dir, '/')) + 1) = rtrim(p.dir, '/') || '/')
				 ORDER BY length(p.dir) DESC LIMIT 1)
			)
			WHERE id=? AND IFNULL(project_id,'')=''`,
			repoRoot, repoRoot, home, home, home, session)
	}
	return nil
}

// SetLabel 记展示名快照。
func (s *Store) SetLabel(session, label string) error {
	if session == "" || label == "" {
		return nil
	}
	db, err := s.db()
	if err != nil {
		return err
	}
	_, err = db.Exec(`UPDATE sessions SET label=? WHERE id=?`, label, session)
	return err
}

// Get 读单个会话的台账行（活的死的都能读）。
func (s *Store) Get(session string) (Row, bool) {
	row, err := s.Lookup(session)
	return row, err == nil
}

func (s *Store) Lookup(session string) (Row, error) {
	if session == "" {
		return Row{}, sql.ErrNoRows
	}
	db, err := s.db()
	if err != nil {
		return Row{}, err
	}
	r := Row{Session: session}
	err = db.QueryRow(`SELECT IFNULL(parent_id,''), IFNULL(created_by,''), IFNULL(created_at,''),
		IFNULL(initial_cwd,''), status, IFNULL(died_at,''), IFNULL(died_reason,''),
		IFNULL(label,''), IFNULL(home_dir,''), IFNULL(repo_root,''), IFNULL(project_id,''), IFNULL(agent_session_uuid,''),
		IFNULL(agent_kind,''), IFNULL(NULLIF(backend,''),'native'), IFNULL(host_instance_id,''), IFNULL(boot_id,'')
		FROM sessions WHERE id=?`, session).
		Scan(&r.Parent, &r.CreatedBy, &r.CreatedAt, &r.InitialCwd, &r.Status,
			&r.DiedAt, &r.DiedReason, &r.Label, &r.Home, &r.RepoRoot, &r.ProjectID, &r.AgentUUID, &r.AgentKind,
			&r.Backend, &r.HostInstanceID, &r.BootID)
	if r.Backend == "" {
		r.Backend = "native"
	}
	return r, err
}

// SetRestoredFrom 记「这个会话是谁重开出来的」。
func (s *Store) SetRestoredFrom(session, from string) error {
	if session == "" || from == "" {
		return nil
	}
	db, err := s.db()
	if err != nil {
		return err
	}
	_, err = db.Exec(`UPDATE sessions SET restored_from=? WHERE id=?`, from, session)
	return err
}

// SetAgentSession 记 agent 那一侧的对话 id（只记一次，不覆盖）。
func (s *Store) SetAgentSession(session, uuid string) error {
	if session == "" || uuid == "" {
		return nil
	}
	db, err := s.db()
	if err != nil {
		return err
	}
	_, err = db.Exec(`UPDATE sessions SET agent_session_uuid=?
		WHERE id=? AND IFNULL(agent_session_uuid,'')=''`, uuid, session)
	return err
}

// SetParent 设置/清空 parent；设置前做环检测（沿新父链上溯不得遇到 child）。
func (s *Store) SetParent(child, parent string) error {
	if child == "" {
		return fmt.Errorf("sessmeta: 会话名为空")
	}
	db, err := s.db()
	if err != nil {
		return err
	}
	for cur, depth := parent, 0; cur != "" && depth < 100; depth++ {
		if cur == child {
			return fmt.Errorf("parent cycle: %s is an ancestor of itself", child)
		}
		var next sql.NullString
		if err := db.QueryRow(`SELECT parent_id FROM sessions WHERE id=?`, cur).Scan(&next); err != nil {
			break
		}
		cur = next.String
	}
	_, err = db.Exec(`INSERT INTO sessions(id,parent_id,created_by,created_at,backend) VALUES(?,?,'adopt',?,'native')
		ON CONFLICT(id) DO UPDATE SET parent_id=excluded.parent_id`,
		child, nullable(parent), s.Now().Format(time.RFC3339))
	return err
}

// Parent 返回会话的父会话 id（无记录/无父返回空串）。
func (s *Store) Parent(session string) string {
	if session == "" {
		return ""
	}
	db, err := s.db()
	if err != nil {
		return ""
	}
	var pid sql.NullString
	if db.QueryRow(`SELECT parent_id FROM sessions WHERE id=?`, session).Scan(&pid) != nil {
		return ""
	}
	return pid.String
}

// Children 返回 still alive 的直接子会话 id。
func (s *Store) Children(parent string) []string {
	if parent == "" {
		return nil
	}
	db, err := s.db()
	if err != nil {
		return nil
	}
	rows, err := db.Query(`SELECT id FROM sessions WHERE parent_id=? AND status='live'`, parent)
	if err != nil {
		return nil
	}
	defer rows.Close()
	var out []string
	for rows.Next() {
		var cid string
		if rows.Scan(&cid) == nil && cid != "" {
			out = append(out, cid)
		}
	}
	sort.Strings(out)
	return out
}

// Lineage reads recorded live relationships.
func (s *Store) Lineage() map[string]Row {
	db, err := s.db()
	if err != nil {
		return nil
	}
	rows, err := db.Query(`SELECT id, IFNULL(parent_id,''), IFNULL(created_by,''),
		IFNULL(created_at,''), IFNULL(initial_cwd,''), IFNULL(home_dir,''), IFNULL(repo_root,''), IFNULL(project_id,'')
		FROM sessions WHERE status='live'`)
	if err != nil {
		return nil
	}
	out := map[string]Row{}
	for rows.Next() {
		var r Row
		if rows.Scan(&r.Session, &r.Parent, &r.CreatedBy, &r.CreatedAt, &r.InitialCwd, &r.Home, &r.RepoRoot, &r.ProjectID) == nil {
			out[r.Session] = r
		}
	}
	rows.Close()
	return out
}

// All returns recorded live rows, clearing parent links to dead recorded rows.
func (s *Store) All() map[string]Row {
	out := s.Lineage()
	if len(out) == 0 {
		return out
	}
	db, err := s.db()
	if err != nil {
		return out
	}
	dead := map[string]bool{}
	rows, err := db.Query(`SELECT id FROM sessions WHERE status='dead'`)
	if err == nil {
		for rows.Next() {
			var id string
			if rows.Scan(&id) == nil && id != "" {
				dead[id] = true
			}
		}
		rows.Close()
	}
	for name, r := range out {
		if r.Parent != "" && dead[r.Parent] {
			r.Parent = ""
			out[name] = r
		}
	}
	return out
}

// History 返回已结束的会话，新的在前（limit<=0 表示不限）。
func (s *Store) History(limit int) []Row {
	db, err := s.db()
	if err != nil {
		return nil
	}
	q := `SELECT id, IFNULL(parent_id,''), IFNULL(created_by,''), IFNULL(created_at,''),
		IFNULL(initial_cwd,''), IFNULL(died_at,''), IFNULL(died_reason,''),
		IFNULL(label,''), IFNULL(home_dir,''), IFNULL(repo_root,''), IFNULL(project_id,''), IFNULL(agent_session_uuid,'')
		FROM sessions WHERE status='dead' ORDER BY IFNULL(died_at,created_at) DESC`
	args := []any{}
	if limit > 0 {
		q += ` LIMIT ?`
		args = append(args, limit)
	}
	rows, err := db.Query(q, args...)
	if err != nil {
		return nil
	}
	defer rows.Close()
	var out []Row
	for rows.Next() {
		r := Row{Status: "dead"}
		if rows.Scan(&r.Session, &r.Parent, &r.CreatedBy, &r.CreatedAt, &r.InitialCwd,
			&r.DiedAt, &r.DiedReason, &r.Label, &r.Home, &r.RepoRoot, &r.ProjectID, &r.AgentUUID) == nil {
			out = append(out, r)
		}
	}
	return out
}

// RestoredAs returns the most recent successor of a historical session.
func (s *Store) RestoredAs(dormant string) (string, error) {
	db, err := s.db()
	if err != nil {
		return "", err
	}
	var id string
	err = db.QueryRow(`SELECT id FROM sessions WHERE restored_from=?
		ORDER BY IFNULL(created_at,'') DESC, rowid DESC LIMIT 1`, dormant).Scan(&id)
	if err == sql.ErrNoRows {
		err = nil
	}
	return id, err
}

// SetAgentKind 记这个会话跑的是哪种 agent（只记一次不覆盖）。
func (s *Store) SetAgentKind(session, kind string) error {
	if session == "" || kind == "" {
		return nil
	}
	db, err := s.db()
	if err != nil {
		return err
	}
	_, err = db.Exec(`UPDATE sessions SET agent_kind=?
		WHERE id=? AND IFNULL(agent_kind,'')=''`, kind, session)
	return err
}

// LiveByBackend returns all live ledger rows owned by the given runtime backend.
func (s *Store) LiveByBackend(backend string) []Row {
	if backend == "" {
		return nil
	}
	db, err := s.db()
	if err != nil {
		return nil
	}
	rows, err := db.Query(`SELECT id, IFNULL(parent_id,''), IFNULL(created_by,''), IFNULL(created_at,''),
		IFNULL(initial_cwd,''), status, IFNULL(label,''), IFNULL(home_dir,''), IFNULL(repo_root,''),
		IFNULL(project_id,''), IFNULL(agent_session_uuid,''), IFNULL(agent_kind,''),
		IFNULL(NULLIF(backend,''),'native'), IFNULL(host_instance_id,''), IFNULL(boot_id,'')
		FROM sessions WHERE status='live' AND IFNULL(NULLIF(backend,''),'native')=?`, backend)
	if err != nil {
		return nil
	}
	defer rows.Close()
	var out []Row
	for rows.Next() {
		var r Row
		if rows.Scan(&r.Session, &r.Parent, &r.CreatedBy, &r.CreatedAt, &r.InitialCwd, &r.Status,
			&r.Label, &r.Home, &r.RepoRoot, &r.ProjectID, &r.AgentUUID, &r.AgentKind,
			&r.Backend, &r.HostInstanceID, &r.BootID) == nil && r.Session != "" {
			out = append(out, r)
		}
	}
	return out
}

// OnRename moves the primary key and parent references when migrating a session ID.
func (s *Store) OnRename(old, neu string) error {
	if old == "" || neu == "" || old == neu {
		return nil
	}
	db, err := s.db()
	if err != nil {
		return err
	}
	tx, err := db.Begin()
	if err != nil {
		return err
	}
	defer tx.Rollback()
	if _, err := tx.Exec(`UPDATE sessions SET id=? WHERE id=?`, neu, old); err != nil {
		return err
	}
	if _, err := tx.Exec(`UPDATE sessions SET parent_id=? WHERE parent_id=?`, neu, old); err != nil {
		return err
	}
	return tx.Commit()
}

// OnKill 会话被杀：置 dead，不删行；已标为 host-restart 的休眠行也一并收敛为 killed。
func (s *Store) OnKill(session string) error {
	if session == "" {
		return nil
	}
	db, err := s.db()
	if err != nil {
		return err
	}
	_, err = db.Exec(`UPDATE sessions
		SET status='dead',
			died_at=CASE WHEN status='live' OR IFNULL(died_at,'')='' THEN ? ELSE died_at END,
			died_reason='killed'
		WHERE id=? AND (status='live' OR (status='dead' AND died_reason='host-restart'))`,
		s.Now().Format(time.RFC3339), session)
	return err
}

// ReconcileHost reconciles only the (backend, hostInstanceID) shard so an unreachable or
// draining host never marks live sessions on another host as dead.
func (s *Store) ReconcileHost(backend, hostInstanceID string, alive map[string]bool) {
	if backend == "" {
		backend = "native"
	}
	db, err := s.db()
	if err != nil {
		return
	}
	now := s.Now().Format(time.RFC3339)
	for id := range alive {
		_, _ = db.Exec(`UPDATE sessions SET last_seen=? WHERE id=? AND status='live' AND IFNULL(NULLIF(backend,''),'native')=? AND IFNULL(host_instance_id,'')=?`,
			now, id, backend, hostInstanceID)
	}
	rows, err := db.Query(`SELECT id FROM sessions WHERE status='live' AND IFNULL(NULLIF(backend,''),'native')=? AND IFNULL(host_instance_id,'')=?`,
		backend, hostInstanceID)
	if err != nil {
		return
	}
	var dead []string
	for rows.Next() {
		var id string
		if rows.Scan(&id) == nil && !alive[id] {
			dead = append(dead, id)
		}
	}
	rows.Close()
	for _, id := range dead {
		_, _ = db.Exec(`UPDATE sessions SET status='dead', died_at=?, died_reason='killed' WHERE id=?`, now, id)
	}
}

// LiveHostIDs returns distinct non-empty host_instance_id values that still have live rows.
func (s *Store) LiveHostIDs(backend string) ([]string, error) {
	if backend == "" {
		backend = "native"
	}
	db, err := s.db()
	if err != nil {
		return nil, err
	}
	rows, err := db.Query(`SELECT DISTINCT host_instance_id FROM sessions
		WHERE status='live' AND IFNULL(NULLIF(backend,''),'native')=? AND IFNULL(host_instance_id,'')<>''`, backend)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var ids []string
	for rows.Next() {
		var id string
		if err := rows.Scan(&id); err != nil {
			return nil, err
		}
		ids = append(ids, id)
	}
	return ids, rows.Err()
}

// ReconcileHostGone marks all live sessions owned by one confirmed-gone host shard as host-restart,
// tagging them with bootID for diagnostics.
func (s *Store) ReconcileHostGone(backend, hostInstanceID, bootID string) {
	if backend == "" {
		backend = "native"
	}
	db, err := s.db()
	if err != nil {
		return
	}
	now := s.Now().Format(time.RFC3339)
	_, _ = db.Exec(`UPDATE sessions SET status='dead', died_reason='host-restart',
		boot_id=CASE WHEN ?<>'' THEN ? ELSE boot_id END,
		died_at=CASE WHEN IFNULL(last_seen,'')<>'' THEN last_seen ELSE ? END
		WHERE status='live' AND IFNULL(NULLIF(backend,''),'native')=? AND IFNULL(host_instance_id,'')=?`,
		bootID, bootID, now, backend, hostInstanceID)
}

// ReconcileHostRestartAlive clears stale host-restart tombstones for sessions currently
// confirmed alive on the exact same (backend, hostInstanceID) shard.
func (s *Store) ReconcileHostRestartAlive(backend, hostInstanceID string, aliveIDs []string) {
	if len(aliveIDs) == 0 || hostInstanceID == "" {
		return
	}
	if backend == "" {
		backend = "native"
	}
	db, err := s.db()
	if err != nil {
		return
	}
	now := s.Now().Format(time.RFC3339)
	for _, id := range aliveIDs {
		_, _ = db.Exec(`UPDATE sessions SET status='live', died_at=NULL, died_reason=NULL, last_seen=?
			WHERE id=? AND status='dead' AND died_reason='host-restart'
			AND IFNULL(NULLIF(backend,''),'native')=? AND IFNULL(host_instance_id,'')=?`,
			now, id, backend, hostInstanceID)
	}
}

func nullable(s string) any {
	if s == "" {
		return nil
	}
	return s
}
