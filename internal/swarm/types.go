// Package swarm implements the Go-native minimal Swarm collaboration kernel.
// Each Swarm owns an isolated SQLite database under ~/.roami/swarms/<swarm_id>/swarm.db
// while a lightweight catalog tracks active Swarms globally.
package swarm

import (
	"errors"
	"fmt"
	"strings"
)

var (
	ErrInvalid       = errors.New("SWARM_INVALID_INPUT")
	ErrNotFound      = errors.New("SWARM_NOT_FOUND")
	ErrMemberMissing = errors.New("MEMBER_NOT_FOUND")
	ErrTaskMissing   = errors.New("TASK_NOT_FOUND")
	ErrCronMissing   = errors.New("CRON_NOT_FOUND")
	ErrConflict      = errors.New("MEMBER_NAME_TAKEN")
	ErrScopeMismatch = errors.New("SWARM_SCOPE_MISMATCH")
	ErrLaunchFailed  = errors.New("RUNTIME_LAUNCH_FAILED")
)

type RuntimeState string

const (
	StateOffline   RuntimeState = "offline"
	StateIdle      RuntimeState = "idle"
	StateWorking   RuntimeState = "working"
	StateSwitching RuntimeState = "switching"
)

type SwitchMode string

const (
	SwitchModeImmediate SwitchMode = "immediate"
	SwitchModeAfterTurn SwitchMode = "after_turn"
)

type MemberRole string

const (
	RoleMain   MemberRole = "main"
	RoleMember MemberRole = "member"
)

type TaskStatus string

const (
	TaskTodo    TaskStatus = "todo"
	TaskDoing   TaskStatus = "doing"
	TaskDone    TaskStatus = "done"
	TaskBlocked TaskStatus = "blocked"
)

type MessageKind string

const (
	MsgGroup  MessageKind = "group"
	MsgDirect MessageKind = "direct"
	MsgSystem MessageKind = "system"
	MsgTick   MessageKind = "tick"
	MsgCron   MessageKind = "cron"
)

type AuthorKind string

const (
	AuthorHuman  AuthorKind = "human"
	AuthorMember AuthorKind = "member"
	AuthorSystem AuthorKind = "system"
)

const (
	CronDeliveryDirect = "direct"
	CronDeliveryGroup  = "group"
)

// NormalizeCronDeliveryMode normalizes a cron delivery mode, defaulting empty to "direct".
func NormalizeCronDeliveryMode(raw string) (string, error) {
	mode := strings.ToLower(strings.TrimSpace(raw))
	switch mode {
	case "", CronDeliveryDirect:
		return CronDeliveryDirect, nil
	case CronDeliveryGroup:
		return CronDeliveryGroup, nil
	default:
		return "", fmt.Errorf("%w: invalid deliveryMode %q (want direct|group)", ErrInvalid, raw)
	}
}

// SwarmEntry is the global catalog projection for a Swarm.
type SwarmEntry struct {
	ID         string `json:"id"`
	Name       string `json:"name"`
	ProjectID  string `json:"projectId,omitempty"`
	ProjectDir string `json:"projectDir"`
	Paused     bool   `json:"paused"`
	Archived   bool   `json:"archived"`
	CreatedMS  int64  `json:"createdMs"`
	UpdatedMS  int64  `json:"updatedMs"`
}

// SwarmFilter scopes global catalog listings.
type SwarmFilter struct {
	ProjectID       string
	IncludeArchived bool
}

// SwarmPatch mutates catalog metadata.
type SwarmPatch struct {
	Name     *string `json:"name,omitempty"`
	Paused   *bool   `json:"paused,omitempty"`
	Archived *bool   `json:"archived,omitempty"`
}

// Member represents a durable Swarm teammate decoupled from its underlying terminal session.
type Member struct {
	ID                string     `json:"id"`
	Name              string     `json:"name"`
	Role              MemberRole `json:"role"`
	Mission           string     `json:"mission"`
	MissionVersion    int        `json:"missionVersion"`
	Executor          string     `json:"executor"`
	Model             string     `json:"model,omitempty"`
	SessionID         string     `json:"sessionId,omitempty"`
	Paused            bool       `json:"paused"`
	Retired           bool       `json:"retired"`
	LastError         string     `json:"lastError,omitempty"`
	PendingExecutor   string     `json:"pendingExecutor,omitempty"`
	PendingModel      string     `json:"pendingModel,omitempty"`
	PendingSwitchMode string     `json:"pendingSwitchMode,omitempty"`
	CreatedMS         int64      `json:"createdMs"`
	UpdatedMS         int64      `json:"updatedMs"`
}

// MemberView pairs durable member identity with live runtime state.
type MemberView struct {
	Member
	RuntimeState   RuntimeState `json:"runtimeState"`
	LastActivityMS int64        `json:"lastActivityMs,omitempty"`
	UnreadCount    int          `json:"unreadCount"`
	SwitchStep     int          `json:"switchStep,omitempty"`
}

// Task is a lightweight tracked work item on the Swarm task board.
type Task struct {
	ID               string     `json:"id"`
	Title            string     `json:"title"`
	Description      string     `json:"description,omitempty"`
	AssigneeMemberID string     `json:"assigneeMemberId,omitempty"`
	Status           TaskStatus `json:"status"`
	NeedHuman        bool       `json:"needHuman"`
	Version          int        `json:"version"`
	CreatedBy        string     `json:"createdBy"`
	CreatedMS        int64      `json:"createdMs"`
	UpdatedMS        int64      `json:"updatedMs"`
}

// Message is a group or direct message stored in the Swarm instance DB.
type Message struct {
	ID                int64       `json:"id"`
	Kind              MessageKind `json:"kind"`
	AuthorKind        AuthorKind  `json:"authorKind"`
	AuthorMemberID    string      `json:"authorMemberId,omitempty"`
	AuthorName        string      `json:"authorName"`
	AuthorExecutor    string      `json:"authorExecutor,omitempty"`
	AuthorModel       string      `json:"authorModel,omitempty"`
	RecipientMemberID string      `json:"recipientMemberId,omitempty"`
	Body              string      `json:"body"`
	Mentions          []string    `json:"mentions,omitempty"`
	HopCount          int         `json:"hopCount"`
	CreatedMS         int64       `json:"createdMs"`
}

// MemberRead tracks per-member delivery and inbox read cursors.
type MemberRead struct {
	MemberID           string `json:"memberId"`
	LastDeliveredMsgID int64  `json:"lastDeliveredMsgId"`
	LastReadMsgID      int64  `json:"lastReadMsgId"`
	UpdatedMS          int64  `json:"updatedMs"`
}

// Artifact records a submitted deliverable file in the Swarm registry.
// Acceptance and feedback happen conversationally in group/direct chat.
type Artifact struct {
	ID         string `json:"id"`
	TaskID     string `json:"taskId,omitempty"`
	MemberID   string `json:"memberId,omitempty"`
	MemberName string `json:"memberName"`
	Path       string `json:"path"`
	Summary    string `json:"summary,omitempty"`
	SHA256     string `json:"sha256,omitempty"`
	Bytes      int64  `json:"bytes"`
	CreatedMS  int64  `json:"createdMs"`
}

// CronJob is a periodic cron schedule or one-shot reminder targeting a member.
type CronJob struct {
	ID             string `json:"id"`
	Name           string `json:"name,omitempty"`
	TargetMemberID string `json:"targetMemberId"`
	Schedule       string `json:"schedule,omitempty"`
	Timezone       string `json:"timezone,omitempty"`
	RunAtMS        int64  `json:"runAtMs,omitempty"`
	Prompt         string `json:"prompt"`
	DeliveryMode   string `json:"deliveryMode,omitempty"`
	Enabled        bool   `json:"enabled"`
	LastRunMS      int64  `json:"lastRunMs,omitempty"`
	NextRunMS      int64  `json:"nextRunMs,omitempty"`
	CreatedBy      string `json:"createdBy"`
	CreatedMS      int64  `json:"createdMs"`
}

// TickState persists per-member Idle Tick deduplication and crash-revive backoff.
type TickState struct {
	MemberID      string `json:"memberId"`
	LastCursor    string `json:"lastCursor"`
	RepeatedCount int    `json:"repeatedCount"`
	LastTickMS    int64  `json:"lastTickMs"`
	ReviveCount   int    `json:"reviveCount"`
	NextReviveMS  int64  `json:"nextReviveMs"`
}
