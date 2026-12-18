package sessions

import (
	"encoding/json"
	"strconv"
	"strings"
	"time"

	"github.com/ybz21/Roami/internal/api/conversations"
	memrelief "github.com/ybz21/Roami/internal/memguard/relief"
)

// RosterItem 兼容解析 roami session ls --json（数值字段 CLI 可能给字符串）。
type RosterItem struct {
	HostInstanceID string          `json:"hostInstanceId,omitempty"`
	Created        string          `json:"created"`
	Name           string          `json:"name"`
	Label          string          `json:"label"`
	Parent         string          `json:"parent,omitempty"`
	CreatedBy      string          `json:"created_by,omitempty"`
	Attached       json.RawMessage `json:"attached"`
	LastActivity   json.RawMessage `json:"last_activity"`
	// State: live | dormant。dormant = 机器重启带走了，点开即恢复（懒恢复，见 R2 设计稿）。
	State string `json:"state,omitempty"`
	// Mem 此刻吃了多少（cgroup 读数，含子进程全部后代）。休眠会话没有进程，为 nil。
	Mem *MemoryState `json:"mem,omitempty"`
	// Dir/Repo 只有 dormant 会话带：它们没有活跃终端句柄，Annotations 那条归属路走不通，
	// 只能靠台账里记下的目录。少了这一步，重启后所有会话都掉进「散会话」。
	Dir             string `json:"dir,omitempty"`
	Repo            string `json:"repo,omitempty"`
	ProjectID       string `json:"project_id,omitempty"`
	Agent           string `json:"agent,omitempty"`
	Backend         string `json:"backend,omitempty"`
	NativeSessionID string `json:"nativeSessionId,omitempty"`
}

// MemoryState 会话内存画像，原样从 roami session ls --json 透传给前端。
type MemoryState struct {
	Cur         int64            `json:"cur"`
	Peak        int64            `json:"peak,omitempty"`
	Limit       int64            `json:"limit,omitempty"`
	Paused      bool             `json:"paused,omitempty"`
	PauseReason string           `json:"pauseReason,omitempty"`
	Warning     bool             `json:"warning,omitempty"`
	PauseError  bool             `json:"pauseError,omitempty"`
	Relief      *memrelief.State `json:"relief,omitempty"`
}

// Dormant 这个会话是不是「点开才恢复」的休眠会话。
func (s RosterItem) Dormant() bool { return s.State == "dormant" }

// HomeDir 休眠会话记在台账里的归属目录（活会话为空——它们走 Annotations/SessionCwds）。
func (s RosterItem) HomeDir() string {
	if s.Repo != "" {
		return s.Repo
	}
	return s.Dir
}

func ParseRosterInt(r json.RawMessage) int64 {
	s := strings.TrimSpace(string(r))
	if len(s) >= 2 && s[0] == '"' && s[len(s)-1] == '"' {
		s = s[1 : len(s)-1]
	}
	if n, err := strconv.ParseInt(s, 10, 64); err == nil {
		return n
	}
	for _, layout := range []string{time.RFC3339Nano, time.RFC3339} {
		if t, err := time.Parse(layout, s); err == nil {
			return t.Unix()
		}
	}
	return 0
}

func (s RosterItem) identity() string {
	if s.HostInstanceID != "" && s.Name != "" {
		if s.Created != "" {
			return conversations.NativeIdentity(s.HostInstanceID, s.Name) + ":" + s.Created
		}
		return conversations.NativeIdentity(s.HostInstanceID, s.Name)
	}
	return ""
}

func (s RosterItem) activityBaseline() int64 {
	if !s.Dormant() && s.identity() != "" {
		created, _ := strconv.ParseInt(s.Created, 10, 64)
		return created
	}
	return ParseRosterInt(s.LastActivity)
}
