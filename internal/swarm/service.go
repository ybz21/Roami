package swarm

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"log"
	"os"
	"path"
	"strings"
	"sync"
	"time"

	"github.com/ybz21/Roami/internal/fsguard"
)

const (
	DefaultIdleTickInterval  = 3 * time.Minute
	DefaultFlushInterval     = 3 * time.Second
	DefaultCronInterval      = 15 * time.Second
	DefaultTickScanInterval  = 60 * time.Second
	DefaultMaxReviveAttempts = 3

	maxInboxBatchLimit = 100
)

var defaultReviveBackoffs = []time.Duration{
	15 * time.Second,
	60 * time.Second,
	180 * time.Second,
}

// HumanAlert is emitted whenever a Swarm requires human attention (@human, need_human,
// hop limit reached, or repeated crash-revive failures).
type HumanAlert struct {
	SwarmID    string `json:"swarmId"`
	SwarmName  string `json:"swarmName"`
	MemberID   string `json:"memberId,omitempty"`
	MemberName string `json:"memberName"`
	Reason     string `json:"reason"`
	Body       string `json:"body"`
	CreatedMS  int64  `json:"createdMs"`
}

// ServiceOptions configures the core Swarm collaboration service and background scheduler.
type ServiceOptions struct {
	Store            *Store
	Driver           RuntimeDriver
	EventHub         *EventHub
	IdleTickInterval time.Duration
	MaxMentionHops   int
	FlushInterval    time.Duration
	CronInterval     time.Duration
	TickScanInterval time.Duration
	ReviveBackoffs   []time.Duration
	OnHumanAlert     func(ctx context.Context, alert HumanAlert)
	Now              func() time.Time
}

// CreateSwarmRequest creates a new isolated Swarm and optional initial members.
type CreateSwarmRequest struct {
	ID         string             `json:"id,omitempty"`
	Name       string             `json:"name"`
	Slug       string             `json:"slug,omitempty"`
	ProjectID  string             `json:"projectId,omitempty"`
	ProjectDir string             `json:"projectDir"`
	Members    []AddMemberRequest `json:"members,omitempty"`
}

// SwarmSummary combines global catalog metadata with live member counts.
type SwarmSummary struct {
	SwarmEntry
	MemberCount  int      `json:"memberCount"`
	OnlineCount  int      `json:"onlineCount"`
	WorkingCount int      `json:"workingCount"`
	SessionIDs   []string `json:"sessionIds,omitempty"`
}

// SwarmSnapshot is the unified single-source view for a Swarm instance.
type SwarmSnapshot struct {
	Swarm     SwarmEntry   `json:"swarm"`
	Members   []MemberView `json:"members"`
	Tasks     []Task       `json:"tasks"`
	Artifacts []Artifact   `json:"artifacts"`
	Crons     []CronJob    `json:"crons"`
}

// AddMemberRequest adds a teammate to an existing Swarm.
type AddMemberRequest struct {
	ID       string     `json:"id,omitempty"`
	Name     string     `json:"name"`
	Slug     string     `json:"slug,omitempty"`
	Role     MemberRole `json:"role,omitempty"`
	Mission  string     `json:"mission,omitempty"`
	Executor string     `json:"executor"`
	Model    string     `json:"model,omitempty"`
	Paused   bool       `json:"paused,omitempty"`
	StartNow bool       `json:"startNow,omitempty"`
}

// UpdateMemberRequest mutates a member's durable fields and optionally restarts/switches runtime.
type UpdateMemberRequest struct {
	Name       *string     `json:"name,omitempty"`
	Slug       *string     `json:"slug,omitempty"`
	Role       *MemberRole `json:"role,omitempty"`
	Mission    *string     `json:"mission,omitempty"`
	Executor   *string     `json:"executor,omitempty"`
	Model      *string     `json:"model,omitempty"`
	Paused     *bool       `json:"paused,omitempty"`
	Restart    bool        `json:"restart,omitempty"`
	SwitchMode SwitchMode  `json:"switchMode,omitempty"`
}

// SwitchRuntimeRequest hot-switches a member's executor/model (and optional mission) without
// losing member identity, chat history, tasks, or memory.
type SwitchRuntimeRequest struct {
	Executor string  `json:"executor"`
	Model    string  `json:"model,omitempty"`
	Mission  *string `json:"mission,omitempty"`
	StartNow *bool   `json:"startNow,omitempty"`
}

// CreateTaskRequest creates a tracked task board item.
type CreateTaskRequest struct {
	Title            string     `json:"title"`
	Description      string     `json:"description,omitempty"`
	AssigneeMemberID string     `json:"assigneeMemberId,omitempty"`
	Status           TaskStatus `json:"status,omitempty"`
	NeedHuman        bool       `json:"needHuman,omitempty"`
	CreatedBy        string     `json:"createdBy,omitempty"`
}

// UpdateTaskRequest updates fields on a task board item and increments its version.
type UpdateTaskRequest struct {
	Title            *string     `json:"title,omitempty"`
	Description      *string     `json:"description,omitempty"`
	AssigneeMemberID *string     `json:"assigneeMemberId,omitempty"`
	Status           *TaskStatus `json:"status,omitempty"`
	NeedHuman        *bool       `json:"needHuman,omitempty"`
}

// ListMessagesRequest queries group chat, a member's direct conversation, or global audit messages by kind.
type ListMessagesRequest struct {
	RecipientMemberID string        `json:"recipientMemberId,omitempty"`
	Kinds             []MessageKind `json:"kinds,omitempty"`
	AfterID           int64         `json:"afterId,omitempty"`
	BeforeID          int64         `json:"beforeId,omitempty"`
	Limit             int           `json:"limit,omitempty"`
}

// SendMessageRequest posts a group chat message or a direct message.
type SendMessageRequest struct {
	Body              string     `json:"body"`
	RecipientMemberID string     `json:"recipientMemberId,omitempty"`
	AuthorKind        AuthorKind `json:"authorKind,omitempty"`
	AuthorMemberID    string     `json:"authorMemberId,omitempty"`
	AuthorName        string     `json:"authorName,omitempty"`
}

// SubmitArtifactRequest registers a file inside project_dir as a Swarm deliverable or evidence.
type SubmitArtifactRequest struct {
	TaskID     string `json:"taskId,omitempty"`
	MemberID   string `json:"memberId,omitempty"`
	MemberName string `json:"memberName,omitempty"`
	Path       string `json:"path"`
	Summary    string `json:"summary,omitempty"`
	Kind       string `json:"kind,omitempty"`
}

// AddCronRequest creates a periodic 5-field cron job or one-shot reminder alarm.
type AddCronRequest struct {
	Name           string `json:"name,omitempty"`
	TargetMemberID string `json:"targetMemberId"`
	Schedule       string `json:"schedule,omitempty"`
	Timezone       string `json:"timezone,omitempty"`
	AfterSeconds   int64  `json:"afterSeconds,omitempty"`
	RunAtMS        int64  `json:"runAtMs,omitempty"`
	Prompt         string `json:"prompt"`
	DeliveryMode   string `json:"deliveryMode,omitempty"`
	CreatedBy      string `json:"createdBy,omitempty"`
}

// UpdateCronRequest updates mutable fields on an existing cron job or one-shot reminder.
type UpdateCronRequest struct {
	Enabled        *bool   `json:"enabled,omitempty"`
	Name           *string `json:"name,omitempty"`
	TargetMemberID *string `json:"targetMemberId,omitempty"`
	Schedule       *string `json:"schedule,omitempty"`
	Timezone       *string `json:"timezone,omitempty"`
	Prompt         *string `json:"prompt,omitempty"`
	DeliveryMode   *string `json:"deliveryMode,omitempty"`
}

// Service orchestrates Swarm CRUD, hot-switching, task board, message bus, artifact registry,
// cron alarms, and background scheduling.
type Service struct {
	store            *Store
	driver           RuntimeDriver
	events           *EventHub
	idleTickInterval time.Duration
	maxMentionHops   int
	flushInterval    time.Duration
	cronInterval     time.Duration
	tickScanInterval time.Duration
	reviveBackoffs   []time.Duration
	onHumanAlert     func(ctx context.Context, alert HumanAlert)
	now              func() time.Time

	lockMu      sync.Mutex
	memberLocks map[string]*sync.Mutex

	switchMu     sync.RWMutex
	activeSwitch map[string]int
}

// NewService constructs a Swarm Service with safe production defaults.
func NewService(opts ServiceOptions) *Service {
	hub := opts.EventHub
	if hub == nil {
		hub = NewEventHub(defaultEventBufferSize)
	}
	idleTick := opts.IdleTickInterval
	if idleTick <= 0 {
		idleTick = DefaultIdleTickInterval
	}
	maxHops := opts.MaxMentionHops
	if maxHops <= 0 {
		maxHops = DefaultMaxMentionHops
	}
	flushInt := opts.FlushInterval
	if flushInt <= 0 {
		flushInt = DefaultFlushInterval
	}
	cronInt := opts.CronInterval
	if cronInt <= 0 {
		cronInt = DefaultCronInterval
	}
	tickScan := opts.TickScanInterval
	if tickScan <= 0 {
		tickScan = DefaultTickScanInterval
	}
	backoffs := make([]time.Duration, len(defaultReviveBackoffs))
	copy(backoffs, defaultReviveBackoffs)
	if len(opts.ReviveBackoffs) > 0 {
		backoffs = append([]time.Duration(nil), opts.ReviveBackoffs...)
	}
	clock := opts.Now
	if clock == nil {
		clock = time.Now
	}
	if opts.EventHub == nil {
		hub.now = clock
	}

	return &Service{
		store:            opts.Store,
		driver:           opts.Driver,
		events:           hub,
		idleTickInterval: idleTick,
		maxMentionHops:   maxHops,
		flushInterval:    flushInt,
		cronInterval:     cronInt,
		tickScanInterval: tickScan,
		reviveBackoffs:   backoffs,
		onHumanAlert:     opts.OnHumanAlert,
		now:              clock,
		memberLocks:      make(map[string]*sync.Mutex),
		activeSwitch:     make(map[string]int),
	}
}

// Events returns the underlying per-Swarm EventHub.
func (s *Service) Events() *EventHub {
	return s.events
}

// Subscribe registers a real-time event stream for swarmID.
func (s *Service) Subscribe(swarmID string) (<-chan Event, func()) {
	return s.events.Subscribe(swarmID)
}

func (s *Service) nowTime() time.Time {
	if s.now != nil {
		return s.now()
	}
	return time.Now()
}

func (s *Service) memberLock(swarmID, memberID string) *sync.Mutex {
	key := swarmID + "\x00" + memberID
	s.lockMu.Lock()
	defer s.lockMu.Unlock()
	mu, ok := s.memberLocks[key]
	if !ok {
		mu = &sync.Mutex{}
		s.memberLocks[key] = mu
	}
	return mu
}

func (s *Service) governanceLock(swarmID string) *sync.Mutex {
	return s.memberLock(swarmID, "__governance__")
}

func (s *Service) purgeMemberLocks(swarmID string) {
	prefix := swarmID + "\x00"
	s.lockMu.Lock()
	for k := range s.memberLocks {
		if strings.HasPrefix(k, prefix) {
			delete(s.memberLocks, k)
		}
	}
	s.lockMu.Unlock()

	s.switchMu.Lock()
	for k := range s.activeSwitch {
		if strings.HasPrefix(k, prefix) {
			delete(s.activeSwitch, k)
		}
	}
	s.switchMu.Unlock()
}

func (s *Service) setSwitchStep(swarmID, memberID string, step int) {
	key := swarmID + "\x00" + memberID
	s.switchMu.Lock()
	s.activeSwitch[key] = step
	s.switchMu.Unlock()
}

func (s *Service) clearSwitchStep(swarmID, memberID string) {
	key := swarmID + "\x00" + memberID
	s.switchMu.Lock()
	delete(s.activeSwitch, key)
	s.switchMu.Unlock()
}

func (s *Service) activeSwitchStep(swarmID, memberID string) int {
	key := swarmID + "\x00" + memberID
	s.switchMu.RLock()
	step := s.activeSwitch[key]
	s.switchMu.RUnlock()
	return step
}

func (s *Service) emitHumanAlert(ctx context.Context, alert HumanAlert) {
	if s.onHumanAlert == nil {
		return
	}
	if alert.CreatedMS <= 0 {
		alert.CreatedMS = s.nowTime().UnixMilli()
	}
	s.onHumanAlert(ctx, alert)
}

// ==================== 1. Swarm CRUD ====================

// CreateSwarm creates a new Swarm in the catalog, initializes its isolated DB with any
// initial members, optionally launches members with StartNow=true, and returns a full snapshot.
func (s *Service) CreateSwarm(ctx context.Context, req CreateSwarmRequest) (SwarmSnapshot, error) {
	if s.store == nil {
		return SwarmSnapshot{}, fmt.Errorf("%w: store is not configured", ErrInvalid)
	}
	initial := make([]Member, 0, len(req.Members))
	startFlags := make([]bool, 0, len(req.Members))
	for _, m := range req.Members {
		exec := strings.ToLower(strings.TrimSpace(m.Executor))
		if !SupportedExecutor(exec) {
			return SwarmSnapshot{}, fmt.Errorf("%w: unsupported executor %q", ErrInvalid, m.Executor)
		}
		role := m.Role
		if role == "" {
			role = RoleMember
		}
		initial = append(initial, Member{
			ID:       strings.TrimSpace(m.ID),
			Name:     strings.TrimSpace(m.Name),
			Slug:     strings.TrimSpace(m.Slug),
			Role:     role,
			Mission:  m.Mission,
			Executor: exec,
			Model:    strings.TrimSpace(m.Model),
			Paused:   m.Paused,
		})
		startFlags = append(startFlags, m.StartNow)
	}

	entry, err := s.store.CreateSwarm(SwarmEntry{
		ID:         strings.TrimSpace(req.ID),
		Name:       req.Name,
		Slug:       strings.TrimSpace(req.Slug),
		ProjectID:  req.ProjectID,
		ProjectDir: req.ProjectDir,
	}, initial)
	if err != nil {
		return SwarmSnapshot{}, err
	}

	if len(initial) > 0 {
		var createdMembers []Member
		if err := s.store.WithInstance(entry.ID, func(db *InstanceDB) error {
			var listErr error
			createdMembers, listErr = db.ListMembers(false)
			return listErr
		}); err == nil {
			startByName := make(map[string]bool, len(initial))
			for i, m := range initial {
				if startFlags[i] {
					startByName[strings.ToLower(m.Name)] = true
				}
			}
			for _, m := range createdMembers {
				if !startByName[strings.ToLower(m.Name)] || m.Paused {
					continue
				}
				// Single-point fault tolerance: record per-member launch error without aborting swarm creation.
				_, _ = s.ControlMemberSession(ctx, entry.ID, m.ID, "start")
			}
		}
	}

	s.events.Publish(entry.ID, EventSwarmUpdated, entry)
	return s.GetSwarmSnapshot(ctx, entry.ID)
}

// ListSwarms reads the global catalog and augments active Swarms with live member counts.
func (s *Service) ListSwarms(ctx context.Context, filter SwarmFilter) ([]SwarmSummary, error) {
	entries, err := s.store.ListSwarms(filter)
	if err != nil {
		return nil, err
	}
	out := make([]SwarmSummary, 0, len(entries))
	for _, entry := range entries {
		summary := SwarmSummary{SwarmEntry: entry}
		if !entry.Archived {
			var members []Member
			if err := s.store.WithInstance(entry.ID, func(db *InstanceDB) error {
				var listErr error
				members, listErr = db.ListMembers(false)
				return listErr
			}); err == nil {
				summary.MemberCount = len(members)
				for _, m := range members {
					if sid := strings.TrimSpace(m.SessionID); sid != "" {
						summary.SessionIDs = append(summary.SessionIDs, sid)
					}
					if s.activeSwitchStep(entry.ID, m.ID) > 0 {
						summary.OnlineCount++
						continue
					}
					obs := s.observeMember(ctx, m)
					if obs.State == StateIdle || obs.State == StateWorking {
						summary.OnlineCount++
					}
					if obs.State == StateWorking {
						summary.WorkingCount++
					}
				}
			}
		}
		out = append(out, summary)
	}
	return out, nil
}

// GetSwarmSnapshot returns the complete view of a Swarm: metadata, live member views, tasks,
// recent artifacts, and cron alarms.
func (s *Service) GetSwarmSnapshot(ctx context.Context, swarmID string) (SwarmSnapshot, error) {
	entry, err := s.store.GetSwarm(swarmID)
	if err != nil {
		return SwarmSnapshot{}, err
	}
	snap := SwarmSnapshot{
		Swarm:     entry,
		Members:   []MemberView{},
		Tasks:     []Task{},
		Artifacts: []Artifact{},
		Crons:     []CronJob{},
	}
	if entry.Archived {
		return snap, nil
	}

	var members []Member
	unreadMap := make(map[string]int)
	err = s.store.WithInstance(swarmID, func(db *InstanceDB) error {
		var listErr error
		members, listErr = db.ListMembers(false)
		if listErr != nil {
			return listErr
		}
		for _, m := range members {
			if n, cntErr := db.CountUnreadMessages(m.ID); cntErr == nil {
				unreadMap[m.ID] = n
			}
		}
		snap.Tasks, listErr = db.ListTasks(TaskFilter{})
		if listErr != nil {
			return listErr
		}
		snap.Artifacts, listErr = db.ListArtifacts(ArtifactFilter{Limit: defaultListLimit})
		if listErr != nil {
			return listErr
		}
		snap.Crons, listErr = db.ListCrons(false)
		return listErr
	})
	if err != nil {
		return SwarmSnapshot{}, err
	}

	snap.Members = make([]MemberView, 0, len(members))
	for _, m := range members {
		obs := s.observeMember(ctx, m)
		snap.Members = append(snap.Members, s.buildMemberViewForSwarm(swarmID, m, obs, unreadMap[m.ID]))
	}
	return snap, nil
}

// UpdateSwarm updates mutable catalog fields (name, paused, archived).
// Archiving stops active member sessions before releasing the isolated DB handle.
func (s *Service) UpdateSwarm(ctx context.Context, swarmID string, patch SwarmPatch) (SwarmEntry, error) {
	if patch.Archived != nil && *patch.Archived {
		s.stopAllSwarmSessions(ctx, swarmID)
	}
	updated, err := s.store.UpdateSwarm(swarmID, patch)
	if err != nil {
		return SwarmEntry{}, err
	}
	s.events.Publish(swarmID, EventSwarmUpdated, updated)
	return updated, nil
}

// RenameSwarmSlug atomically renames a Swarm's slug and its .roami/teams/<slug>/ directory,
// updates memory_digests paths, and enforces that only main or human may rename a team slug.
func (s *Service) RenameSwarmSlug(ctx context.Context, swarmID, newSlug, actorMemberID string) (SwarmEntry, error) {
	govMu := s.governanceLock(swarmID)
	govMu.Lock()
	defer govMu.Unlock()

	prev, err := s.store.GetSwarm(swarmID)
	if err != nil {
		return SwarmEntry{}, err
	}
	if actorRef := strings.TrimSpace(actorMemberID); actorRef != "" {
		if err := s.store.WithInstance(swarmID, func(db *InstanceDB) error {
			actor, mErr := db.ResolveMember(actorRef, false)
			if mErr != nil {
				return mErr
			}
			if actor.Role != RoleMain {
				return fmt.Errorf("%w: only main or human may rename team slug (caller %q is %s)", ErrMemoryForbidden, actor.Slug, actor.Role)
			}
			return nil
		}); err != nil {
			return SwarmEntry{}, err
		}
	}

	updated, err := s.store.RenameSwarmSlug(swarmID, newSlug)
	if err != nil {
		return SwarmEntry{}, err
	}
	if prev.Slug != "" && prev.Slug != updated.Slug && !updated.Archived {
		_ = s.store.WithInstance(swarmID, func(db *InstanceDB) error {
			return db.RewriteMemoryDigestTeamPrefix(prev.Slug, updated.Slug)
		})
	}
	s.events.Publish(swarmID, EventSwarmUpdated, updated)
	return updated, nil
}

// RenameMemberSlug atomically renames a member's slug and its .roami/teams/<team>/roles/<slug>/
// directory under the Swarm governance lock (mutually exclusive with memory writes and team slug
// renames), migrates memory_digests in the same transaction, and enforces that only self, main,
// or human may rename a member's slug.
func (s *Service) RenameMemberSlug(ctx context.Context, swarmID, memberRef, newSlug, actorMemberID string) (MemberView, error) {
	govMu := s.governanceLock(swarmID)
	govMu.Lock()
	defer govMu.Unlock()

	// Re-read catalog entry INSIDE governanceLock so team slug is never stale.
	entry, err := s.store.GetSwarm(swarmID)
	if err != nil {
		return MemberView{}, err
	}
	resolvedID, err := s.resolveMemberID(swarmID, memberRef)
	if err != nil {
		return MemberView{}, err
	}
	if actorRef := strings.TrimSpace(actorMemberID); actorRef != "" {
		if err := s.store.WithInstance(swarmID, func(db *InstanceDB) error {
			actor, mErr := db.ResolveMember(actorRef, false)
			if mErr != nil {
				return mErr
			}
			if actor.Role != RoleMain && actor.ID != resolvedID {
				return fmt.Errorf("%w: member %q cannot rename another member's slug", ErrMemoryForbidden, actor.Slug)
			}
			return nil
		}); err != nil {
			return MemberView{}, err
		}
	}

	mu := s.memberLock(swarmID, resolvedID)
	mu.Lock()
	defer mu.Unlock()

	var updated Member
	var unread int
	err = s.store.WithInstance(swarmID, func(db *InstanceDB) error {
		var renameErr error
		updated, renameErr = db.RenameMemberSlug(resolvedID, newSlug, entry.ProjectDir, entry.Slug)
		if renameErr != nil {
			return renameErr
		}
		unread, _ = db.CountUnreadMessages(updated.ID)
		return nil
	})
	if err != nil {
		return MemberView{}, err
	}
	view := s.buildMemberViewForSwarm(swarmID, updated, s.observeMember(ctx, updated), unread)
	s.events.Publish(swarmID, EventMemberUpdated, view)
	return view, nil
}

// DeleteSwarm stops all active member sessions, deletes the isolated Swarm directory and DB,
// and removes the catalog entry.
func (s *Service) DeleteSwarm(ctx context.Context, swarmID string) error {
	if _, err := s.store.GetSwarm(swarmID); err != nil {
		return err
	}
	s.stopAllSwarmSessions(ctx, swarmID)
	if err := s.store.DeleteSwarm(swarmID); err != nil {
		return err
	}
	s.purgeMemberLocks(swarmID)
	s.events.Publish(swarmID, EventSwarmUpdated, map[string]any{"id": swarmID, "deleted": true})
	return nil
}

func (s *Service) stopAllSwarmSessions(ctx context.Context, swarmID string) {
	var members []Member
	err := s.store.WithInstance(swarmID, func(db *InstanceDB) error {
		var listErr error
		members, listErr = db.ListMembers(true)
		return listErr
	})
	if err != nil {
		return
	}
	for _, m := range members {
		if m.SessionID == "" {
			continue
		}
		mu := s.memberLock(swarmID, m.ID)
		mu.Lock()
		if s.driver != nil {
			if stopErr := s.driver.Stop(ctx, m.SessionID); stopErr != nil {
				log.Printf("swarm %s: stop session %s for member %s failed (continuing): %v", swarmID, m.SessionID, m.ID, stopErr)
			}
		}
		_ = s.store.WithInstance(swarmID, func(db *InstanceDB) error {
			_, setErr := db.SetMemberSession(m.ID, "", "")
			return setErr
		})
		mu.Unlock()
	}
}

// ==================== 2. Members & Hot-Switch ====================

// ListMembers returns active (or all) members paired with live runtime observations.
func (s *Service) ListMembers(ctx context.Context, swarmID string, includeRetired bool) ([]MemberView, error) {
	if _, err := s.store.GetSwarm(swarmID); err != nil {
		return nil, err
	}
	var members []Member
	unread := make(map[string]int)
	err := s.store.WithInstance(swarmID, func(db *InstanceDB) error {
		var listErr error
		members, listErr = db.ListMembers(includeRetired)
		if listErr != nil {
			return listErr
		}
		for _, m := range members {
			if n, cntErr := db.CountUnreadMessages(m.ID); cntErr == nil {
				unread[m.ID] = n
			}
		}
		return nil
	})
	if err != nil {
		return nil, err
	}
	out := make([]MemberView, 0, len(members))
	for _, m := range members {
		out = append(out, s.buildMemberViewForSwarm(swarmID, m, s.observeMember(ctx, m), unread[m.ID]))
	}
	return out, nil
}

func lookupMemberByRef(db *InstanceDB, ref string, includeRetired bool) (Member, error) {
	return db.ResolveMember(ref, includeRetired)
}

func (s *Service) resolveMemberID(swarmID, ref string) (string, error) {
	var id string
	err := s.store.WithInstance(swarmID, func(db *InstanceDB) error {
		m, err := db.ResolveMember(ref, false)
		if err != nil {
			return err
		}
		id = m.ID
		return nil
	})
	return id, err
}

// GetMember returns a single member with live runtime observation.
func (s *Service) GetMember(ctx context.Context, swarmID, memberID string) (MemberView, error) {
	if _, err := s.store.GetSwarm(swarmID); err != nil {
		return MemberView{}, err
	}
	var m Member
	var unread int
	err := s.store.WithInstance(swarmID, func(db *InstanceDB) error {
		var getErr error
		m, getErr = lookupMemberByRef(db, memberID, true)
		if getErr != nil {
			return getErr
		}
		unread, _ = db.CountUnreadMessages(m.ID)
		return nil
	})
	if err != nil {
		return MemberView{}, err
	}
	return s.buildMemberViewForSwarm(swarmID, m, s.observeMember(ctx, m), unread), nil
}

// AddMember registers a new teammate in the Swarm and optionally starts its session immediately.
func (s *Service) AddMember(ctx context.Context, swarmID string, req AddMemberRequest) (MemberView, error) {
	entry, err := s.store.GetSwarm(swarmID)
	if err != nil {
		return MemberView{}, err
	}
	exec := strings.ToLower(strings.TrimSpace(req.Executor))
	if !SupportedExecutor(exec) {
		return MemberView{}, fmt.Errorf("%w: unsupported executor %q", ErrInvalid, req.Executor)
	}
	role := req.Role
	if role == "" {
		role = RoleMember
	}

	var created Member
	err = s.store.WithInstance(swarmID, func(db *InstanceDB) error {
		var createErr error
		created, createErr = db.CreateMember(Member{
			ID:       strings.TrimSpace(req.ID),
			Name:     strings.TrimSpace(req.Name),
			Slug:     strings.TrimSpace(req.Slug),
			Role:     role,
			Mission:  req.Mission,
			Executor: exec,
			Model:    strings.TrimSpace(req.Model),
			Paused:   req.Paused,
		})
		return createErr
	})
	if err != nil {
		return MemberView{}, err
	}

	if req.StartNow && !created.Paused && !entry.Paused {
		mu := s.memberLock(swarmID, created.ID)
		mu.Lock()
		view, launchErr := s.launchMemberLocked(ctx, entry, created)
		mu.Unlock()
		return view, launchErr
	}

	view := buildMemberView(created, RuntimeObservation{State: StateOffline}, 0)
	s.events.Publish(swarmID, EventMemberUpdated, view)
	return view, nil
}

// UpdateMember edits member attributes (name, mission, executor, model, paused).
// Changing executor/model on a running unpaused member (or setting restart=true) performs
// a 4-step hot switch immediately or defers it until the active turn finishes when
// switchMode=="after_turn" and the member is currently working.
func (s *Service) UpdateMember(ctx context.Context, swarmID, memberID string, req UpdateMemberRequest) (MemberView, error) {
	entry, err := s.store.GetSwarm(swarmID)
	if err != nil {
		return MemberView{}, err
	}
	mode := SwitchMode(strings.ToLower(strings.TrimSpace(string(req.SwitchMode))))
	if mode != "" && mode != SwitchModeImmediate && mode != SwitchModeAfterTurn {
		return MemberView{}, fmt.Errorf("%w: invalid switchMode %q (want immediate|after_turn)", ErrInvalid, req.SwitchMode)
	}
	if req.Executor != nil {
		exec := strings.ToLower(strings.TrimSpace(*req.Executor))
		if !SupportedExecutor(exec) {
			return MemberView{}, fmt.Errorf("%w: unsupported executor %q", ErrInvalid, *req.Executor)
		}
		req.Executor = &exec
	}

	resolvedID, err := s.resolveMemberID(swarmID, memberID)
	if err != nil {
		return MemberView{}, err
	}
	memberID = resolvedID

	mu := s.memberLock(swarmID, memberID)
	mu.Lock()
	defer mu.Unlock()

	var cur Member
	err = s.store.WithInstance(swarmID, func(db *InstanceDB) error {
		var getErr error
		cur, getErr = db.GetMember(memberID)
		if getErr != nil {
			return getErr
		}
		if cur.Retired {
			return fmt.Errorf("%w: member %s is retired", ErrInvalid, memberID)
		}
		if req.Slug != nil {
			reqSlug := strings.TrimSpace(*req.Slug)
			if cur.Slug != "" && reqSlug != cur.Slug {
				return fmt.Errorf("%w: member slug %q cannot be modified via UpdateMember; use RenameMemberSlug", ErrSlugImmutable, cur.Slug)
			}
		}
		return nil
	})
	if err != nil {
		return MemberView{}, err
	}

	targetExec := cur.Executor
	if req.Executor != nil {
		targetExec = *req.Executor
	}
	targetModel := cur.Model
	if req.Model != nil {
		targetModel = strings.TrimSpace(*req.Model)
	}
	runtimeChanged := (req.Executor != nil && targetExec != cur.Executor) ||
		(req.Model != nil && targetModel != cur.Model)

	curObs := s.observeMember(ctx, cur)
	if mode == SwitchModeAfterTurn && (runtimeChanged || req.Restart) && curObs.State == StateWorking {
		pendingMode := string(SwitchModeAfterTurn)
		var deferred Member
		err = s.store.WithInstance(swarmID, func(db *InstanceDB) error {
			var updErr error
			deferred, updErr = db.UpdateMember(memberID, MemberPatch{
				Name:              req.Name,
				Role:              req.Role,
				Mission:           req.Mission,
				Paused:            req.Paused,
				PendingExecutor:   &targetExec,
				PendingModel:      &targetModel,
				PendingSwitchMode: &pendingMode,
			})
			return updErr
		})
		if err != nil {
			return MemberView{}, err
		}
		unread := s.countUnreadBestEffort(swarmID, memberID)
		view := s.buildMemberViewForSwarm(swarmID, deferred, curObs, unread)
		s.events.Publish(swarmID, EventMemberUpdated, view)
		return view, nil
	}

	var updated Member
	err = s.store.WithInstance(swarmID, func(db *InstanceDB) error {
		patch := MemberPatch{
			Name:     req.Name,
			Slug:     req.Slug,
			Role:     req.Role,
			Mission:  req.Mission,
			Executor: req.Executor,
			Model:    req.Model,
			Paused:   req.Paused,
		}
		if req.Executor != nil || req.Model != nil || req.Restart {
			empty := ""
			patch.LastError = &empty
			patch.PendingExecutor = &empty
			patch.PendingModel = &empty
			patch.PendingSwitchMode = &empty
		}
		var updErr error
		updated, updErr = db.UpdateMember(memberID, patch)
		return updErr
	})
	if err != nil {
		return MemberView{}, err
	}

	needHotSwitch := req.Restart || (runtimeChanged && cur.SessionID != "" && !updated.Paused && !entry.Paused)
	if needHotSwitch {
		return s.executeMemberSwitchLocked(ctx, entry, cur, updated, true, runtimeChanged)
	}

	unread := s.countUnreadBestEffort(swarmID, memberID)
	view := s.buildMemberViewForSwarm(swarmID, updated, s.observeMember(ctx, updated), unread)
	s.events.Publish(swarmID, EventMemberUpdated, view)
	if runtimeChanged {
		s.emitSwitchSystemMessage(swarmID, updated.Name, cur.Executor, cur.Model, updated.Executor, updated.Model)
	}
	return view, nil
}

// SwitchMemberRuntime executes the 4-step atomic hot switch:
// 1) stop old session best-effort without requiring a stop proof;
// 2) prepare handoff summary / context;
// 3) launch new session with minimal bootstrap prompt (default StartNow=true);
// 4) archive old session, emit final member.updated and group system notification.
func (s *Service) SwitchMemberRuntime(ctx context.Context, swarmID, memberID string, req SwitchRuntimeRequest) (MemberView, error) {
	entry, err := s.store.GetSwarm(swarmID)
	if err != nil {
		return MemberView{}, err
	}

	resolvedID, err := s.resolveMemberID(swarmID, memberID)
	if err != nil {
		return MemberView{}, err
	}
	memberID = resolvedID

	mu := s.memberLock(swarmID, memberID)
	mu.Lock()
	defer mu.Unlock()

	var cur, updated Member
	err = s.store.WithInstance(swarmID, func(db *InstanceDB) error {
		var getErr error
		cur, getErr = db.GetMember(memberID)
		if getErr != nil {
			return getErr
		}
		if cur.Retired {
			return fmt.Errorf("%w: member %s is retired", ErrInvalid, memberID)
		}

		exec := strings.ToLower(strings.TrimSpace(req.Executor))
		model := strings.TrimSpace(req.Model)
		if exec == "" {
			exec = cur.Executor
			if model == "" {
				model = cur.Model
			}
		}
		if !SupportedExecutor(exec) {
			return fmt.Errorf("%w: unsupported executor %q", ErrInvalid, req.Executor)
		}

		empty := ""
		updated, getErr = db.UpdateMember(memberID, MemberPatch{
			Executor:          &exec,
			Model:             &model,
			Mission:           req.Mission,
			LastError:         &empty,
			PendingExecutor:   &empty,
			PendingModel:      &empty,
			PendingSwitchMode: &empty,
		})
		return getErr
	})
	if err != nil {
		return MemberView{}, err
	}

	startNow := req.StartNow == nil || *req.StartNow
	runtimeChanged := updated.Executor != cur.Executor || updated.Model != cur.Model
	return s.executeMemberSwitchLocked(ctx, entry, cur, updated, startNow, runtimeChanged)
}

// executeMemberSwitchLocked runs the 4-step handoff while the caller holds s.memberLock(entry.ID, target.ID).
func (s *Service) executeMemberSwitchLocked(
	ctx context.Context,
	entry SwarmEntry,
	prev Member,
	target Member,
	startNow bool,
	announceChange bool,
) (MemberView, error) {
	defer s.clearSwitchStep(entry.ID, target.ID)

	publishStep := func(step int, m Member) {
		s.setSwitchStep(entry.ID, m.ID, step)
		view := buildMemberView(m, RuntimeObservation{State: StateSwitching}, s.countUnreadBestEffort(entry.ID, m.ID))
		view.SwitchStep = step
		s.events.Publish(entry.ID, EventMemberUpdated, view)
	}

	// Step 1: 停住当前执行
	publishStep(1, target)
	s.stopSessionBestEffort(ctx, entry.ID, target.ID, prev.SessionID)
	target = s.clearSessionInDB(entry.ID, target.ID, target)

	// Step 2: 交接摘要
	publishStep(2, target)
	if !startNow {
		s.clearSwitchStep(entry.ID, target.ID)
		view := buildMemberView(target, RuntimeObservation{State: StateOffline}, s.countUnreadBestEffort(entry.ID, target.ID))
		s.events.Publish(entry.ID, EventMemberUpdated, view)
		if announceChange {
			s.emitSwitchSystemMessage(entry.ID, target.Name, prev.Executor, prev.Model, target.Executor, target.Model)
		}
		return view, nil
	}

	// Step 3: 新开会话
	publishStep(3, target)
	saved, unread, launchErr := s.launchMemberSessionLocked(ctx, entry, target)
	if launchErr != nil {
		s.clearSwitchStep(entry.ID, target.ID)
		if errors.Is(launchErr, ErrLaunchFailed) {
			return s.recordLaunchFailureLocked(entry.ID, target, launchErr)
		}
		return MemberView{}, launchErr
	}

	// Step 4: 归档旧会话
	publishStep(4, saved)
	s.resetReviveBackoffBestEffort(entry.ID, target.ID)
	s.clearSwitchStep(entry.ID, target.ID)

	obs := s.observeMember(ctx, saved)
	view := buildMemberView(saved, obs, unread)
	s.events.Publish(entry.ID, EventMemberUpdated, view)
	if announceChange {
		s.emitSwitchSystemMessage(entry.ID, saved.Name, prev.Executor, prev.Model, saved.Executor, saved.Model)
	}
	return view, nil
}

func (s *Service) emitSwitchSystemMessage(swarmID, memberName, oldExec, oldModel, newExec, newModel string) {
	body := formatSwitchSystemMessage(memberName, oldExec, oldModel, newExec, newModel)
	if body == "" {
		return
	}
	var created Message
	err := s.store.WithInstance(swarmID, func(db *InstanceDB) error {
		var createErr error
		created, createErr = db.CreateMessage(Message{
			Kind:       MsgSystem,
			AuthorKind: AuthorSystem,
			AuthorName: "system",
			Body:       body,
			CreatedMS:  s.nowTime().UnixMilli(),
		})
		return createErr
	})
	if err != nil {
		log.Printf("swarm %s: persist switch system message failed: %v", swarmID, err)
		return
	}
	s.events.Publish(swarmID, EventMessageCreated, created)
}

func formatSwitchSystemMessage(memberName, oldExec, oldModel, newExec, newModel string) string {
	oldExec = strings.TrimSpace(oldExec)
	oldModel = strings.TrimSpace(oldModel)
	newExec = strings.TrimSpace(newExec)
	newModel = strings.TrimSpace(newModel)
	if oldExec == newExec && oldModel == newModel {
		return ""
	}
	formatRuntime := func(exec, model string) string {
		if model == "" {
			return exec
		}
		return fmt.Sprintf("%s (%s)", exec, model)
	}
	if oldExec != newExec {
		return fmt.Sprintf("已将 %s 从 %s 切换到 %s", memberName, formatRuntime(oldExec, oldModel), formatRuntime(newExec, newModel))
	}
	fromModel := oldModel
	if fromModel == "" {
		fromModel = "默认模型"
	}
	toModel := newModel
	if toModel == "" {
		toModel = "默认模型"
	}
	return fmt.Sprintf("已将 %s (%s) 模型从 %s 切换到 %s", memberName, newExec, fromModel, toModel)
}

// ControlMemberSession starts, restarts, or stops a member's underlying terminal session.
func (s *Service) ControlMemberSession(ctx context.Context, swarmID, memberID, action string) (MemberView, error) {
	entry, err := s.store.GetSwarm(swarmID)
	if err != nil {
		return MemberView{}, err
	}
	act := strings.ToLower(strings.TrimSpace(action))
	if act != "start" && act != "restart" && act != "stop" {
		return MemberView{}, fmt.Errorf("%w: invalid session action %q (want start|restart|stop)", ErrInvalid, action)
	}

	resolvedID, err := s.resolveMemberID(swarmID, memberID)
	if err != nil {
		return MemberView{}, err
	}
	memberID = resolvedID

	mu := s.memberLock(swarmID, memberID)
	mu.Lock()
	defer mu.Unlock()

	var member Member
	err = s.store.WithInstance(swarmID, func(db *InstanceDB) error {
		var getErr error
		member, getErr = db.GetMember(memberID)
		return getErr
	})
	if err != nil {
		return MemberView{}, err
	}
	if member.Retired {
		return MemberView{}, fmt.Errorf("%w: member %s is retired", ErrInvalid, memberID)
	}

	switch act {
	case "stop":
		s.stopSessionBestEffort(ctx, swarmID, memberID, member.SessionID)
		member = s.clearSessionInDB(swarmID, memberID, member)
		view := buildMemberView(member, RuntimeObservation{State: StateOffline}, s.countUnreadBestEffort(swarmID, memberID))
		s.events.Publish(swarmID, EventMemberUpdated, view)
		return view, nil

	case "start":
		if member.SessionID != "" {
			obs := s.observeMember(ctx, member)
			if obs.State != StateOffline {
				return buildMemberView(member, obs, s.countUnreadBestEffort(swarmID, memberID)), nil
			}
			// Reap the exited/dead PTY session before creating a replacement so roami-term never accumulates zombies.
			s.stopSessionBestEffort(ctx, swarmID, memberID, member.SessionID)
			member = s.clearSessionInDB(swarmID, memberID, member)
		}
		view, launchErr := s.launchMemberLocked(ctx, entry, member)
		if launchErr == nil {
			s.resetReviveBackoffBestEffort(swarmID, memberID)
		}
		return view, launchErr

	case "restart":
		s.stopSessionBestEffort(ctx, swarmID, memberID, member.SessionID)
		member = s.clearSessionInDB(swarmID, memberID, member)
		view, launchErr := s.launchMemberLocked(ctx, entry, member)
		if launchErr == nil {
			s.resetReviveBackoffBestEffort(swarmID, memberID)
		}
		return view, launchErr
	}
	return MemberView{}, fmt.Errorf("%w: unsupported action %q", ErrInvalid, action)
}

// RetireMember stops any active session and marks the member retired while preserving history.
func (s *Service) RetireMember(ctx context.Context, swarmID, memberID string) (MemberView, error) {
	if _, err := s.store.GetSwarm(swarmID); err != nil {
		return MemberView{}, err
	}

	resolvedID, err := s.resolveMemberID(swarmID, memberID)
	if err != nil {
		return MemberView{}, err
	}
	memberID = resolvedID

	mu := s.memberLock(swarmID, memberID)
	mu.Lock()
	defer mu.Unlock()

	var member Member
	err = s.store.WithInstance(swarmID, func(db *InstanceDB) error {
		var getErr error
		member, getErr = db.GetMember(memberID)
		return getErr
	})
	if err != nil {
		return MemberView{}, err
	}

	s.stopSessionBestEffort(ctx, swarmID, memberID, member.SessionID)

	var retired Member
	err = s.store.WithInstance(swarmID, func(db *InstanceDB) error {
		var retErr error
		retired, retErr = db.RetireMember(memberID)
		return retErr
	})
	if err != nil {
		return MemberView{}, err
	}
	view := buildMemberView(retired, RuntimeObservation{State: StateOffline}, 0)
	s.events.Publish(swarmID, EventMemberUpdated, view)
	return view, nil
}

// EnsureRunning guarantees a non-paused, non-retired member in an active unpaused Swarm has
// a live runtime session, launching it on demand when offline.
func (s *Service) EnsureRunning(ctx context.Context, swarmID, memberID string) (MemberView, error) {
	entry, err := s.store.GetSwarm(swarmID)
	if err != nil {
		return MemberView{}, err
	}
	resolvedID, err := s.resolveMemberID(swarmID, memberID)
	if err != nil {
		return MemberView{}, err
	}
	memberID = resolvedID

	mu := s.memberLock(swarmID, memberID)
	mu.Lock()
	defer mu.Unlock()
	return s.ensureRunningLocked(ctx, entry, memberID)
}

func (s *Service) ensureRunningLocked(ctx context.Context, entry SwarmEntry, memberID string) (MemberView, error) {
	var member Member
	var unread int
	err := s.store.WithInstance(entry.ID, func(db *InstanceDB) error {
		var getErr error
		member, getErr = db.GetMember(memberID)
		if getErr != nil {
			return getErr
		}
		unread, _ = db.CountUnreadMessages(memberID)
		return nil
	})
	if err != nil {
		return MemberView{}, err
	}
	if entry.Paused || entry.Archived || member.Paused || member.Retired {
		return buildMemberView(member, s.observeMember(ctx, member), unread), nil
	}
	if member.SessionID != "" {
		obs := s.observeMember(ctx, member)
		if obs.State != StateOffline {
			return buildMemberView(member, obs, unread), nil
		}
		s.stopSessionBestEffort(ctx, entry.ID, member.ID, member.SessionID)
		member = s.clearSessionInDB(entry.ID, member.ID, member)
	}
	return s.launchMemberLocked(ctx, entry, member)
}

func (s *Service) launchMemberSessionLocked(ctx context.Context, entry SwarmEntry, member Member) (Member, int, error) {
	if s.driver == nil {
		return Member{}, 0, fmt.Errorf("%w: runtime driver is not configured", ErrLaunchFailed)
	}

	var teammates []string
	_ = s.store.WithInstance(entry.ID, func(db *InstanceDB) error {
		all, err := db.ListMembers(false)
		if err != nil {
			return err
		}
		teammates = make([]string, 0, len(all))
		for _, m := range all {
			if m.ID != member.ID {
				teammates = append(teammates, m.Name)
			}
		}
		return nil
	})

	req := LaunchRequest{
		SwarmID:    entry.ID,
		SwarmName:  entry.Name,
		SwarmSlug:  entry.Slug,
		ProjectID:  entry.ProjectID,
		ProjectDir: entry.ProjectDir,
		Member:     member,
		Teammates:  teammates,
	}
	req.BootstrapText = BuildBootstrapPrompt(req)

	sessionID, err := s.driver.Launch(ctx, req)
	if err != nil {
		if !errors.Is(err, ErrLaunchFailed) {
			err = fmt.Errorf("%w: %v", ErrLaunchFailed, err)
		}
		return Member{}, 0, err
	}

	var saved Member
	var unread int
	saveErr := s.store.WithInstance(entry.ID, func(db *InstanceDB) error {
		var setErr error
		saved, setErr = db.SetMemberSession(member.ID, sessionID, "")
		if setErr != nil {
			return setErr
		}
		unread, _ = db.CountUnreadMessages(member.ID)
		return nil
	})
	if saveErr != nil {
		s.stopSessionBestEffort(ctx, entry.ID, member.ID, sessionID)
		return Member{}, 0, saveErr
	}
	return saved, unread, nil
}

type staleMemberSessionCleaner interface {
	CleanupStaleMemberSessions(ctx context.Context, swarmID, memberID, activeSessionID string) int
}

func (s *Service) launchMemberLocked(ctx context.Context, entry SwarmEntry, member Member) (MemberView, error) {
	saved, unread, err := s.launchMemberSessionLocked(ctx, entry, member)
	if err != nil {
		if errors.Is(err, ErrLaunchFailed) {
			return s.recordLaunchFailureLocked(entry.ID, member, err)
		}
		return MemberView{}, err
	}
	if cleaner, ok := s.driver.(staleMemberSessionCleaner); ok && saved.SessionID != "" {
		if cleaned := cleaner.CleanupStaleMemberSessions(ctx, entry.ID, saved.ID, saved.SessionID); cleaned > 0 {
			log.Printf("swarm %s: cleaned %d stale duplicate session(s) for member %s", entry.ID, cleaned, saved.ID)
		}
	}

	obs := s.observeMember(ctx, saved)
	view := buildMemberView(saved, obs, unread)
	s.events.Publish(entry.ID, EventMemberUpdated, view)
	return view, nil
}

func (s *Service) recordLaunchFailureLocked(swarmID string, member Member, launchErr error) (MemberView, error) {
	saved := member
	saved.SessionID = ""
	saved.LastError = launchErr.Error()
	var unread int
	_ = s.store.WithInstance(swarmID, func(db *InstanceDB) error {
		if updated, err := db.SetMemberSession(member.ID, "", launchErr.Error()); err == nil {
			saved = updated
		}
		unread, _ = db.CountUnreadMessages(member.ID)
		return nil
	})
	view := buildMemberView(saved, RuntimeObservation{State: StateOffline}, unread)
	s.events.Publish(swarmID, EventMemberUpdated, view)
	return view, launchErr
}

func (s *Service) stopSessionBestEffort(ctx context.Context, swarmID, memberID, sessionID string) {
	if strings.TrimSpace(sessionID) == "" || s.driver == nil {
		return
	}
	if err := s.driver.Stop(ctx, sessionID); err != nil {
		log.Printf("swarm %s: stop old session %s for member %s failed (continuing): %v", swarmID, sessionID, memberID, err)
	}
}

func (s *Service) clearSessionInDB(swarmID, memberID string, fallback Member) Member {
	out := fallback
	out.SessionID = ""
	_ = s.store.WithInstance(swarmID, func(db *InstanceDB) error {
		if m, err := db.SetMemberSession(memberID, "", fallback.LastError); err == nil {
			out = m
		}
		return nil
	})
	return out
}

func (s *Service) observeMember(ctx context.Context, m Member) RuntimeObservation {
	if strings.TrimSpace(m.SessionID) == "" || s.driver == nil {
		return RuntimeObservation{State: StateOffline}
	}
	obs, err := s.driver.Observe(ctx, m.SessionID)
	if err != nil {
		return RuntimeObservation{State: StateOffline}
	}
	if obs.State == "" {
		obs.State = StateOffline
	}
	return obs
}

func (s *Service) countUnreadBestEffort(swarmID, memberID string) int {
	var n int
	_ = s.store.WithInstance(swarmID, func(db *InstanceDB) error {
		var err error
		n, err = db.CountUnreadMessages(memberID)
		return err
	})
	return n
}

func (s *Service) resetReviveBackoffBestEffort(swarmID, memberID string) {
	_ = s.store.WithInstance(swarmID, func(db *InstanceDB) error {
		st, err := db.GetTickState(memberID)
		if err != nil {
			return err
		}
		if st.ReviveCount == 0 && st.NextReviveMS == 0 {
			return nil
		}
		st.ReviveCount = 0
		st.NextReviveMS = 0
		_, err = db.SaveTickState(st)
		return err
	})
}

func (s *Service) buildMemberViewForSwarm(swarmID string, m Member, obs RuntimeObservation, unread int) MemberView {
	view := buildMemberView(m, obs, unread)
	if step := s.activeSwitchStep(swarmID, m.ID); step > 0 {
		view.RuntimeState = StateSwitching
		view.SwitchStep = step
	}
	return view
}

func buildMemberView(m Member, obs RuntimeObservation, unread int) MemberView {
	state := obs.State
	if state == "" {
		state = StateOffline
	}
	var lastActMS int64
	if !obs.LastActivityAt.IsZero() {
		lastActMS = obs.LastActivityAt.UnixMilli()
	}
	return MemberView{
		Member:         m,
		RuntimeState:   state,
		LastActivityMS: lastActMS,
		UnreadCount:    unread,
	}
}

// ==================== 3. Task Board ====================

// ListTasks returns task board items matching filter.
func (s *Service) ListTasks(ctx context.Context, swarmID string, filter TaskFilter) ([]Task, error) {
	if _, err := s.store.GetSwarm(swarmID); err != nil {
		return nil, err
	}
	var out []Task
	err := s.store.WithInstance(swarmID, func(db *InstanceDB) error {
		if ref := strings.TrimSpace(filter.AssigneeMemberID); ref != "" {
			if m, mErr := db.ResolveMember(ref, true); mErr == nil {
				filter.AssigneeMemberID = m.ID
			} else if !errors.Is(mErr, ErrMemberMissing) {
				return mErr
			}
		}
		var listErr error
		out, listErr = db.ListTasks(filter)
		return listErr
	})
	return out, err
}

// CreateTask creates a task, wakes its assigned unpaused member on demand, and alerts humans
// if NeedHuman is true.
func (s *Service) CreateTask(ctx context.Context, swarmID string, req CreateTaskRequest) (Task, error) {
	entry, err := s.store.GetSwarm(swarmID)
	if err != nil {
		return Task{}, err
	}

	var created Task
	var assigneeName string
	err = s.store.WithInstance(swarmID, func(db *InstanceDB) error {
		assigneeID := strings.TrimSpace(req.AssigneeMemberID)
		if assigneeID != "" {
			m, getErr := db.ResolveMember(assigneeID, false)
			if getErr != nil {
				if errors.Is(getErr, ErrMemberMissing) {
					// Distinguish retired exact-ID match for clear error message.
					if retired, rErr := db.GetMember(assigneeID); rErr == nil && retired.Retired {
						return fmt.Errorf("%w: assignee %s is retired", ErrInvalid, assigneeID)
					}
				}
				return getErr
			}
			assigneeID = m.ID
			assigneeName = m.Name
		}
		var createErr error
		created, createErr = db.CreateTask(Task{
			Title:            req.Title,
			Description:      req.Description,
			AssigneeMemberID: assigneeID,
			Status:           req.Status,
			NeedHuman:        req.NeedHuman,
			CreatedBy:        req.CreatedBy,
		})
		return createErr
	})
	if err != nil {
		return Task{}, err
	}

	s.events.Publish(swarmID, EventTaskUpdated, created)

	if created.AssigneeMemberID != "" && !entry.Paused && created.Status != TaskDone {
		_, _ = s.EnsureRunning(ctx, swarmID, created.AssigneeMemberID)
	}
	if created.NeedHuman {
		s.emitHumanAlert(ctx, HumanAlert{
			SwarmID:    entry.ID,
			SwarmName:  entry.Name,
			MemberID:   created.AssigneeMemberID,
			MemberName: assigneeName,
			Reason:     "task_need_human",
			Body:       created.Title,
		})
	}
	return created, nil
}

// UpdateTask mutates a task (incrementing version), wakes a newly assigned unpaused member,
// and triggers OnHumanAlert when need_human is set.
func (s *Service) UpdateTask(ctx context.Context, swarmID, taskID string, req UpdateTaskRequest) (Task, error) {
	entry, err := s.store.GetSwarm(swarmID)
	if err != nil {
		return Task{}, err
	}

	var prev, updated Task
	var assigneeName string
	err = s.store.WithInstance(swarmID, func(db *InstanceDB) error {
		var getErr error
		prev, getErr = db.GetTask(taskID)
		if getErr != nil {
			return getErr
		}
		var resolvedAssignee *string
		if req.AssigneeMemberID != nil {
			aid := strings.TrimSpace(*req.AssigneeMemberID)
			if aid != "" {
				m, mErr := db.ResolveMember(aid, false)
				if mErr != nil {
					if errors.Is(mErr, ErrMemberMissing) {
						if retired, rErr := db.GetMember(aid); rErr == nil && retired.Retired {
							return fmt.Errorf("%w: assignee %s is retired", ErrInvalid, aid)
						}
					}
					return mErr
				}
				resolved := m.ID
				resolvedAssignee = &resolved
			} else {
				empty := ""
				resolvedAssignee = &empty
			}
		}
		updated, getErr = db.UpdateTask(taskID, TaskPatch{
			Title:            req.Title,
			Description:      req.Description,
			AssigneeMemberID: resolvedAssignee,
			Status:           req.Status,
			NeedHuman:        req.NeedHuman,
		})
		if getErr != nil {
			return getErr
		}
		if updated.AssigneeMemberID != "" {
			if m, mErr := db.GetMember(updated.AssigneeMemberID); mErr == nil {
				assigneeName = m.Name
			}
		}
		return nil
	})
	if err != nil {
		return Task{}, err
	}

	s.events.Publish(swarmID, EventTaskUpdated, updated)

	if updated.AssigneeMemberID != "" && !entry.Paused && updated.Status != TaskDone {
		if updated.AssigneeMemberID != prev.AssigneeMemberID || updated.Status != prev.Status {
			_, _ = s.EnsureRunning(ctx, swarmID, updated.AssigneeMemberID)
		}
	}
	if updated.NeedHuman && (!prev.NeedHuman || (req.NeedHuman != nil && *req.NeedHuman)) {
		s.emitHumanAlert(ctx, HumanAlert{
			SwarmID:    entry.ID,
			SwarmName:  entry.Name,
			MemberID:   updated.AssigneeMemberID,
			MemberName: assigneeName,
			Reason:     "task_need_human",
			Body:       updated.Title,
		})
	}
	return updated, nil
}

// ==================== 4. Message Bus ====================

// ListMessages queries group chat (when RecipientMemberID and Kinds are empty),
// global Swarm messages matching Kinds (when RecipientMemberID is empty and Kinds is non-empty),
// or a member's direct messages (when RecipientMemberID is set).
func (s *Service) ListMessages(ctx context.Context, swarmID string, req ListMessagesRequest) ([]Message, error) {
	if _, err := s.store.GetSwarm(swarmID); err != nil {
		return nil, err
	}
	var kinds []MessageKind
	if len(req.Kinds) > 0 {
		seen := make(map[MessageKind]struct{}, len(req.Kinds))
		kinds = make([]MessageKind, 0, len(req.Kinds))
		for _, raw := range req.Kinds {
			k := MessageKind(strings.ToLower(strings.TrimSpace(string(raw))))
			if !validMessageKind(k) {
				return nil, fmt.Errorf("%w: invalid message kind %q", ErrInvalid, raw)
			}
			if _, ok := seen[k]; !ok {
				seen[k] = struct{}{}
				kinds = append(kinds, k)
			}
		}
	}
	var out []Message
	err := s.store.WithInstance(swarmID, func(db *InstanceDB) error {
		var listErr error
		recipient := strings.TrimSpace(req.RecipientMemberID)
		if recipient != "" {
			if m, mErr := db.ResolveMember(recipient, true); mErr == nil {
				recipient = m.ID
			} else if !errors.Is(mErr, ErrMemberMissing) {
				return mErr
			}
		}
		switch {
		case recipient != "":
			out, listErr = db.ListDirectMessagesWithKinds(recipient, kinds, req.AfterID, req.BeforeID, req.Limit)
		case len(kinds) > 0:
			out, listErr = db.ListMessages(MessageFilter{
				Kinds:    kinds,
				AfterID:  req.AfterID,
				BeforeID: req.BeforeID,
				Limit:    req.Limit,
			})
		default:
			out, listErr = db.ListGroupMessages(req.AfterID, req.BeforeID, req.Limit)
		}
		return listErr
	})
	return out, err
}

// SendMessage persists a group or direct message, parses @mentions, enforces the inter-member
// hop limit, triggers OnHumanAlert on @human/hop overflow, and delivers or queues wakeup
// for unpaused target members.
func (s *Service) SendMessage(ctx context.Context, swarmID string, req SendMessageRequest) (Message, error) {
	entry, err := s.store.GetSwarm(swarmID)
	if err != nil {
		return Message{}, err
	}
	body := strings.TrimSpace(req.Body)
	if body == "" {
		return Message{}, fmt.Errorf("%w: message body is required", ErrInvalid)
	}

	recipientID := strings.TrimSpace(req.RecipientMemberID)
	authorMemberID := strings.TrimSpace(req.AuthorMemberID)

	var created Message
	var parsed ParsedMentions
	var targetIDs []string
	var hopLimitHit bool

	err = s.store.WithInstance(swarmID, func(db *InstanceDB) error {
		activeMembers, listErr := db.ListMembers(false)
		if listErr != nil {
			return listErr
		}

		authorKind := req.AuthorKind
		authorName := strings.TrimSpace(req.AuthorName)
		authorExecutor := ""
		authorModel := ""
		if authorMemberID != "" {
			author, getErr := db.ResolveMember(authorMemberID, false)
			if getErr != nil {
				return getErr
			}
			authorMemberID = author.ID
			authorKind = AuthorMember
			if authorName == "" {
				authorName = author.Name
			}
			authorExecutor = author.Executor
			authorModel = author.Model
		} else if authorKind == AuthorSystem {
			if authorName == "" {
				authorName = authorFallback(AuthorSystem)
			}
		} else {
			authorKind = AuthorHuman
			if authorName == "" {
				authorName = authorFallback(AuthorHuman)
			}
		}

		kind := MsgGroup
		if recipientID != "" {
			kind = MsgDirect
			recipient, getErr := db.ResolveMember(recipientID, false)
			if getErr != nil {
				if errors.Is(getErr, ErrMemberMissing) {
					if retired, rErr := db.GetMember(recipientID); rErr == nil && retired.Retired {
						return fmt.Errorf("%w: recipient member %s is retired", ErrInvalid, recipientID)
					}
				}
				return getErr
			}
			recipientID = recipient.ID
			parsed = ParseMentions(body, activeMembers, authorMemberID)
			if recipient.ID != authorMemberID {
				targetIDs = []string{recipient.ID}
			}
		} else {
			parsed = ParseMentions(body, activeMembers, authorMemberID)
			targetIDs = parsed.WakeupMemberIDs
		}

		hopCount := 0
		if authorKind == AuthorMember && len(targetIDs) > 0 {
			prevHop, hopErr := latestConversationHop(db, authorMemberID, recipientID)
			if hopErr != nil {
				return hopErr
			}
			hopCount = prevHop + 1
			if hopCount >= s.maxMentionHops {
				hopLimitHit = true
			}
		}

		var createErr error
		created, createErr = db.CreateMessage(Message{
			Kind:              kind,
			AuthorKind:        authorKind,
			AuthorMemberID:    authorMemberID,
			AuthorName:        authorName,
			AuthorExecutor:    authorExecutor,
			AuthorModel:       authorModel,
			RecipientMemberID: recipientID,
			Body:              body,
			Mentions:          parsed.Tokens,
			HopCount:          hopCount,
			CreatedMS:         s.nowTime().UnixMilli(),
		})
		return createErr
	})
	if err != nil {
		return Message{}, err
	}

	s.events.Publish(swarmID, EventMessageCreated, created)

	if parsed.MentionsHuman {
		s.emitHumanAlert(ctx, HumanAlert{
			SwarmID:    entry.ID,
			SwarmName:  entry.Name,
			MemberID:   created.AuthorMemberID,
			MemberName: created.AuthorName,
			Reason:     "mention_human",
			Body:       created.Body,
			CreatedMS:  created.CreatedMS,
		})
	} else if hopLimitHit {
		s.emitHumanAlert(ctx, HumanAlert{
			SwarmID:    entry.ID,
			SwarmName:  entry.Name,
			MemberID:   created.AuthorMemberID,
			MemberName: created.AuthorName,
			Reason:     "mention_hop_limit",
			Body:       created.Body,
			CreatedMS:  created.CreatedMS,
		})
	}

	if !hopLimitHit && !entry.Paused && len(targetIDs) > 0 {
		for _, tid := range targetIDs {
			s.deliverOrWakeMember(ctx, entry, tid, created.ID)
		}
	}

	return created, nil
}

// deliverOrWakeMember inspects a target member's runtime state:
// - StateWorking: leave queued for the 3s scheduler inbox flush;
// - StateIdle: deliver pending messages immediately and advance last_delivered_msg_id;
// - StateOffline: auto-launch via EnsureRunning and deliver pending messages.
func (s *Service) deliverOrWakeMember(ctx context.Context, entry SwarmEntry, memberID string, upToMsgID int64) {
	if s.driver == nil || entry.Paused || entry.Archived {
		return
	}
	mu := s.memberLock(entry.ID, memberID)
	mu.Lock()
	defer mu.Unlock()

	var member Member
	err := s.store.WithInstance(entry.ID, func(db *InstanceDB) error {
		var getErr error
		member, getErr = db.GetMember(memberID)
		return getErr
	})
	if err != nil || member.Paused || member.Retired {
		return
	}

	obs := s.observeMember(ctx, member)
	switch obs.State {
	case StateWorking:
		// Never interrupt an actively working member; scheduler flushes once idle.
		return

	case StateOffline:
		view, launchErr := s.ensureRunningLocked(ctx, entry, memberID)
		if launchErr != nil || strings.TrimSpace(view.SessionID) == "" {
			return
		}
		member = view.Member
	}

	s.deliverPendingToSessionLocked(ctx, entry.ID, member, upToMsgID)
}

func (s *Service) deliverPendingToSessionLocked(ctx context.Context, swarmID string, member Member, maxID int64) {
	if strings.TrimSpace(member.SessionID) == "" || s.driver == nil {
		return
	}
	var pending []Message
	var highWatermark int64
	err := s.store.WithInstance(swarmID, func(db *InstanceDB) error {
		read, readErr := db.GetMemberRead(member.ID)
		if readErr != nil {
			return readErr
		}
		msgs, listErr := db.ListInboxMessages(member.ID, read.LastDeliveredMsgID, maxInboxBatchLimit)
		if listErr != nil {
			return listErr
		}
		for _, m := range msgs {
			if maxID > 0 && m.ID > maxID {
				break
			}
			highWatermark = m.ID
			if shouldDeliverMessageToMember(m, member.ID, s.maxMentionHops) {
				pending = append(pending, m)
			}
		}
		return nil
	})
	if err != nil || highWatermark == 0 {
		return
	}
	if len(pending) == 0 {
		_ = s.store.WithInstance(swarmID, func(db *InstanceDB) error {
			_, advErr := db.AdvanceDeliveredMsgID(member.ID, highWatermark)
			return advErr
		})
		return
	}

	text := BuildInboxDeliveryText(pending)
	reqID := fmt.Sprintf("swarm-%s-inbox-%d", member.ID, highWatermark)
	if sendErr := s.driver.SendText(ctx, member.SessionID, reqID, text); sendErr != nil {
		log.Printf("swarm %s: deliver inbox to %s (%s) failed: %v", swarmID, member.Name, member.SessionID, sendErr)
		return
	}
	_ = s.store.WithInstance(swarmID, func(db *InstanceDB) error {
		_, advErr := db.AdvanceDeliveredMsgID(member.ID, highWatermark)
		return advErr
	})
}

// PullInbox returns inbox messages for memberID and optionally advances last_read_msg_id.
func (s *Service) PullInbox(ctx context.Context, swarmID, memberID string, unreadOnly, markRead bool) ([]Message, error) {
	if _, err := s.store.GetSwarm(swarmID); err != nil {
		return nil, err
	}
	var out []Message
	err := s.store.WithInstance(swarmID, func(db *InstanceDB) error {
		m, mErr := db.ResolveMember(memberID, true)
		if mErr != nil {
			return mErr
		}
		memberID = m.ID
		read, readErr := db.GetMemberRead(memberID)
		if readErr != nil {
			return readErr
		}
		afterID := int64(0)
		if unreadOnly {
			afterID = read.LastReadMsgID
		}
		msgs, listErr := db.ListInboxMessages(memberID, afterID, maxInboxBatchLimit)
		if listErr != nil {
			return listErr
		}
		out = msgs
		if markRead && len(msgs) > 0 {
			if _, advErr := db.AdvanceReadMsgID(memberID, msgs[len(msgs)-1].ID); advErr != nil {
				return advErr
			}
		}
		return nil
	})
	return out, err
}

// ==================== 5. Artifact Registry ====================

// ListArtifacts returns submitted deliverables/evidence matching filter in reverse chronological order.
func (s *Service) ListArtifacts(ctx context.Context, swarmID string, filter ArtifactFilter) ([]Artifact, error) {
	if _, err := s.store.GetSwarm(swarmID); err != nil {
		return nil, err
	}
	var out []Artifact
	err := s.store.WithInstance(swarmID, func(db *InstanceDB) error {
		var listErr error
		out, listErr = db.ListArtifacts(filter)
		return listErr
	})
	return out, err
}

// SubmitArtifact validates path governance redlines and symlink safety within project_dir,
// hashes the real file with SHA256, atomically upserts the artifact record, and posts a concise
// system announcement into group chat for conversational review.
func (s *Service) SubmitArtifact(ctx context.Context, swarmID string, req SubmitArtifactRequest) (SubmitArtifactResult, error) {
	entry, err := s.store.GetSwarm(swarmID)
	if err != nil {
		return SubmitArtifactResult{}, err
	}
	kind, err := NormalizeArtifactKind(req.Kind)
	if err != nil {
		return SubmitArtifactResult{}, err
	}
	cleanRel, err := validateArtifactRelPath(req.Path)
	if err != nil {
		return SubmitArtifactResult{}, err
	}
	warnings, err := validateArtifactGovernance(cleanRel, entry.Slug)
	if err != nil {
		return SubmitArtifactResult{}, err
	}

	size, digest, err := verifyAndHashArtifactFile(entry.ProjectDir, cleanRel)
	if err != nil {
		return SubmitArtifactResult{}, err
	}
	if size == 0 {
		warnings = append(warnings, fmt.Sprintf("artifact %q is empty (0 bytes)", cleanRel))
	}

	var created Artifact
	var broadcast Message
	err = s.store.WithInstance(swarmID, func(db *InstanceDB) error {
		memberID := strings.TrimSpace(req.MemberID)
		memberName := strings.TrimSpace(req.MemberName)
		if memberID != "" {
			m, mErr := db.ResolveMember(memberID, false)
			if mErr != nil {
				return mErr
			}
			memberID = m.ID
			if memberName == "" {
				memberName = m.Name
			}
		}
		if memberName == "" {
			memberName = authorFallback(AuthorHuman)
		}

		taskID := strings.TrimSpace(req.TaskID)
		if taskID != "" {
			if _, tErr := db.GetTask(taskID); tErr != nil {
				return tErr
			}
		} else if memberID != "" {
			doing, tErr := db.ListTasks(TaskFilter{
				AssigneeMemberID: memberID,
				Statuses:         []TaskStatus{TaskDoing},
			})
			if tErr == nil && len(doing) == 1 {
				taskID = doing[0].ID
			}
		}

		nowMS := s.nowTime().UnixMilli()
		var artErr error
		created, artErr = db.CreateArtifact(Artifact{
			TaskID:              taskID,
			MemberID:            memberID,
			MemberName:          memberName,
			Path:                cleanRel,
			Summary:             strings.TrimSpace(req.Summary),
			SHA256:              digest,
			Bytes:               size,
			Kind:                kind,
			CreatedMS:           nowMS,
			UpdatedMS:           nowMS,
			UpdatedByMemberID:   memberID,
			UpdatedByMemberName: memberName,
		})
		if artErr != nil {
			return artErr
		}

		actorName := memberName
		if created.Revision > 1 {
			body := fmt.Sprintf("%s 更新了产物（v%d）：`%s`", actorName, created.Revision, created.Path)
			if created.Summary != "" {
				body += " — " + created.Summary
			}
			broadcast, artErr = db.CreateMessage(Message{
				Kind:       MsgSystem,
				AuthorKind: AuthorSystem,
				AuthorName: authorFallback(AuthorSystem),
				Body:       body,
				CreatedMS:  nowMS,
			})
			return artErr
		}
		body := fmt.Sprintf("%s 提交了产物：`%s`", actorName, created.Path)
		if created.Summary != "" {
			body += " — " + created.Summary
		}
		broadcast, artErr = db.CreateMessage(Message{
			Kind:       MsgSystem,
			AuthorKind: AuthorSystem,
			AuthorName: authorFallback(AuthorSystem),
			Body:       body,
			CreatedMS:  nowMS,
		})
		return artErr
	})
	if err != nil {
		return SubmitArtifactResult{}, err
	}

	s.events.Publish(swarmID, EventArtifactCreated, created)
	s.events.Publish(swarmID, EventMessageCreated, broadcast)
	return SubmitArtifactResult{
		Artifact: created,
		Warnings: warnings,
	}, nil
}

// ArchiveArtifact toggles the archived flag on an artifact record (without touching disk files).
func (s *Service) ArchiveArtifact(ctx context.Context, swarmID, artifactID string, archived bool) (Artifact, error) {
	if _, err := s.store.GetSwarm(swarmID); err != nil {
		return Artifact{}, err
	}
	var updated Artifact
	err := s.store.WithInstance(swarmID, func(db *InstanceDB) error {
		var updErr error
		updated, updErr = db.ArchiveArtifact(artifactID, archived)
		return updErr
	})
	if err != nil {
		return Artifact{}, err
	}
	s.events.Publish(swarmID, EventArtifactUpdated, updated)
	return updated, nil
}

// DeleteArtifact removes an artifact record from the Swarm DB without deleting the file on disk.
func (s *Service) DeleteArtifact(ctx context.Context, swarmID, artifactID string) error {
	if _, err := s.store.GetSwarm(swarmID); err != nil {
		return err
	}
	err := s.store.WithInstance(swarmID, func(db *InstanceDB) error {
		return db.DeleteArtifact(artifactID)
	})
	if err != nil {
		return err
	}
	s.events.Publish(swarmID, EventArtifactDeleted, map[string]any{"artifactId": artifactID, "id": artifactID})
	return nil
}

// validateArtifactGovernance enforces business-neutral artifact redlines and returns
// non-blocking warnings for paths outside .roami/teams/<teamSlug>/deliverables/.
func validateArtifactGovernance(cleanRel, teamSlug string) ([]string, error) {
	// 1. Host internal directories
	for _, forbiddenPrefix := range []string{".roami/okr", ".roami/tmp", ".roami/archive", ".roami/cache"} {
		if cleanRel == forbiddenPrefix || strings.HasPrefix(cleanRel, forbiddenPrefix+"/") {
			return nil, fmt.Errorf("%w: artifact path %q is inside host internal directory %s", ErrInvalid, cleanRel, forbiddenPrefix)
		}
	}

	// 2. .roami/teams/... cross-team and non-deliverables isolation
	if cleanRel == ".roami/teams" || strings.HasPrefix(cleanRel, ".roami/teams/") {
		rest := strings.TrimPrefix(cleanRel, ".roami/teams/")
		parts := strings.SplitN(rest, "/", 2)
		if len(parts) < 2 || parts[0] == "" {
			return nil, fmt.Errorf("%w: artifact path %q is not a deliverable file", ErrInvalid, cleanRel)
		}
		segTeam := parts[0]
		sub := parts[1]
		if teamSlug == "" || segTeam != teamSlug {
			return nil, fmt.Errorf("%w: artifact path %q belongs to another team (%s)", ErrInvalid, cleanRel, segTeam)
		}
		if sub != "deliverables" && !strings.HasPrefix(sub, "deliverables/") {
			return nil, fmt.Errorf("%w: artifact path %q is inside non-deliverable team area (.roami/teams/%s/%s)", ErrInvalid, cleanRel, teamSlug, sub)
		}
	}

	// 3. .git/ and build/runtime cache directory segments
	segments := strings.Split(cleanRel, "/")
	for _, seg := range segments {
		switch seg {
		case ".git":
			return nil, fmt.Errorf("%w: artifact path %q is inside .git directory", ErrInvalid, cleanRel)
		case "__pycache__", "node_modules", ".pytest_cache":
			return nil, fmt.Errorf("%w: artifact path %q is inside build/cache directory %s", ErrInvalid, cleanRel, seg)
		}
	}

	// 4. Explicit secrets / credentials and temp/backup files
	base := path.Base(cleanRel)
	lowBase := strings.ToLower(base)
	switch lowBase {
	case ".env", ".env.local", ".env.production", "id_rsa", "id_ed25519", "credentials.json":
		return nil, fmt.Errorf("%w: artifact path %q is a forbidden secret/credential file", ErrInvalid, cleanRel)
	}
	if strings.HasSuffix(lowBase, ".pem") || strings.HasSuffix(lowBase, ".key") {
		return nil, fmt.Errorf("%w: artifact path %q is a forbidden key/certificate file", ErrInvalid, cleanRel)
	}
	if strings.HasSuffix(lowBase, ".tmp") || strings.HasSuffix(lowBase, ".swp") || strings.HasSuffix(lowBase, ".bak") || strings.HasSuffix(base, "~") {
		return nil, fmt.Errorf("%w: artifact path %q is a temporary/backup file", ErrInvalid, cleanRel)
	}

	// Non-blocking warning if outside .roami/teams/<teamSlug>/deliverables/
	var warnings []string
	if teamSlug != "" {
		deliverablesPrefix := ".roami/teams/" + teamSlug + "/deliverables/"
		if !strings.HasPrefix(cleanRel, deliverablesPrefix) {
			warnings = append(warnings, fmt.Sprintf("artifact %q is outside team deliverables directory (%s)", cleanRel, deliverablesPrefix))
		}
	}
	return warnings, nil
}

// verifyAndHashArtifactFile pins projectDir with os.OpenRoot and opens cleanRel atomically
// without following symlinks (O_NOFOLLOW + O_NONBLOCK), eliminating path/symlink TOCTOU races.
func verifyAndHashArtifactFile(projectDir, cleanRel string) (int64, string, error) {
	root, err := os.OpenRoot(projectDir)
	if err != nil {
		return 0, "", fmt.Errorf("%w: project directory unavailable: %v", ErrInvalid, err)
	}
	defer root.Close()

	f, err := fsguard.OpenRootReadNoFollow(root, cleanRel)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return 0, "", fmt.Errorf("%w: artifact file %q does not exist", ErrInvalid, cleanRel)
		}
		if isRootEscapeOrSymlinkError(root, cleanRel, err) {
			return 0, "", fmt.Errorf("%w: artifact path %q escapes project directory or is a symlink", ErrScopeMismatch, cleanRel)
		}
		return 0, "", fmt.Errorf("%w: open artifact %q: %v", ErrInvalid, cleanRel, err)
	}
	defer f.Close()

	info, err := f.Stat()
	if err != nil {
		return 0, "", fmt.Errorf("%w: stat artifact %q: %v", ErrInvalid, cleanRel, err)
	}
	if info.IsDir() {
		return 0, "", fmt.Errorf("%w: artifact path %q is a directory", ErrInvalid, cleanRel)
	}
	if !info.Mode().IsRegular() {
		return 0, "", fmt.Errorf("%w: artifact path %q is not a regular file", ErrInvalid, cleanRel)
	}

	h := sha256.New()
	n, err := io.Copy(h, f)
	if err != nil {
		return 0, "", fmt.Errorf("hash artifact %q: %w", cleanRel, err)
	}
	return n, hex.EncodeToString(h.Sum(nil)), nil
}

func isRootEscapeOrSymlinkError(root *os.Root, cleanRel string, openErr error) bool {
	if openErr == nil {
		return false
	}
	low := strings.ToLower(openErr.Error())
	if strings.Contains(low, "escapes from parent") ||
		strings.Contains(low, "symbolic link") ||
		strings.Contains(low, "symlink") ||
		strings.Contains(low, "too many levels") {
		return true
	}
	if linfo, err := root.Lstat(cleanRel); err == nil && linfo.Mode()&os.ModeSymlink != 0 {
		return true
	}
	return false
}

// ==================== 6. Cron Alarms ====================

// ListCrons returns cron jobs and one-shot alarms for swarmID.
func (s *Service) ListCrons(ctx context.Context, swarmID string, enabledOnly bool) ([]CronJob, error) {
	if _, err := s.store.GetSwarm(swarmID); err != nil {
		return nil, err
	}
	var out []CronJob
	err := s.store.WithInstance(swarmID, func(db *InstanceDB) error {
		var listErr error
		out, listErr = db.ListCrons(enabledOnly)
		return listErr
	})
	return out, err
}

// AddCron validates and creates either a 5-field periodic cron job or a one-shot alarm.
func (s *Service) AddCron(ctx context.Context, swarmID string, req AddCronRequest) (CronJob, error) {
	if _, err := s.store.GetSwarm(swarmID); err != nil {
		return CronJob{}, err
	}
	deliveryMode, err := NormalizeCronDeliveryMode(req.DeliveryMode)
	if err != nil {
		return CronJob{}, err
	}
	now := s.nowTime()
	schedule, tz, runAtMS, nextRunMS, err := ResolveCronTrigger(req.Schedule, req.Timezone, req.AfterSeconds, req.RunAtMS, now)
	if err != nil {
		return CronJob{}, err
	}

	var created CronJob
	err = s.store.WithInstance(swarmID, func(db *InstanceDB) error {
		targetRef := strings.TrimSpace(req.TargetMemberID)
		target, getErr := db.ResolveMember(targetRef, false)
		if getErr != nil {
			if errors.Is(getErr, ErrMemberMissing) {
				if retired, rErr := db.GetMember(targetRef); rErr == nil && retired.Retired {
					return fmt.Errorf("%w: target member %s is retired", ErrInvalid, targetRef)
				}
			}
			return getErr
		}
		created, getErr = db.CreateCron(CronJob{
			Name:           strings.TrimSpace(req.Name),
			TargetMemberID: target.ID,
			Schedule:       schedule,
			Timezone:       tz,
			RunAtMS:        runAtMS,
			Prompt:         req.Prompt,
			DeliveryMode:   deliveryMode,
			Enabled:        true,
			NextRunMS:      nextRunMS,
			CreatedBy:      req.CreatedBy,
			CreatedMS:      now.UnixMilli(),
		})
		return getErr
	})
	if err != nil {
		return CronJob{}, err
	}
	s.events.Publish(swarmID, EventSwarmUpdated, map[string]any{"cronAdded": created.ID})
	return created, nil
}

// UpdateCron mutates mutable fields on an existing cron job or one-shot reminder,
// atomically reading, validating, recalculating next_run_ms, and persisting in one transaction.
func (s *Service) UpdateCron(ctx context.Context, swarmID, cronID string, req UpdateCronRequest) (CronJob, error) {
	if _, err := s.store.GetSwarm(swarmID); err != nil {
		return CronJob{}, err
	}
	if req.Prompt != nil && strings.TrimSpace(*req.Prompt) == "" {
		return CronJob{}, fmt.Errorf("%w: cron prompt cannot be empty", ErrInvalid)
	}
	var normalizedTargetID *string
	if req.TargetMemberID != nil {
		tid := strings.TrimSpace(*req.TargetMemberID)
		if tid == "" {
			return CronJob{}, fmt.Errorf("%w: targetMemberId cannot be empty", ErrInvalid)
		}
		normalizedTargetID = &tid
	}
	var normalizedDeliveryMode *string
	if req.DeliveryMode != nil {
		mode, modeErr := NormalizeCronDeliveryMode(*req.DeliveryMode)
		if modeErr != nil {
			return CronJob{}, modeErr
		}
		normalizedDeliveryMode = &mode
	}
	now := s.nowTime()
	nowMS := now.UnixMilli()

	var updated CronJob
	err := s.store.WithInstance(swarmID, func(db *InstanceDB) error {
		if normalizedTargetID != nil {
			target, mErr := db.ResolveMember(*normalizedTargetID, false)
			if mErr != nil {
				if errors.Is(mErr, ErrMemberMissing) {
					if retired, rErr := db.GetMember(*normalizedTargetID); rErr == nil && retired.Retired {
						return fmt.Errorf("%w: target member %s is retired", ErrInvalid, *normalizedTargetID)
					}
				}
				return mErr
			}
			tid := target.ID
			normalizedTargetID = &tid
		}
		var updErr error
		updated, updErr = db.UpdateCronWith(cronID, func(cur CronJob) (CronPatch, error) {
			patch := CronPatch{
				Enabled:        req.Enabled,
				Name:           req.Name,
				TargetMemberID: normalizedTargetID,
				Schedule:       req.Schedule,
				Timezone:       req.Timezone,
				Prompt:         req.Prompt,
				DeliveryMode:   normalizedDeliveryMode,
			}

			newSchedule := cur.Schedule
			scheduleChanged := false
			if req.Schedule != nil {
				trimmed := strings.TrimSpace(*req.Schedule)
				if trimmed == "" && cur.RunAtMS <= 0 {
					return CronPatch{}, fmt.Errorf("%w: cron schedule cannot be empty", ErrInvalid)
				}
				newSchedule = trimmed
				scheduleChanged = trimmed != cur.Schedule
			}

			newTimezone := cur.Timezone
			timezoneChanged := false
			if req.Timezone != nil {
				trimmed := strings.TrimSpace(*req.Timezone)
				newTimezone = trimmed
				timezoneChanged = trimmed != cur.Timezone
			}

			reEnabled := req.Enabled != nil && *req.Enabled && !cur.Enabled
			if newSchedule != "" {
				if scheduleChanged || timezoneChanged || (reEnabled && (cur.NextRunMS == 0 || cur.NextRunMS <= nowMS)) {
					nextMS, evalErr := EvaluateNextCronRunMS(newSchedule, newTimezone, now)
					if evalErr != nil {
						return CronPatch{}, evalErr
					}
					patch.NextRunMS = &nextMS
				}
				if scheduleChanged && cur.RunAtMS > 0 {
					zero := int64(0)
					patch.RunAtMS = &zero
				}
			} else {
				if timezoneChanged && newTimezone != "" {
					if _, tzErr := time.LoadLocation(newTimezone); tzErr != nil {
						return CronPatch{}, fmt.Errorf("%w: invalid timezone %q: %v", ErrInvalid, newTimezone, tzErr)
					}
				}
				if reEnabled && cur.NextRunMS == 0 && cur.RunAtMS > 0 {
					nextMS := cur.RunAtMS
					patch.NextRunMS = &nextMS
				}
			}
			return patch, nil
		})
		return updErr
	})
	if err != nil {
		return CronJob{}, err
	}
	s.events.Publish(swarmID, EventCronUpdated, updated)
	return updated, nil
}

// DeleteCron removes a cron job or one-shot alarm.
func (s *Service) DeleteCron(ctx context.Context, swarmID, cronID string) error {
	if _, err := s.store.GetSwarm(swarmID); err != nil {
		return err
	}
	err := s.store.WithInstance(swarmID, func(db *InstanceDB) error {
		return db.DeleteCron(cronID)
	})
	if err != nil {
		return err
	}
	s.events.Publish(swarmID, EventSwarmUpdated, map[string]any{"cronDeleted": cronID})
	return nil
}
