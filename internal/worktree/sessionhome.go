package worktree

import (
	"context"
	"database/sql"
	"encoding/json"
	"log"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"github.com/ybz21/Roami/internal/metadb"
	"github.com/ybz21/Roami/internal/session/store"
)

// homeRow 一个会话的归属。Name 只是名字快照（排障 + v1 文件认领），不参与判定。
type homeRow struct {
	Home string `json:"home"`
	Name string `json:"name,omitempty"`
	// Epoch 是钉下这一行时的 tmux server 代次。名字规则（见 pin）只能在名字取得到
	// 的时候判换代；epoch 对不上就是直接证据，补住那个洞。
	Epoch string `json:"epoch,omitempty"`
}

type homeFile struct {
	V     int                `json:"v"`
	Homes map[string]homeRow `json:"homes"` // tmux session_id → 归属
}

type homeStore struct {
	mu   sync.Mutex
	path string             // 空 = 只在内存里（测试）
	db   *metadb.DB         // 直连时的真相源（session_homes 表）
	m    map[string]homeRow // session_id → 归属
	// legacy v1 文件（会话名 → 归属目录）：首次见到同名会话时认领一次，认领完丢弃。
	legacy map[string]string
	// pending 建会话时 tmux 还问不出 session_id（极少见）→ 先按名字挂着，
	// 下次 sighting 转正。绑定不丢是硬要求：钉错/钉丢都会让会话掉出项目。
	pending map[string]string
}

// newHomeStore 建归属存储。db 直连可用时以库为准；db 为 nil（或降级）时退回
// session-homes.json；dataDir 也为空则纯内存——测试靠这条路验语义，别去掉。
func newHomeStore(dataDir string, db *metadb.DB) *homeStore {
	h := &homeStore{m: map[string]homeRow{}, legacy: map[string]string{}, pending: map[string]string{}, db: db}
	if db.OK() {
		h.loadDB()
		return h
	}
	if dataDir == "" {
		return h
	}
	h.path = filepath.Join(dataDir, "session-homes.json")
	b, err := os.ReadFile(h.path)
	if err != nil {
		return h
	}
	var f homeFile
	if json.Unmarshal(b, &f) == nil && f.Homes != nil {
		h.m = f.Homes
		return h
	}
	var v1 map[string]string // v1：{会话名: 归属目录}
	if json.Unmarshal(b, &v1) == nil {
		h.legacy = v1
	}
	return h
}

// save 落盘（调用方须持锁）：tmp + rename 原子替换。写失败只丢钉死关系，下次重钉。
func (h *homeStore) save() {
	if h.db.OK() {
		h.saveDB()
		return
	}
	if h.path == "" {
		return
	}
	b, err := json.MarshalIndent(homeFile{V: 2, Homes: h.m}, "", "  ")
	if err != nil {
		return
	}
	tmp := h.path + ".tmp"
	if os.WriteFile(tmp, b, 0o644) == nil {
		_ = os.Rename(tmp, h.path)
	}
}

// loadDB / saveDB 是 session_homes 表这一端。
//
// 这张表装的是**运行时绑定**：键是 tmux `$N`，pane 一死就收敛，换代即作废。
// 台账那一半（键是持久会话 id、会话死了也要留）在 sessions.home_dir 里，由 CLI 写
// ——两边分工不同，别混为一谈。
func (h *homeStore) loadDB() {
	rows, err := h.db.Query(`SELECT tmux_id, IFNULL(name,''), home, IFNULL(epoch,'') FROM session_homes`)
	if err != nil {
		return
	}
	defer rows.Close()
	for rows.Next() {
		var id, name, home, epoch string
		if rows.Scan(&id, &name, &home, &epoch) == nil && id != "" {
			h.m[id] = homeRow{Home: home, Name: name, Epoch: epoch}
		}
	}
}

func (h *homeStore) saveDB() {
	err := h.db.Tx(func(tx *sql.Tx) error {
		keep := make([]any, 0, len(h.m))
		for id, row := range h.m {
			if _, err := tx.Exec(`INSERT INTO session_homes(tmux_id,epoch,name,home,pinned_at)
				VALUES(?,NULLIF(?,''),?,?,?)
				ON CONFLICT(tmux_id) DO UPDATE SET epoch=excluded.epoch,
					name=excluded.name, home=excluded.home`,
				id, row.Epoch, row.Name, row.Home, time.Now().Unix()); err != nil {
				return err
			}
			keep = append(keep, id)
		}
		if len(keep) == 0 {
			_, err := tx.Exec(`DELETE FROM session_homes`)
			return err
		}
		ph := strings.TrimSuffix(strings.Repeat("?,", len(keep)), ",")
		_, err := tx.Exec(`DELETE FROM session_homes WHERE tmux_id NOT IN (`+ph+`)`, keep...)
		return err
	})
	if err != nil {
		log.Printf("会话归属写库失败: %v", err)
	}
}

// pin 首次见到即钉死并返回 home；已钉死则原样返回（cwd 漂移不改归属）。
// 顺序：已有 > 建会话时的显式绑定(pending) > v1 老文件认领 > 当前 cwd。
func (h *homeStore) pin(sessID, name, cwd string) string {
	if sessID == "" {
		return ""
	}
	h.mu.Lock()
	defer h.mu.Unlock()
	// 同一个 `$N` 上换了会话名 = tmux server 换代后把 `$N` 重新发给了**另一个**会话
	// （会话名就是持久 id，活着的时候不会变）。这种残行不能继承：不然重启后建的第一个
	// 会话会拿到上一代某个会话的归属目录，静悄悄归错项目。当作没钉过，重钉一次。
	//
	// epoch 是第二道判据，补住名字规则的洞：名字取不到（name==""）时，光看名字
	// 分不出「同一个会话」和「换代复用」，而 epoch 对不上就是直接证据。
	ep := ""
	if row, ok := h.m[sessID]; ok && sameSession(row, name, ep) {
		if row.Name == "" && name != "" {
			row.Name = name
			row.Epoch = ep
			h.m[sessID] = row
			h.save()
		}
		return row.Home
	}
	home := cwd
	if d, ok := h.pending[name]; ok && d != "" {
		home = d
	} else if d, ok := h.legacy[name]; ok && d != "" {
		home = d
	}
	if home == "" {
		return ""
	}
	delete(h.pending, name)
	delete(h.legacy, name)
	h.m[sessID] = homeRow{Home: home, Name: name, Epoch: ep}
	h.save()
	return home
}

// sameSession 判断这一行还是不是同一个会话。名字能取到就按名字（会话名是持久 id，
// 活着不会变）；取不到就靠 epoch。两者都无从判断时保守认为是同一个——
// 宁可偶尔多留一次归属，也不要把活会话的归属抹掉。
func sameSession(row homeRow, name, epoch string) bool {
	if name != "" && row.Name != "" {
		return row.Name == name
	}
	if epoch != "" && row.Epoch != "" {
		return row.Epoch == epoch
	}
	return true
}

// bind 显式绑定（创建会话时就知道它属于哪个目录）：覆盖旧值，且早于任何 pane 采样，
// 免得「建好 5s 内就 cd 走」把归属钉错。问不出 session_id 时按名字挂起，下次转正。
func (h *homeStore) bind(sessID, name, dir string) {
	if dir == "" {
		return
	}
	h.mu.Lock()
	defer h.mu.Unlock()
	if sessID == "" {
		if name == "" || h.pending[name] == dir {
			return
		}
		h.pending[name] = dir
		return
	}
	if row, ok := h.m[sessID]; ok && row.Home == dir && row.Name == name {
		return
	}
	delete(h.pending, name)
	h.m[sessID] = homeRow{Home: dir, Name: name, Epoch: ""}
	h.save()
}

func (h *homeStore) get(sessID string) string {
	h.mu.Lock()
	defer h.mu.Unlock()
	return h.m[sessID].Home
}

// byName 按会话名找归属（供只知道名字的调用方：fork 继承父归属、kill 清理）。
// 名字不是身份，只在 id 问不出来时兜底：命中多个同名（不可能同时存在）取任一。
func (h *homeStore) byName(name string) (string, string) {
	h.mu.Lock()
	defer h.mu.Unlock()
	for sessID, row := range h.m {
		if row.Name == name {
			return sessID, row.Home
		}
	}
	if d, ok := h.pending[name]; ok {
		return "", d
	}
	return "", h.legacy[name]
}

// reconcile 收敛残行：alive 之外的会话删除（裸 tmux kill-session 绕过 API 也能清干净）。
// alive 为空（tmux 读失败）时不动——宁可留残行，也不能把活会话的归属抹掉。
func (h *homeStore) reconcile(alive map[string]bool) {
	if len(alive) == 0 {
		return
	}
	h.mu.Lock()
	defer h.mu.Unlock()
	changed := false
	for sessID := range h.m {
		if !alive[sessID] {
			delete(h.m, sessID)
			changed = true
		}
	}
	if changed {
		h.save()
	}
}

func (h *homeStore) checkUnobservedLegacyHome(ctx context.Context, path string) error {
	if !h.db.OK() {
		return nil
	}
	rows, err := h.db.SQL().QueryContext(ctx, `SELECT COALESCE(NULLIF(home_dir,''),initial_cwd,'')
		FROM sessions WHERE status='live' AND COALESCE(backend,'tmux') IN ('','tmux')`)
	if err != nil {
		return err
	}
	defer rows.Close()
	for rows.Next() {
		var home string
		if err := rows.Scan(&home); err != nil {
			return err
		}
		if home != "" && underPath(canonical(home), path) {
			return errf("WORKTREE_SESSIONS_UNKNOWN", "cannot verify that the prior session released this worktree")
		}
	}
	return rows.Err()
}

// dormantHomes projects only recorded homes because close operations use these annotations.
func (h *homeStore) dormantHomes(ctx context.Context) []sessionHome {
	if !h.db.OK() {
		return nil
	}
	rows, err := sessmeta.DormantLedger(ctx, h.db.SQL())
	if err != nil {
		return nil
	}
	homes := make([]sessionHome, 0, len(rows))
	for _, row := range rows {
		if home := row.ExistingHome(); home != "" {
			homes = append(homes, sessionHome{Name: row.Session, Home: canonical(home), Dormant: true})
		}
	}
	return homes
}

// ── Service 外部接口 ──────────────────────────────────────

// sessionHome 一个会话的身份三元组：tmux session_id（内部键）+ 名字（对外 handle）+ 归属目录。
type sessionHome struct {
	ID   string
	Name string
	Home string
	// Dormant 这个会话只存在于台账里：机器重启带走了 tmux 那一半，点开即恢复。
	// 归属照常算（目录一直记着），但它没有 pane、没有进程。
	Dormant bool
}

func (s *Service) SessionID(name string) string {
	for _, home := range s.nativeHomes(context.Background()) {
		if home.Name == name {
			return home.ID
		}
	}
	return ""
}

func (s *Service) SessionNameByID(id string) string {
	for _, home := range s.nativeHomes(context.Background()) {
		if home.ID == id {
			return home.Name
		}
	}
	return ""
}

func (s *Service) BindSessionHome(session, dir string) {
	if dir != "" {
		s.homes.bind("", session, canonical(dir))
	}
}

func (s *Service) SessionHome(session string) string {
	for _, home := range s.nativeHomes(context.Background()) {
		if home.Name == session {
			return home.Home
		}
	}
	_, home := s.homes.byName(session)
	return home
}

// sessionHomes 返回全部活会话的归属：已钉死的照旧，没钉过的按当前 pane（活动 pane
// 优先）钉一次；顺带收敛死会话残行。这是 session 归属的唯一入口，
// Annotations / SessionCwds / worktree 会话 join / ListAll 全部走它。
func (s *Service) sessionHomes(ctx context.Context) []sessionHome {
	if homes, ok := ctx.Value(sessionHomesKey{}).([]sessionHome); ok {
		return homes
	}
	live := s.nativeHomes(ctx)
	dormant := s.homes.dormantHomes(ctx)
	if len(dormant) == 0 {
		return live
	}
	names := make(map[string]bool, len(live))
	for _, home := range live {
		names[home.Name] = true
	}
	for _, home := range dormant {
		if !names[home.Name] {
			live = append(live, home)
		}
	}
	return live
}

// homePanes 把归属拍回 pane 列表，让既有的「按 cwd 最长前缀归属」逻辑原样复用：
// 每会话一条、Active=true（home 就是它的归属，无歧义）。
func homePanes(homes []sessionHome) []pane {
	out := make([]pane, 0, len(homes))
	for _, h := range homes {
		out = append(out, pane{ID: h.ID, Session: h.Name, Active: true, Cwd: h.Home, Dormant: h.Dormant})
	}
	return out
}
