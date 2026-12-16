package session

import (
	"encoding/json"
	"io"
	"os"
	"path/filepath"

	"github.com/ybz21/Roami/internal/memguard/relief"
	"github.com/ybz21/Roami/internal/runtime"
	"github.com/ybz21/Roami/internal/session/store"
)

type sessionInfo struct {
	// Name 会话 id，也是所有 API/WS 的 handle。
	Name string `json:"name"`
	// Label 展示名：用户起的名字，可改、可重复，只用于展示。没设过则回退成会话名。
	Label string `json:"label,omitempty"`
	// ID 可读会话 id（2026-0728-1150-0142）。
	ID             string `json:"id,omitempty"`
	Backend        string `json:"backend,omitempty"`
	HostInstanceID string `json:"hostInstanceId,omitempty"`
	Windows        int    `json:"windows"`
	Created        string `json:"created"`
	Attached       int    `json:"attached"`
	LastActivity   string `json:"last_activity"`
	// State 是会话的「在」与「活」：live = roami-term 中运行中；dormant = 台账里还认得它，
	// 机器重启后点开即恢复。
	State string `json:"state,omitempty"`
	// Agent 这个会话跑的是哪种 agent（claude / codex 等），空 = 不是 agent 会话。
	Agent string `json:"agent,omitempty"`
	// Resumable 休眠会话点开后能不能连对话一起接回（有 agent 对话 id）。
	Resumable bool `json:"resumable,omitempty"`
	// Dir 归属目录。
	Dir string `json:"dir,omitempty"`
	// Repo 所属仓库根，建会话时落进台账。
	Repo string `json:"repo,omitempty"`
	// ProjectID 所属项目 ID（来自 sessions.project_id）。
	ProjectID string `json:"project_id,omitempty"`
	// Mem 这个会话此刻吃了多少（字节）。休眠会话没有进程，恒为 nil。
	Mem *memInfo `json:"mem,omitempty"`
	// 平铺与树形列表共用父子关系，供客户端按真实来历组织会话。
	Parent    string `json:"parent,omitempty"`
	CreatedBy string `json:"created_by,omitempty"`
}

// memInfo 会话内存画像。Limit=0 表示没设上限（护栏关掉或装不上）。
type memInfo struct {
	Cur         int64            `json:"cur"`
	Peak        int64            `json:"peak,omitempty"`
	Limit       int64            `json:"limit,omitempty"`
	Paused      bool             `json:"paused,omitempty"`
	PauseReason string           `json:"pauseReason,omitempty"`
	Warning     bool             `json:"warning,omitempty"`
	PauseError  bool             `json:"pauseError,omitempty"`
	Relief      *memrelief.State `json:"relief,omitempty"`
}

type infoJSON struct {
	Version  string `json:"version"`
	Host     string `json:"host"`
	DataDir  string `json:"data_dir"`
	Sessions int    `json:"sessions"`
	Groups   int    `json:"groups"`
}

func ListJSON(meta *sessmeta.Store, exclude map[string]bool, w io.Writer) error {
	return json.NewEncoder(w).Encode(Collect(meta, exclude))
}

func InfoJSON(rt runtime.Runtime, version string, sessions int, w io.Writer) error {
	matches, _ := filepath.Glob(filepath.Join(rt.GroupsDir, "*.group"))
	return json.NewEncoder(w).Encode(infoJSON{
		Version:  version,
		Host:     "roami-term",
		DataDir:  rt.DataDir,
		Sessions: sessions,
		Groups:   len(matches),
	})
}

func IsTerminal() bool {
	info, err := os.Stdout.Stat()
	return err == nil && info.Mode()&os.ModeCharDevice != 0
}

// Session is the structured list result used by both public adapters.
type Session = sessionInfo
