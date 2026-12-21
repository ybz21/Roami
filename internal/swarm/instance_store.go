package swarm

import (
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"net/url"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/ybz21/Roami/internal/storage"
	_ "modernc.org/sqlite"
)

const (
	instanceDSNArgs = "?_pragma=busy_timeout(5000)" +
		"&_pragma=journal_mode(WAL)" +
		"&_pragma=synchronous(NORMAL)" +
		"&_pragma=foreign_keys(1)" +
		"&_txlock=immediate"
	instanceDSNNoWAL = "?_pragma=busy_timeout(5000)&_pragma=foreign_keys(1)&_txlock=immediate"

	defaultListLimit = 50
)

type swarmSlot struct {
	mu       sync.RWMutex
	inst     *InstanceDB
	archived bool
	deleted  bool
}

// Store owns the global swarm-catalog.db and lazily caches one isolated InstanceDB
// per active Swarm under <dataRoot>/swarms/<swarm_id>/swarm.db.
//
// Lock ordering invariant: never acquire swarmSlot.mu while holding Store.mu.
// Methods either hold Store.mu briefly for map access, or acquire swarmSlot.mu
// first and optionally Store.mu second when removing a slot.
type Store struct {
	paths     storage.Paths
	swarmRoot string
	catalog   *storage.DB
	now       func() time.Time

	mu     sync.Mutex
	slots  map[string]*swarmSlot
	closed bool
}

// InstanceDB wraps a single Swarm's physically isolated SQLite database.
type InstanceDB struct {
	swarmID string
	path    string
	db      *sql.DB
	wmu     sync.Mutex
	now     func() time.Time
}

// MemberPatch mutates fields on a Swarm member.
type MemberPatch struct {
	Name              *string
	Slug              *string
	Role              *MemberRole
	Mission           *string
	Executor          *string
	Model             *string
	SessionID         *string
	Paused            *bool
	Retired           *bool
	LastError         *string
	PendingExecutor   *string
	PendingModel      *string
	PendingSwitchMode *string
}

// CronPatch mutates fields on a Swarm cron job or one-shot reminder.
type CronPatch struct {
	Enabled        *bool
	Name           *string
	TargetMemberID *string
	Schedule       *string
	Timezone       *string
	Prompt         *string
	DeliveryMode   *string
	RunAtMS        *int64
	NextRunMS      *int64
}

// TaskFilter narrows task board queries.
type TaskFilter struct {
	AssigneeMemberID string
	Statuses         []TaskStatus
	NeedHumanOnly    bool
}

// TaskPatch mutates fields on a Swarm task and increments its version.
type TaskPatch struct {
	Title            *string
	Description      *string
	AssigneeMemberID *string
	Status           *TaskStatus
	NeedHuman        *bool
}

// MessageFilter scopes message stream queries.
type MessageFilter struct {
	// RecipientMemberID: nil returns all messages, &"" returns group chat only,
	// and a non-empty pointer returns messages addressed to that member.
	RecipientMemberID *string
	Kinds             []MessageKind
	AfterID           int64
	BeforeID          int64
	Limit             int
}

// OpenStore initializes swarm-catalog.db via storage.OpenManaged and prepares
// the per-Swarm isolated instance root.
func OpenStore(paths storage.Paths) (*Store, error) {
	if _, err := paths.Ensure(); err != nil {
		return nil, err
	}
	rootBase := paths.Data
	if rootBase == "" {
		rootBase = paths.Home
	}
	if rootBase == "" {
		return nil, fmt.Errorf("%w: storage data root is empty", ErrInvalid)
	}

	catalogPath := filepath.Join(paths.Database, "swarm-catalog.db")
	catalogDB, err := storage.OpenManaged(
		paths,
		storage.DatabaseDescriptor{
			ID:    "swarm-catalog",
			Kind:  "swarm-catalog",
			Owner: "swarm",
			Path:  catalogPath,
		},
		catalogSteps,
		storage.Options{},
	)
	if err != nil {
		return nil, err
	}

	return &Store{
		paths:     paths,
		swarmRoot: filepath.Clean(filepath.Join(rootBase, "swarms")),
		catalog:   catalogDB,
		now:       time.Now,
		slots:     map[string]*swarmSlot{},
	}, nil
}

// Close closes every cached Swarm instance database and releases the catalog connection.
func (s *Store) Close() error {
	s.mu.Lock()
	if s.closed {
		s.mu.Unlock()
		return nil
	}
	s.closed = true
	toClose := make([]*swarmSlot, 0, len(s.slots))
	for id, slot := range s.slots {
		toClose = append(toClose, slot)
		delete(s.slots, id)
	}
	s.mu.Unlock()

	var errs []error
	for _, slot := range toClose {
		slot.mu.Lock()
		slot.deleted = true
		if slot.inst != nil {
			if err := slot.inst.Close(); err != nil {
				errs = append(errs, err)
			}
			slot.inst = nil
		}
		slot.mu.Unlock()
	}
	if s.catalog != nil {
		if err := storage.Discard(s.catalog.Path()); err != nil {
			errs = append(errs, err)
		}
	}
	return errors.Join(errs...)
}

func (s *Store) isClosed() bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.closed
}

func (s *Store) getSlot(swarmID string) *swarmSlot {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.slots[swarmID]
}

func (s *Store) getOrCreateSlot(swarmID string) (*swarmSlot, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.closed {
		return nil, errors.New("swarm store is closed")
	}
	slot, ok := s.slots[swarmID]
	if !ok {
		slot = &swarmSlot{}
		s.slots[swarmID] = slot
	}
	return slot, nil
}

func (s *Store) removeSlotIfMatch(swarmID string, slot *swarmSlot) {
	s.mu.Lock()
	if s.slots[swarmID] == slot {
		delete(s.slots, swarmID)
	}
	s.mu.Unlock()
}

func (s *Store) nowMS() int64 {
	if s.now != nil {
		return s.now().UnixMilli()
	}
	return time.Now().UnixMilli()
}

// SwarmDir resolves the validated directory path ~/.roami/swarms/<swarm_id>.
func (s *Store) SwarmDir(swarmID string) (string, error) {
	if err := ValidateSwarmID(swarmID); err != nil {
		return "", err
	}
	dir := filepath.Clean(filepath.Join(s.swarmRoot, swarmID))
	rel, err := filepath.Rel(s.swarmRoot, dir)
	if err != nil || rel == "." || rel == ".." || strings.HasPrefix(rel, ".."+string(filepath.Separator)) || filepath.IsAbs(rel) || strings.ContainsAny(rel, `/\`) {
		return "", fmt.Errorf("%w: swarm path escapes root", ErrInvalid)
	}
	return dir, nil
}

// SwarmDBPath resolves the validated SQLite file path ~/.roami/swarms/<swarm_id>/swarm.db.
func (s *Store) SwarmDBPath(swarmID string) (string, error) {
	dir, err := s.SwarmDir(swarmID)
	if err != nil {
		return "", err
	}
	return filepath.Join(dir, "swarm.db"), nil
}

// HasOpenInstance reports whether a cached connection for swarmID is currently open.
func (s *Store) HasOpenInstance(swarmID string) bool {
	slot := s.getSlot(swarmID)
	if slot == nil {
		return false
	}
	slot.mu.RLock()
	open := !slot.deleted && slot.inst != nil
	slot.mu.RUnlock()
	return open
}

// OpenInstance returns the lazily opened, isolated InstanceDB for an active Swarm.
// It rejects deleted or archived Swarms so handles cannot be leaked after archive/delete.
func (s *Store) OpenInstance(swarmID string) (*InstanceDB, error) {
	if err := ValidateSwarmID(swarmID); err != nil {
		return nil, err
	}
	slot, err := s.getOrCreateSlot(swarmID)
	if err != nil {
		return nil, err
	}
	return s.ensureSlotOpened(swarmID, slot)
}

func (s *Store) ensureSlotOpened(swarmID string, slot *swarmSlot) (*InstanceDB, error) {
	slot.mu.Lock()
	defer slot.mu.Unlock()

	if s.isClosed() {
		return nil, errors.New("swarm store is closed")
	}
	if slot.deleted {
		return nil, fmt.Errorf("%w: %s", ErrNotFound, swarmID)
	}
	if slot.archived {
		return nil, fmt.Errorf("%w: swarm %s is archived", ErrInvalid, swarmID)
	}
	if slot.inst != nil {
		if slot.inst.db.Ping() == nil {
			return slot.inst, nil
		}
		_ = slot.inst.Close()
		slot.inst = nil
	}

	entry, err := s.GetSwarm(swarmID)
	if err != nil {
		if errors.Is(err, ErrNotFound) {
			slot.deleted = true
			s.removeSlotIfMatch(swarmID, slot)
		}
		return nil, err
	}
	if entry.Archived {
		slot.archived = true
		return nil, fmt.Errorf("%w: swarm %s is archived", ErrInvalid, swarmID)
	}

	return s.openInstanceLocked(swarmID, slot)
}

// openInstanceLocked opens and caches swarm.db while the caller holds slot.mu.Lock().
func (s *Store) openInstanceLocked(swarmID string, slot *swarmSlot) (*InstanceDB, error) {
	dir, err := s.SwarmDir(swarmID)
	if err != nil {
		return nil, err
	}
	if s.isClosed() {
		return nil, errors.New("swarm store is closed")
	}
	if slot.inst != nil {
		if slot.inst.db.Ping() == nil {
			return slot.inst, nil
		}
		_ = slot.inst.Close()
		slot.inst = nil
	}

	if err := os.MkdirAll(dir, 0700); err != nil {
		return nil, fmt.Errorf("create swarm dir: %w", err)
	}
	_ = os.Chmod(dir, 0700)

	dbPath := filepath.Join(dir, "swarm.db")
	sqlDB, err := openInstanceSQLite(dbPath)
	if err != nil {
		return nil, err
	}
	if err := EnsureInstanceSchema(sqlDB); err != nil {
		_ = sqlDB.Close()
		return nil, err
	}
	_ = os.Chmod(dbPath, 0600)

	inst := &InstanceDB{
		swarmID: swarmID,
		path:    dbPath,
		db:      sqlDB,
		now:     s.now,
	}
	slot.inst = inst
	return inst, nil
}

// CloseInstance closes and evicts a single Swarm's cached InstanceDB connection.
func (s *Store) CloseInstance(swarmID string) error {
	slot := s.getSlot(swarmID)
	if slot == nil {
		return nil
	}
	slot.mu.Lock()
	defer slot.mu.Unlock()
	if slot.inst == nil {
		return nil
	}
	err := slot.inst.Close()
	slot.inst = nil
	return err
}

// WithInstance executes fn against the isolated InstanceDB for swarmID while holding
// a shared per-Swarm lifecycle lock so concurrent DeleteSwarm or archive calls wait
// for in-flight callbacks and cannot race with instance reopening.
func (s *Store) WithInstance(swarmID string, fn func(db *InstanceDB) error) error {
	if fn == nil {
		return fmt.Errorf("%w: instance callback is required", ErrInvalid)
	}
	if err := ValidateSwarmID(swarmID); err != nil {
		return err
	}
	for {
		slot, err := s.getOrCreateSlot(swarmID)
		if err != nil {
			return err
		}

		slot.mu.RLock()
		if slot.deleted {
			slot.mu.RUnlock()
			return fmt.Errorf("%w: %s", ErrNotFound, swarmID)
		}
		if slot.archived {
			slot.mu.RUnlock()
			return fmt.Errorf("%w: swarm %s is archived", ErrInvalid, swarmID)
		}
		if slot.inst != nil {
			err := fn(slot.inst)
			slot.mu.RUnlock()
			return err
		}
		slot.mu.RUnlock()

		if _, err := s.ensureSlotOpened(swarmID, slot); err != nil {
			return err
		}
	}
}

func openInstanceSQLite(path string) (*sql.DB, error) {
	abs, err := filepath.Abs(path)
	if err != nil {
		return nil, err
	}
	name := filepath.ToSlash(abs)
	if filepath.VolumeName(abs) != "" && name[0] != '/' {
		name = "/" + name
	}
	uri := (&url.URL{Scheme: "file", Path: name}).String()

	var lastErr error
	for _, args := range []string{instanceDSNArgs, instanceDSNNoWAL} {
		db, openErr := sql.Open("sqlite", uri+args)
		if openErr != nil {
			lastErr = openErr
			continue
		}
		db.SetMaxOpenConns(4)
		db.SetMaxIdleConns(4)
		if pingErr := db.Ping(); pingErr == nil {
			return db, nil
		} else {
			lastErr = pingErr
			_ = db.Close()
		}
	}
	return nil, fmt.Errorf("open swarm instance db %s: %w", path, lastErr)
}

func (d *InstanceDB) SwarmID() string { return d.swarmID }
func (d *InstanceDB) Path() string    { return d.path }
func (d *InstanceDB) Close() error    { return d.db.Close() }

func (d *InstanceDB) nowMS() int64 {
	if d.now != nil {
		return d.now().UnixMilli()
	}
	return time.Now().UnixMilli()
}

// Tx runs fn inside an immediate write transaction serialized within this Swarm instance.
func (d *InstanceDB) Tx(fn func(*sql.Tx) error) error {
	d.wmu.Lock()
	defer d.wmu.Unlock()
	tx, err := d.db.Begin()
	if err != nil {
		return err
	}
	if err := fn(tx); err != nil {
		_ = tx.Rollback()
		return err
	}
	return tx.Commit()
}

// ==================== 1. Members ====================

func (d *InstanceDB) CreateMember(m Member) (Member, error) {
	var created Member
	err := d.Tx(func(tx *sql.Tx) error {
		var err error
		created, err = insertMemberTx(tx, m, d.nowMS())
		return err
	})
	return created, err
}

const memberSelectCols = `id, name, slug, role, mission, mission_version, executor, model,
	session_id, paused, retired, last_error, pending_executor, pending_model, pending_switch_mode,
	created_ms, updated_ms`

func activeMemberSlugsTx(tx *sql.Tx, excludeID string) (map[string]bool, error) {
	used := make(map[string]bool)
	query := `SELECT slug FROM members WHERE retired = 0`
	var args []any
	if excludeID != "" {
		query += ` AND id != ?`
		args = append(args, excludeID)
	}
	rows, err := tx.Query(query, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	for rows.Next() {
		var slug string
		if err := rows.Scan(&slug); err != nil {
			return nil, err
		}
		if slug != "" {
			used[slug] = true
		}
	}
	return used, rows.Err()
}

func insertMemberTx(tx *sql.Tx, m Member, now int64) (Member, error) {
	m.Name = strings.TrimSpace(m.Name)
	m.Slug = strings.TrimSpace(m.Slug)
	m.Executor = strings.TrimSpace(m.Executor)
	m.Model = strings.TrimSpace(m.Model)
	m.SessionID = strings.TrimSpace(m.SessionID)
	m.PendingExecutor = strings.TrimSpace(m.PendingExecutor)
	m.PendingModel = strings.TrimSpace(m.PendingModel)
	m.PendingSwitchMode = strings.TrimSpace(m.PendingSwitchMode)
	if m.Name == "" {
		return Member{}, fmt.Errorf("%w: member name is required", ErrInvalid)
	}
	if m.Executor == "" {
		return Member{}, fmt.Errorf("%w: member executor is required", ErrInvalid)
	}
	if m.Role == "" {
		m.Role = RoleMember
	}
	if m.Role != RoleMain && m.Role != RoleMember {
		return Member{}, fmt.Errorf("%w: invalid member role %q", ErrInvalid, m.Role)
	}
	if m.Slug != "" {
		if err := ValidateSlug(m.Slug); err != nil {
			return Member{}, err
		}
	} else {
		used, err := activeMemberSlugsTx(tx, "")
		if err != nil {
			return Member{}, err
		}
		if m.Role == RoleMain && !used["main"] {
			m.Slug = "main"
		} else {
			m.Slug = GenerateUniqueSlug(m.Name, "role", used)
		}
	}
	if m.ID == "" {
		var err error
		m.ID, err = randomPrefixedID("mem-", 12)
		if err != nil {
			return Member{}, err
		}
	}
	if m.MissionVersion <= 0 {
		m.MissionVersion = 1
	}
	if m.CreatedMS <= 0 {
		m.CreatedMS = now
	}
	if m.UpdatedMS <= 0 {
		m.UpdatedMS = m.CreatedMS
	}

	_, err := tx.Exec(
		`INSERT INTO members(
			id, name, slug, role, mission, mission_version, executor, model,
			session_id, paused, retired, last_error,
			pending_executor, pending_model, pending_switch_mode,
			created_ms, updated_ms
		) VALUES(?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`,
		m.ID, m.Name, m.Slug, string(m.Role), m.Mission, m.MissionVersion, m.Executor, m.Model,
		m.SessionID, boolToInt(m.Paused), boolToInt(m.Retired), m.LastError,
		m.PendingExecutor, m.PendingModel, m.PendingSwitchMode,
		m.CreatedMS, m.UpdatedMS,
	)
	if err != nil {
		if isUniqueViolation(err) {
			return Member{}, fmt.Errorf("%w: member %q (slug %q) already exists", ErrConflict, m.Name, m.Slug)
		}
		return Member{}, err
	}
	return m, nil
}

func (d *InstanceDB) GetMember(memberID string) (Member, error) {
	return scanMember(d.db.QueryRow(
		`SELECT `+memberSelectCols+` FROM members WHERE id = ?`,
		memberID,
	))
}

func (d *InstanceDB) GetMemberByName(name string) (Member, error) {
	return d.ResolveMember(name, true)
}

// ResolveMember resolves a member reference by exact id -> exact slug -> case-insensitive name.
// Active members (retired = 0) are always searched first. Only when includeRetired is true and no
// active member matches will retired members be searched; multiple retired matches return ErrAmbiguousMember.
func (d *InstanceDB) ResolveMember(ref string, includeRetired bool) (Member, error) {
	ref = strings.TrimSpace(ref)
	if ref == "" {
		return Member{}, ErrMemberMissing
	}

	// 1. Active members: exact id -> exact slug -> LOWER(name) = LOWER(?)
	if m, err := scanMember(d.db.QueryRow(
		`SELECT `+memberSelectCols+` FROM members WHERE retired = 0 AND id = ?`, ref,
	)); err == nil {
		return m, nil
	} else if !errors.Is(err, ErrMemberMissing) {
		return Member{}, err
	}
	if m, err := scanMember(d.db.QueryRow(
		`SELECT `+memberSelectCols+` FROM members WHERE retired = 0 AND slug = ?`, ref,
	)); err == nil {
		return m, nil
	} else if !errors.Is(err, ErrMemberMissing) {
		return Member{}, err
	}
	if m, err := scanMember(d.db.QueryRow(
		`SELECT `+memberSelectCols+` FROM members WHERE retired = 0 AND LOWER(name) = LOWER(?)`, ref,
	)); err == nil {
		return m, nil
	} else if !errors.Is(err, ErrMemberMissing) {
		return Member{}, err
	}

	if !includeRetired {
		return Member{}, ErrMemberMissing
	}

	// 2. Retired members: exact id -> exact slug (ambiguity check) -> LOWER(name) (ambiguity check)
	if m, err := scanMember(d.db.QueryRow(
		`SELECT `+memberSelectCols+` FROM members WHERE retired = 1 AND id = ?`, ref,
	)); err == nil {
		return m, nil
	} else if !errors.Is(err, ErrMemberMissing) {
		return Member{}, err
	}

	if m, found, err := d.queryUniqueRetiredMember(
		`SELECT `+memberSelectCols+` FROM members WHERE retired = 1 AND slug = ?`, ref,
	); err != nil {
		return Member{}, err
	} else if found {
		return m, nil
	}

	if m, found, err := d.queryUniqueRetiredMember(
		`SELECT `+memberSelectCols+` FROM members WHERE retired = 1 AND LOWER(name) = LOWER(?)`, ref,
	); err != nil {
		return Member{}, err
	} else if found {
		return m, nil
	}

	return Member{}, ErrMemberMissing
}

func (d *InstanceDB) queryUniqueRetiredMember(query, ref string) (Member, bool, error) {
	rows, err := d.db.Query(query, ref)
	if err != nil {
		return Member{}, false, err
	}
	defer rows.Close()
	var matches []Member
	for rows.Next() {
		m, scanErr := scanMember(rows)
		if scanErr != nil {
			return Member{}, false, scanErr
		}
		matches = append(matches, m)
	}
	if err := rows.Err(); err != nil {
		return Member{}, false, err
	}
	switch len(matches) {
	case 0:
		return Member{}, false, nil
	case 1:
		return matches[0], true, nil
	default:
		return Member{}, false, fmt.Errorf("%w: multiple retired members match %q; specify exact member id", ErrAmbiguousMember, ref)
	}
}

func (d *InstanceDB) ListMembers(includeRetired bool) ([]Member, error) {
	query := `SELECT ` + memberSelectCols + ` FROM members`
	if !includeRetired {
		query += ` WHERE retired = 0`
	}
	query += ` ORDER BY CASE WHEN role = 'main' THEN 0 ELSE 1 END, created_ms ASC, id ASC`

	rows, err := d.db.Query(query)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	out := []Member{}
	for rows.Next() {
		m, err := scanMember(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, m)
	}
	return out, rows.Err()
}

// UpdateMember mutates a member and automatically increments mission_version when mission changes.
func (d *InstanceDB) UpdateMember(memberID string, patch MemberPatch) (Member, error) {
	var updated Member
	err := d.Tx(func(tx *sql.Tx) error {
		cur, err := scanMember(tx.QueryRow(
			`SELECT `+memberSelectCols+` FROM members WHERE id = ?`,
			memberID,
		))
		if err != nil {
			return err
		}

		if patch.Slug != nil {
			reqSlug := strings.TrimSpace(*patch.Slug)
			if cur.Slug != "" && reqSlug != cur.Slug {
				return fmt.Errorf("%w: member slug %q cannot be modified via UpdateMember; use RenameMemberSlug", ErrSlugImmutable, cur.Slug)
			}
			if cur.Slug == "" && reqSlug != "" {
				if err := ValidateSlug(reqSlug); err != nil {
					return err
				}
				cur.Slug = reqSlug
			}
		}
		if patch.Name != nil {
			name := strings.TrimSpace(*patch.Name)
			if name == "" {
				return fmt.Errorf("%w: member name cannot be empty", ErrInvalid)
			}
			cur.Name = name
		}
		if patch.Role != nil {
			if *patch.Role != RoleMain && *patch.Role != RoleMember {
				return fmt.Errorf("%w: invalid member role %q", ErrInvalid, *patch.Role)
			}
			cur.Role = *patch.Role
		}
		if patch.Mission != nil && *patch.Mission != cur.Mission {
			cur.Mission = *patch.Mission
			cur.MissionVersion++
		}
		if patch.Executor != nil {
			exec := strings.TrimSpace(*patch.Executor)
			if exec == "" {
				return fmt.Errorf("%w: member executor cannot be empty", ErrInvalid)
			}
			cur.Executor = exec
		}
		if patch.Model != nil {
			cur.Model = strings.TrimSpace(*patch.Model)
		}
		if patch.SessionID != nil {
			cur.SessionID = strings.TrimSpace(*patch.SessionID)
		}
		if patch.Paused != nil {
			cur.Paused = *patch.Paused
		}
		if patch.Retired != nil {
			cur.Retired = *patch.Retired
		}
		if patch.LastError != nil {
			cur.LastError = *patch.LastError
		}
		if patch.PendingExecutor != nil {
			cur.PendingExecutor = strings.TrimSpace(*patch.PendingExecutor)
		}
		if patch.PendingModel != nil {
			cur.PendingModel = strings.TrimSpace(*patch.PendingModel)
		}
		if patch.PendingSwitchMode != nil {
			cur.PendingSwitchMode = strings.TrimSpace(*patch.PendingSwitchMode)
		}
		cur.UpdatedMS = d.nowMS()

		_, err = tx.Exec(
			`UPDATE members
			 SET name = ?, slug = ?, role = ?, mission = ?, mission_version = ?, executor = ?,
			     model = ?, session_id = ?, paused = ?, retired = ?, last_error = ?,
			     pending_executor = ?, pending_model = ?, pending_switch_mode = ?,
			     updated_ms = ?
			 WHERE id = ?`,
			cur.Name, cur.Slug, string(cur.Role), cur.Mission, cur.MissionVersion, cur.Executor,
			cur.Model, cur.SessionID, boolToInt(cur.Paused), boolToInt(cur.Retired), cur.LastError,
			cur.PendingExecutor, cur.PendingModel, cur.PendingSwitchMode,
			cur.UpdatedMS, cur.ID,
		)
		if err != nil {
			if isUniqueViolation(err) {
				return fmt.Errorf("%w: member %q (slug %q) already exists", ErrConflict, cur.Name, cur.Slug)
			}
			return err
		}
		updated = cur
		return nil
	})
	return updated, err
}

// UpdateMemberMission edits a member's durable mission and bumps mission_version when changed.
func (d *InstanceDB) UpdateMemberMission(memberID, mission string) (Member, error) {
	return d.UpdateMember(memberID, MemberPatch{Mission: &mission})
}

// UpdateMemberRuntime atomically updates executor, model, bound session ID, and last error.
func (d *InstanceDB) UpdateMemberRuntime(memberID, executor, model, sessionID, lastError string) (Member, error) {
	patch := MemberPatch{
		Model:     &model,
		SessionID: &sessionID,
		LastError: &lastError,
	}
	if strings.TrimSpace(executor) != "" {
		patch.Executor = &executor
	}
	return d.UpdateMember(memberID, patch)
}

// SetMemberSession updates only the bound terminal session ID and last error.
func (d *InstanceDB) SetMemberSession(memberID, sessionID, lastError string) (Member, error) {
	return d.UpdateMember(memberID, MemberPatch{
		SessionID: &sessionID,
		LastError: &lastError,
	})
}

// RetireMember marks a member as retired and clears its live session binding while preserving history.
func (d *InstanceDB) RetireMember(memberID string) (Member, error) {
	retired := true
	empty := ""
	return d.UpdateMember(memberID, MemberPatch{
		Retired:           &retired,
		SessionID:         &empty,
		PendingExecutor:   &empty,
		PendingModel:      &empty,
		PendingSwitchMode: &empty,
	})
}

// RenameMemberSlug atomically validates newSlug uniqueness, unconditionally rejects any
// existing target role directory, renames .roami/teams/<teamSlug>/roles/<old>/ when present,
// migrates memory_digests (scope_key and path) in the same transaction, and rolls back the
// directory rename if either SQL execution or transaction commit fails.
func (d *InstanceDB) RenameMemberSlug(memberID, newSlug, projectDir, teamSlug string) (Member, error) {
	newSlug = strings.TrimSpace(newSlug)
	if err := ValidateSlug(newSlug); err != nil {
		return Member{}, err
	}
	var updated Member
	var oldDir, newDir string
	var renamed bool
	err := d.Tx(func(tx *sql.Tx) error {
		cur, err := scanMember(tx.QueryRow(
			`SELECT `+memberSelectCols+` FROM members WHERE id = ?`,
			memberID,
		))
		if err != nil {
			return err
		}
		if cur.Slug == newSlug {
			updated = cur
			return nil
		}
		if !cur.Retired {
			used, usedErr := activeMemberSlugsTx(tx, cur.ID)
			if usedErr != nil {
				return usedErr
			}
			if used[newSlug] {
				return fmt.Errorf("%w: member slug %q is already in use", ErrConflict, newSlug)
			}
		}

		oldSlug := cur.Slug
		if projectDir != "" && teamSlug != "" {
			newRelDir := filepath.ToSlash(filepath.Join(".roami", "teams", teamSlug, "roles", newSlug))
			if err := verifyNoSymlinkComponents(projectDir, newRelDir); err != nil {
				return err
			}
			newDir = filepath.Join(projectDir, ".roami", "teams", teamSlug, "roles", newSlug)
			if _, dstErr := os.Lstat(newDir); dstErr == nil {
				return fmt.Errorf("%w: target directory %s already exists", ErrConflict, newDir)
			} else if !errors.Is(dstErr, os.ErrNotExist) {
				return fmt.Errorf("stat target role directory %s: %w", newDir, dstErr)
			}
			if oldSlug != "" {
				oldRelDir := filepath.ToSlash(filepath.Join(".roami", "teams", teamSlug, "roles", oldSlug))
				if err := verifyNoSymlinkComponents(projectDir, oldRelDir); err != nil {
					return err
				}
				oldDir = filepath.Join(projectDir, ".roami", "teams", teamSlug, "roles", oldSlug)
				if _, statErr := os.Lstat(oldDir); statErr == nil {
					if err := os.Rename(oldDir, newDir); err != nil {
						return fmt.Errorf("rename role directory %s -> %s: %w", oldDir, newDir, err)
					}
					renamed = true
				} else if !errors.Is(statErr, os.ErrNotExist) {
					return fmt.Errorf("stat role directory %s: %w", oldDir, statErr)
				}
			}
		}

		cur.Slug = newSlug
		cur.UpdatedMS = d.nowMS()
		if _, err := tx.Exec(
			`UPDATE members SET slug = ?, updated_ms = ? WHERE id = ?`,
			cur.Slug, cur.UpdatedMS, cur.ID,
		); err != nil {
			if isUniqueViolation(err) {
				return fmt.Errorf("%w: member slug %q is already in use", ErrConflict, newSlug)
			}
			return err
		}
		if oldSlug != "" {
			oldKey := "member:" + oldSlug
			newKey := "member:" + newSlug
			newPath := filepath.ToSlash(filepath.Join(".roami", "teams", teamSlug, "roles", newSlug, "AGENTS.md"))
			if _, err := tx.Exec(
				`UPDATE memory_digests SET scope_key = ?, path = ?, updated_ms = ? WHERE scope_key = ?`,
				newKey, newPath, cur.UpdatedMS, oldKey,
			); err != nil {
				return err
			}
		}
		updated = cur
		return nil
	})
	if err != nil {
		if renamed {
			_ = os.Rename(newDir, oldDir)
		}
		return Member{}, err
	}
	return updated, nil
}

// RewriteMemoryDigestTeamPrefix updates stored memory_digests paths after a team slug rename.
func (d *InstanceDB) RewriteMemoryDigestTeamPrefix(oldTeamSlug, newTeamSlug string) error {
	if oldTeamSlug == "" || newTeamSlug == "" || oldTeamSlug == newTeamSlug {
		return nil
	}
	oldPrefix := ".roami/teams/" + oldTeamSlug + "/"
	newPrefix := ".roami/teams/" + newTeamSlug + "/"
	return d.Tx(func(tx *sql.Tx) error {
		rows, err := tx.Query(`SELECT scope_key, path FROM memory_digests`)
		if err != nil {
			return err
		}
		type item struct{ key, path string }
		var updates []item
		for rows.Next() {
			var k, p string
			if err := rows.Scan(&k, &p); err != nil {
				_ = rows.Close()
				return err
			}
			if rest, ok := strings.CutPrefix(p, oldPrefix); ok {
				updates = append(updates, item{key: k, path: newPrefix + rest})
			}
		}
		if err := rows.Err(); err != nil {
			_ = rows.Close()
			return err
		}
		if err := rows.Close(); err != nil {
			return err
		}
		nowMS := d.nowMS()
		for _, u := range updates {
			if _, err := tx.Exec(
				`UPDATE memory_digests SET path = ?, updated_ms = ? WHERE scope_key = ?`,
				u.path, nowMS, u.key,
			); err != nil {
				return err
			}
		}
		return nil
	})
}

func scanMember(r rowScanner) (Member, error) {
	var m Member
	var role string
	var paused, retired int
	err := r.Scan(
		&m.ID, &m.Name, &m.Slug, &role, &m.Mission, &m.MissionVersion, &m.Executor, &m.Model,
		&m.SessionID, &paused, &retired, &m.LastError,
		&m.PendingExecutor, &m.PendingModel, &m.PendingSwitchMode,
		&m.CreatedMS, &m.UpdatedMS,
	)
	if errors.Is(err, sql.ErrNoRows) {
		return Member{}, ErrMemberMissing
	}
	if err != nil {
		return Member{}, err
	}
	m.Role = MemberRole(role)
	m.Paused = paused != 0
	m.Retired = retired != 0
	return m, nil
}

// ==================== 2. Tasks ====================

func (d *InstanceDB) CreateTask(t Task) (Task, error) {
	var created Task
	err := d.Tx(func(tx *sql.Tx) error {
		var err error
		created, err = insertTaskTx(tx, t, d.nowMS())
		return err
	})
	return created, err
}

func insertTaskTx(tx *sql.Tx, t Task, now int64) (Task, error) {
	t.Title = strings.TrimSpace(t.Title)
	t.AssigneeMemberID = strings.TrimSpace(t.AssigneeMemberID)
	t.CreatedBy = strings.TrimSpace(t.CreatedBy)
	if t.Title == "" {
		return Task{}, fmt.Errorf("%w: task title is required", ErrInvalid)
	}
	if t.Status == "" {
		t.Status = TaskTodo
	}
	if !validTaskStatus(t.Status) {
		return Task{}, fmt.Errorf("%w: invalid task status %q", ErrInvalid, t.Status)
	}
	if t.CreatedBy == "" {
		t.CreatedBy = "human"
	}
	if t.ID == "" {
		var err error
		t.ID, err = randomPrefixedID("tsk-", 12)
		if err != nil {
			return Task{}, err
		}
	}
	if t.Version <= 0 {
		t.Version = 1
	}
	if t.CreatedMS <= 0 {
		t.CreatedMS = now
	}
	if t.UpdatedMS <= 0 {
		t.UpdatedMS = t.CreatedMS
	}

	_, err := tx.Exec(
		`INSERT INTO tasks(
			id, title, description, assignee_member_id, status,
			need_human, version, created_by, created_ms, updated_ms
		) VALUES(?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`,
		t.ID, t.Title, t.Description, nullableString(t.AssigneeMemberID), string(t.Status),
		boolToInt(t.NeedHuman), t.Version, t.CreatedBy, t.CreatedMS, t.UpdatedMS,
	)
	if err != nil {
		if isForeignKeyViolation(err) {
			return Task{}, fmt.Errorf("%w: assignee %q", ErrMemberMissing, t.AssigneeMemberID)
		}
		if isUniqueViolation(err) {
			return Task{}, fmt.Errorf("%w: task %q already exists", ErrConflict, t.ID)
		}
		return Task{}, err
	}
	return t, nil
}

func (d *InstanceDB) GetTask(taskID string) (Task, error) {
	return scanTask(d.db.QueryRow(
		`SELECT id, title, description, assignee_member_id, status,
		        need_human, version, created_by, created_ms, updated_ms
		 FROM tasks WHERE id = ?`,
		taskID,
	))
}

func (d *InstanceDB) ListTasks(filter TaskFilter) ([]Task, error) {
	var where []string
	var args []any
	if assignee := strings.TrimSpace(filter.AssigneeMemberID); assignee != "" {
		where = append(where, "assignee_member_id = ?")
		args = append(args, assignee)
	}
	if len(filter.Statuses) > 0 {
		placeholders := make([]string, len(filter.Statuses))
		for i, st := range filter.Statuses {
			placeholders[i] = "?"
			args = append(args, string(st))
		}
		where = append(where, "status IN ("+strings.Join(placeholders, ",")+")")
	}
	if filter.NeedHumanOnly {
		where = append(where, "need_human = 1")
	}

	query := `SELECT id, title, description, assignee_member_id, status,
	                 need_human, version, created_by, created_ms, updated_ms
	          FROM tasks`
	if len(where) > 0 {
		query += " WHERE " + strings.Join(where, " AND ")
	}
	query += " ORDER BY created_ms ASC, id ASC"

	rows, err := d.db.Query(query, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	out := []Task{}
	for rows.Next() {
		t, err := scanTask(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, t)
	}
	return out, rows.Err()
}

// UpdateTask mutates a task and increments its version by 1.
func (d *InstanceDB) UpdateTask(taskID string, patch TaskPatch) (Task, error) {
	var updated Task
	err := d.Tx(func(tx *sql.Tx) error {
		cur, err := scanTask(tx.QueryRow(
			`SELECT id, title, description, assignee_member_id, status,
			        need_human, version, created_by, created_ms, updated_ms
			 FROM tasks WHERE id = ?`,
			taskID,
		))
		if err != nil {
			return err
		}

		if patch.Title != nil {
			title := strings.TrimSpace(*patch.Title)
			if title == "" {
				return fmt.Errorf("%w: task title cannot be empty", ErrInvalid)
			}
			cur.Title = title
		}
		if patch.Description != nil {
			cur.Description = *patch.Description
		}
		if patch.AssigneeMemberID != nil {
			cur.AssigneeMemberID = strings.TrimSpace(*patch.AssigneeMemberID)
		}
		if patch.Status != nil {
			if !validTaskStatus(*patch.Status) {
				return fmt.Errorf("%w: invalid task status %q", ErrInvalid, *patch.Status)
			}
			cur.Status = *patch.Status
		}
		if patch.NeedHuman != nil {
			cur.NeedHuman = *patch.NeedHuman
		}
		cur.Version++
		cur.UpdatedMS = d.nowMS()

		_, err = tx.Exec(
			`UPDATE tasks
			 SET title = ?, description = ?, assignee_member_id = ?, status = ?,
			     need_human = ?, version = ?, updated_ms = ?
			 WHERE id = ?`,
			cur.Title, cur.Description, nullableString(cur.AssigneeMemberID), string(cur.Status),
			boolToInt(cur.NeedHuman), cur.Version, cur.UpdatedMS, cur.ID,
		)
		if err != nil {
			if isForeignKeyViolation(err) {
				return fmt.Errorf("%w: assignee %q", ErrMemberMissing, cur.AssigneeMemberID)
			}
			return err
		}
		updated = cur
		return nil
	})
	return updated, err
}

func scanTask(r rowScanner) (Task, error) {
	var t Task
	var assignee sql.NullString
	var status string
	var needHuman int
	err := r.Scan(
		&t.ID, &t.Title, &t.Description, &assignee, &status,
		&needHuman, &t.Version, &t.CreatedBy, &t.CreatedMS, &t.UpdatedMS,
	)
	if errors.Is(err, sql.ErrNoRows) {
		return Task{}, ErrTaskMissing
	}
	if err != nil {
		return Task{}, err
	}
	if assignee.Valid {
		t.AssigneeMemberID = assignee.String
	}
	t.Status = TaskStatus(status)
	t.NeedHuman = needHuman != 0
	return t, nil
}

func validTaskStatus(st TaskStatus) bool {
	switch st {
	case TaskTodo, TaskDoing, TaskDone, TaskBlocked:
		return true
	default:
		return false
	}
}

// ==================== 3. Messages ====================

const messageSelectCols = `id, kind, author_kind, author_member_id, author_name,
	author_executor, author_model, recipient_member_id, body, mentions_json, hop_count, created_ms`

func (d *InstanceDB) CreateMessage(m Message) (Message, error) {
	var created Message
	err := d.Tx(func(tx *sql.Tx) error {
		var err error
		created, err = insertMessageTx(tx, m, d.nowMS())
		return err
	})
	return created, err
}

func insertMessageTx(tx *sql.Tx, m Message, now int64) (Message, error) {
	if !validMessageKind(m.Kind) {
		return Message{}, fmt.Errorf("%w: invalid message kind %q", ErrInvalid, m.Kind)
	}
	if !validAuthorKind(m.AuthorKind) {
		return Message{}, fmt.Errorf("%w: invalid author kind %q", ErrInvalid, m.AuthorKind)
	}
	m.AuthorName = strings.TrimSpace(m.AuthorName)
	m.AuthorExecutor = strings.TrimSpace(m.AuthorExecutor)
	m.AuthorModel = strings.TrimSpace(m.AuthorModel)
	if m.AuthorName == "" {
		return Message{}, fmt.Errorf("%w: author name is required", ErrInvalid)
	}
	if strings.TrimSpace(m.Body) == "" {
		return Message{}, fmt.Errorf("%w: message body is required", ErrInvalid)
	}
	if m.HopCount < 0 {
		return Message{}, fmt.Errorf("%w: hopCount cannot be negative", ErrInvalid)
	}
	if m.CreatedMS <= 0 {
		m.CreatedMS = now
	}

	mentions := m.Mentions
	if mentions == nil {
		mentions = []string{}
	}
	mentionsBytes, err := json.Marshal(mentions)
	if err != nil {
		return Message{}, err
	}

	var res sql.Result
	if m.ID > 0 {
		res, err = tx.Exec(
			`INSERT INTO messages(
				id, kind, author_kind, author_member_id, author_name, author_executor, author_model,
				recipient_member_id, body, mentions_json, hop_count, created_ms
			) VALUES(?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`,
			m.ID, string(m.Kind), string(m.AuthorKind), m.AuthorMemberID, m.AuthorName, m.AuthorExecutor, m.AuthorModel,
			m.RecipientMemberID, m.Body, string(mentionsBytes), m.HopCount, m.CreatedMS,
		)
	} else {
		res, err = tx.Exec(
			`INSERT INTO messages(
				kind, author_kind, author_member_id, author_name, author_executor, author_model,
				recipient_member_id, body, mentions_json, hop_count, created_ms
			) VALUES(?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`,
			string(m.Kind), string(m.AuthorKind), m.AuthorMemberID, m.AuthorName, m.AuthorExecutor, m.AuthorModel,
			m.RecipientMemberID, m.Body, string(mentionsBytes), m.HopCount, m.CreatedMS,
		)
	}
	if err != nil {
		return Message{}, err
	}
	if m.ID <= 0 {
		id, err := res.LastInsertId()
		if err != nil {
			return Message{}, err
		}
		m.ID = id
	}
	return m, nil
}

func (d *InstanceDB) GetMessage(msgID int64) (Message, error) {
	return scanMessage(d.db.QueryRow(
		`SELECT `+messageSelectCols+` FROM messages WHERE id = ?`,
		msgID,
	))
}

// ListMessages returns messages in chronological ascending ID order.
// When AfterID > 0 it scans forward from AfterID; otherwise it fetches the latest
// Limit messages (optionally before BeforeID) and reverses them into ascending order.
func (d *InstanceDB) ListMessages(filter MessageFilter) ([]Message, error) {
	var where []string
	var args []any

	if filter.RecipientMemberID != nil {
		where = append(where, "recipient_member_id = ?")
		args = append(args, *filter.RecipientMemberID)
	}
	if len(filter.Kinds) > 0 {
		placeholders := make([]string, len(filter.Kinds))
		for i, k := range filter.Kinds {
			placeholders[i] = "?"
			args = append(args, string(k))
		}
		where = append(where, "kind IN ("+strings.Join(placeholders, ",")+")")
	}
	if filter.AfterID > 0 {
		where = append(where, "id > ?")
		args = append(args, filter.AfterID)
	}
	if filter.BeforeID > 0 {
		where = append(where, "id < ?")
		args = append(args, filter.BeforeID)
	}

	limit := filter.Limit
	if limit <= 0 {
		limit = defaultListLimit
	}
	orderDesc := filter.AfterID <= 0
	order := "ASC"
	if orderDesc {
		order = "DESC"
	}

	query := `SELECT ` + messageSelectCols + ` FROM messages`
	if len(where) > 0 {
		query += " WHERE " + strings.Join(where, " AND ")
	}
	query += fmt.Sprintf(" ORDER BY id %s LIMIT ?", order)
	args = append(args, limit)

	out, err := d.queryMessages(query, args...)
	if err != nil {
		return nil, err
	}
	if orderDesc {
		slices.Reverse(out)
	}
	return out, nil
}

// ListGroupMessages returns group chat messages (recipient_member_id = ”) in ascending ID order.
func (d *InstanceDB) ListGroupMessages(afterID, beforeID int64, limit int) ([]Message, error) {
	empty := ""
	return d.ListMessages(MessageFilter{
		RecipientMemberID: &empty,
		AfterID:           afterID,
		BeforeID:          beforeID,
		Limit:             limit,
	})
}

// ListDirectMessages returns direct/targeted messages addressed to memberID, as well as
// direct messages authored by memberID, in chronological ascending ID order.
func (d *InstanceDB) ListDirectMessages(memberID string, afterID, beforeID int64, limit int) ([]Message, error) {
	return d.ListDirectMessagesWithKinds(memberID, nil, afterID, beforeID, limit)
}

// ListDirectMessagesWithKinds returns direct/targeted messages involving memberID, optionally
// narrowed to the supplied message kinds, in chronological ascending ID order.
func (d *InstanceDB) ListDirectMessagesWithKinds(memberID string, kinds []MessageKind, afterID, beforeID int64, limit int) ([]Message, error) {
	memberID = strings.TrimSpace(memberID)
	if memberID == "" {
		return nil, fmt.Errorf("%w: memberId is required", ErrInvalid)
	}
	if limit <= 0 {
		limit = defaultListLimit
	}

	where := []string{"(recipient_member_id = ? OR (kind = 'direct' AND author_member_id = ?))"}
	args := []any{memberID, memberID}
	if len(kinds) > 0 {
		placeholders := make([]string, len(kinds))
		for i, k := range kinds {
			placeholders[i] = "?"
			args = append(args, string(k))
		}
		where = append(where, "kind IN ("+strings.Join(placeholders, ",")+")")
	}
	if afterID > 0 {
		where = append(where, "id > ?")
		args = append(args, afterID)
	}
	if beforeID > 0 {
		where = append(where, "id < ?")
		args = append(args, beforeID)
	}

	orderDesc := afterID <= 0
	order := "ASC"
	if orderDesc {
		order = "DESC"
	}
	query := `SELECT ` + messageSelectCols + ` FROM messages WHERE ` + strings.Join(where, " AND ") + fmt.Sprintf(" ORDER BY id %s LIMIT ?", order)
	args = append(args, limit)

	out, err := d.queryMessages(query, args...)
	if err != nil {
		return nil, err
	}
	if orderDesc {
		slices.Reverse(out)
	}
	return out, nil
}

// ListInboxMessages returns unread/undelivered messages relevant to memberID after afterID
// (group chat and messages addressed to memberID, excluding messages authored by memberID).
func (d *InstanceDB) ListInboxMessages(memberID string, afterID int64, limit int) ([]Message, error) {
	memberID = strings.TrimSpace(memberID)
	if memberID == "" {
		return nil, fmt.Errorf("%w: memberId is required", ErrInvalid)
	}
	if limit <= 0 {
		limit = defaultListLimit
	}
	return d.queryMessages(
		`SELECT `+messageSelectCols+`
		 FROM messages
		 WHERE id > ?
		   AND (recipient_member_id = '' OR recipient_member_id = ?)
		   AND author_member_id != ?
		 ORDER BY id ASC
		 LIMIT ?`,
		afterID, memberID, memberID, limit,
	)
}

func (d *InstanceDB) MaxMessageID() (int64, error) {
	var maxID sql.NullInt64
	if err := d.db.QueryRow(`SELECT MAX(id) FROM messages`).Scan(&maxID); err != nil {
		return 0, err
	}
	return maxID.Int64, nil
}

func (d *InstanceDB) CountUnreadMessages(memberID string) (int, error) {
	read, err := d.GetMemberRead(memberID)
	if err != nil {
		return 0, err
	}
	var n int
	err = d.db.QueryRow(
		`SELECT COUNT(*) FROM messages
		 WHERE id > ?
		   AND (recipient_member_id = '' OR recipient_member_id = ?)
		   AND author_member_id != ?`,
		read.LastReadMsgID, memberID, memberID,
	).Scan(&n)
	return n, err
}

func (d *InstanceDB) queryMessages(query string, args ...any) ([]Message, error) {
	rows, err := d.db.Query(query, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	out := []Message{}
	for rows.Next() {
		m, err := scanMessage(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, m)
	}
	return out, rows.Err()
}

func scanMessage(r rowScanner) (Message, error) {
	var m Message
	var kind, authorKind, mentionsJSON string
	err := r.Scan(
		&m.ID, &kind, &authorKind, &m.AuthorMemberID, &m.AuthorName,
		&m.AuthorExecutor, &m.AuthorModel,
		&m.RecipientMemberID, &m.Body, &mentionsJSON, &m.HopCount, &m.CreatedMS,
	)
	if errors.Is(err, sql.ErrNoRows) {
		return Message{}, ErrNotFound
	}
	if err != nil {
		return Message{}, err
	}
	m.Kind = MessageKind(kind)
	m.AuthorKind = AuthorKind(authorKind)
	if mentionsJSON != "" {
		if err := json.Unmarshal([]byte(mentionsJSON), &m.Mentions); err != nil {
			return Message{}, fmt.Errorf("decode message mentions: %w", err)
		}
	}
	return m, nil
}

func validMessageKind(k MessageKind) bool {
	switch k {
	case MsgGroup, MsgDirect, MsgSystem, MsgTick, MsgCron:
		return true
	default:
		return false
	}
}

func validAuthorKind(k AuthorKind) bool {
	switch k {
	case AuthorHuman, AuthorMember, AuthorSystem:
		return true
	default:
		return false
	}
}

// ==================== 4. Member Reads ====================

func (d *InstanceDB) GetMemberRead(memberID string) (MemberRead, error) {
	if _, err := d.GetMember(memberID); err != nil {
		return MemberRead{}, err
	}
	var r MemberRead
	err := d.db.QueryRow(
		`SELECT member_id, last_delivered_msg_id, last_read_msg_id, updated_ms
		 FROM member_reads WHERE member_id = ?`,
		memberID,
	).Scan(&r.MemberID, &r.LastDeliveredMsgID, &r.LastReadMsgID, &r.UpdatedMS)
	if errors.Is(err, sql.ErrNoRows) {
		return MemberRead{MemberID: memberID}, nil
	}
	return r, err
}

// AdvanceDeliveredMsgID monotonically advances a member's last_delivered_msg_id cursor.
func (d *InstanceDB) AdvanceDeliveredMsgID(memberID string, msgID int64) (MemberRead, error) {
	if msgID < 0 {
		return MemberRead{}, fmt.Errorf("%w: msgID cannot be negative", ErrInvalid)
	}
	var out MemberRead
	err := d.Tx(func(tx *sql.Tx) error {
		now := d.nowMS()
		_, err := tx.Exec(
			`INSERT INTO member_reads(member_id, last_delivered_msg_id, last_read_msg_id, updated_ms)
			 VALUES(?, ?, 0, ?)
			 ON CONFLICT(member_id) DO UPDATE SET
			   last_delivered_msg_id = MAX(last_delivered_msg_id, excluded.last_delivered_msg_id),
			   updated_ms = CASE
			     WHEN excluded.last_delivered_msg_id > last_delivered_msg_id THEN excluded.updated_ms
			     ELSE updated_ms
			   END`,
			memberID, msgID, now,
		)
		if err != nil {
			if isForeignKeyViolation(err) {
				return fmt.Errorf("%w: %s", ErrMemberMissing, memberID)
			}
			return err
		}
		return tx.QueryRow(
			`SELECT member_id, last_delivered_msg_id, last_read_msg_id, updated_ms
			 FROM member_reads WHERE member_id = ?`,
			memberID,
		).Scan(&out.MemberID, &out.LastDeliveredMsgID, &out.LastReadMsgID, &out.UpdatedMS)
	})
	return out, err
}

// AdvanceReadMsgID monotonically advances a member's last_read_msg_id cursor.
func (d *InstanceDB) AdvanceReadMsgID(memberID string, msgID int64) (MemberRead, error) {
	if msgID < 0 {
		return MemberRead{}, fmt.Errorf("%w: msgID cannot be negative", ErrInvalid)
	}
	var out MemberRead
	err := d.Tx(func(tx *sql.Tx) error {
		now := d.nowMS()
		_, err := tx.Exec(
			`INSERT INTO member_reads(member_id, last_delivered_msg_id, last_read_msg_id, updated_ms)
			 VALUES(?, 0, ?, ?)
			 ON CONFLICT(member_id) DO UPDATE SET
			   last_read_msg_id = MAX(last_read_msg_id, excluded.last_read_msg_id),
			   updated_ms = CASE
			     WHEN excluded.last_read_msg_id > last_read_msg_id THEN excluded.updated_ms
			     ELSE updated_ms
			   END`,
			memberID, msgID, now,
		)
		if err != nil {
			if isForeignKeyViolation(err) {
				return fmt.Errorf("%w: %s", ErrMemberMissing, memberID)
			}
			return err
		}
		return tx.QueryRow(
			`SELECT member_id, last_delivered_msg_id, last_read_msg_id, updated_ms
			 FROM member_reads WHERE member_id = ?`,
			memberID,
		).Scan(&out.MemberID, &out.LastDeliveredMsgID, &out.LastReadMsgID, &out.UpdatedMS)
	})
	return out, err
}

func (d *InstanceDB) ListMemberReads() ([]MemberRead, error) {
	rows, err := d.db.Query(
		`SELECT member_id, last_delivered_msg_id, last_read_msg_id, updated_ms
		 FROM member_reads ORDER BY member_id ASC`,
	)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	out := []MemberRead{}
	for rows.Next() {
		var r MemberRead
		if err := rows.Scan(&r.MemberID, &r.LastDeliveredMsgID, &r.LastReadMsgID, &r.UpdatedMS); err != nil {
			return nil, err
		}
		out = append(out, r)
	}
	return out, rows.Err()
}

// ==================== 5. Artifacts ====================

const artifactSelectCols = `id, task_id, member_id, member_name, path, summary, sha256, bytes,
	kind, revision, archived, created_ms, updated_ms, updated_by_member_id, updated_by_member_name`

func (d *InstanceDB) CreateArtifact(a Artifact) (Artifact, error) {
	a.MemberName = strings.TrimSpace(a.MemberName)
	if a.MemberName == "" {
		return Artifact{}, fmt.Errorf("%w: artifact memberName is required", ErrInvalid)
	}
	cleanPath, err := validateArtifactRelPath(a.Path)
	if err != nil {
		return Artifact{}, err
	}
	a.Path = cleanPath
	if a.Bytes < 0 {
		return Artifact{}, fmt.Errorf("%w: artifact bytes cannot be negative", ErrInvalid)
	}
	kind, err := NormalizeArtifactKind(a.Kind)
	if err != nil {
		return Artifact{}, err
	}
	a.Kind = kind
	a.TaskID = strings.TrimSpace(a.TaskID)
	a.MemberID = strings.TrimSpace(a.MemberID)
	if a.ID == "" {
		a.ID, err = randomPrefixedID("art-", 12)
		if err != nil {
			return Artifact{}, err
		}
	}
	if a.CreatedMS <= 0 {
		a.CreatedMS = d.nowMS()
	}
	if a.UpdatedMS <= 0 {
		a.UpdatedMS = a.CreatedMS
	}
	if a.UpdatedByMemberID == "" {
		a.UpdatedByMemberID = a.MemberID
	}
	if a.UpdatedByMemberName == "" {
		a.UpdatedByMemberName = a.MemberName
	}

	var saved Artifact
	err = d.Tx(func(tx *sql.Tx) error {
		_, execErr := tx.Exec(
			`INSERT INTO artifacts(
				id, task_id, member_id, member_name, path, summary, sha256, bytes,
				kind, revision, archived, created_ms, updated_ms, updated_by_member_id, updated_by_member_name
			) VALUES(?, ?, ?, ?, ?, ?, ?, ?, ?, 1, 0, ?, ?, ?, ?)
			ON CONFLICT(task_id, path) WHERE archived = 0 DO UPDATE SET
				sha256 = excluded.sha256,
				bytes = excluded.bytes,
				summary = excluded.summary,
				kind = excluded.kind,
				updated_ms = excluded.updated_ms,
				updated_by_member_id = excluded.member_id,
				updated_by_member_name = excluded.member_name,
				revision = artifacts.revision + 1`,
			a.ID, a.TaskID, a.MemberID, a.MemberName, a.Path, a.Summary, a.SHA256, a.Bytes,
			a.Kind, a.CreatedMS, a.UpdatedMS, a.UpdatedByMemberID, a.UpdatedByMemberName,
		)
		if execErr != nil {
			return execErr
		}
		saved, execErr = scanArtifact(tx.QueryRow(
			`SELECT `+artifactSelectCols+` FROM artifacts WHERE task_id = ? AND path = ? AND archived = 0`,
			a.TaskID, a.Path,
		))
		return execErr
	})
	return saved, err
}

func (d *InstanceDB) GetArtifact(artifactID string) (Artifact, error) {
	return scanArtifact(d.db.QueryRow(
		`SELECT `+artifactSelectCols+` FROM artifacts WHERE id = ?`,
		artifactID,
	))
}

func (d *InstanceDB) ListArtifacts(filter ArtifactFilter) ([]Artifact, error) {
	limit := filter.Limit
	if limit <= 0 {
		limit = defaultListLimit
	}
	var where []string
	var args []any

	if tid := strings.TrimSpace(filter.TaskID); tid != "" {
		where = append(where, "task_id = ?")
		args = append(args, tid)
	}
	kind := strings.ToLower(strings.TrimSpace(filter.Kind))
	switch kind {
	case "", "all":
	case ArtifactKindDeliverable, ArtifactKindEvidence:
		where = append(where, "kind = ?")
		args = append(args, kind)
	default:
		return nil, fmt.Errorf("%w: invalid artifact kind filter %q (want all|deliverable|evidence)", ErrInvalid, filter.Kind)
	}
	arch := strings.ToLower(strings.TrimSpace(filter.Archived))
	switch arch {
	case "", ArtifactArchivedActive:
		where = append(where, "archived = 0")
	case ArtifactArchivedArchived:
		where = append(where, "archived = 1")
	case ArtifactArchivedAll:
	default:
		return nil, fmt.Errorf("%w: invalid artifact archived filter %q (want active|archived|all)", ErrInvalid, filter.Archived)
	}

	query := `SELECT ` + artifactSelectCols + ` FROM artifacts`
	if len(where) > 0 {
		query += ` WHERE ` + strings.Join(where, " AND ")
	}
	query += ` ORDER BY updated_ms DESC, created_ms DESC, id DESC LIMIT ?`
	args = append(args, limit)

	rows, err := d.db.Query(query, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	out := []Artifact{}
	for rows.Next() {
		a, err := scanArtifact(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, a)
	}
	return out, rows.Err()
}

func (d *InstanceDB) ArchiveArtifact(artifactID string, archived bool) (Artifact, error) {
	var updated Artifact
	err := d.Tx(func(tx *sql.Tx) error {
		cur, err := scanArtifact(tx.QueryRow(
			`SELECT `+artifactSelectCols+` FROM artifacts WHERE id = ?`,
			artifactID,
		))
		if err != nil {
			return err
		}
		cur.Archived = archived
		cur.UpdatedMS = d.nowMS()
		if _, err := tx.Exec(
			`UPDATE artifacts SET archived = ?, updated_ms = ? WHERE id = ?`,
			boolToInt(cur.Archived), cur.UpdatedMS, cur.ID,
		); err != nil {
			if isUniqueViolation(err) {
				return fmt.Errorf("%w: active artifact already exists for task %q and path %q", ErrConflict, cur.TaskID, cur.Path)
			}
			return err
		}
		updated = cur
		return nil
	})
	return updated, err
}

func (d *InstanceDB) DeleteArtifact(artifactID string) error {
	return d.Tx(func(tx *sql.Tx) error {
		res, err := tx.Exec(`DELETE FROM artifacts WHERE id = ?`, artifactID)
		if err != nil {
			return err
		}
		n, err := res.RowsAffected()
		if err != nil {
			return err
		}
		if n == 0 {
			return ErrNotFound
		}
		return nil
	})
}

func scanArtifact(r rowScanner) (Artifact, error) {
	var a Artifact
	var archived int
	err := r.Scan(
		&a.ID, &a.TaskID, &a.MemberID, &a.MemberName, &a.Path,
		&a.Summary, &a.SHA256, &a.Bytes,
		&a.Kind, &a.Revision, &archived, &a.CreatedMS, &a.UpdatedMS,
		&a.UpdatedByMemberID, &a.UpdatedByMemberName,
	)
	if errors.Is(err, sql.ErrNoRows) {
		return Artifact{}, ErrNotFound
	}
	if err != nil {
		return Artifact{}, err
	}
	if a.Kind == "" {
		a.Kind = ArtifactKindDeliverable
	}
	if a.Revision <= 0 {
		a.Revision = 1
	}
	a.Archived = archived != 0
	return a, nil
}

// ==================== 5b. Memory Digests ====================

func (d *InstanceDB) GetMemoryDigest(scopeKey string) (MemoryDigest, error) {
	var md MemoryDigest
	err := d.db.QueryRow(
		`SELECT scope_key, path, sha256, bytes, lines, updated_ms FROM memory_digests WHERE scope_key = ?`,
		scopeKey,
	).Scan(&md.ScopeKey, &md.Path, &md.SHA256, &md.Bytes, &md.Lines, &md.UpdatedMS)
	if errors.Is(err, sql.ErrNoRows) {
		return MemoryDigest{}, ErrNotFound
	}
	return md, err
}

func (d *InstanceDB) UpsertMemoryDigest(md MemoryDigest) (MemoryDigest, error) {
	if md.UpdatedMS <= 0 {
		md.UpdatedMS = d.nowMS()
	}
	err := d.Tx(func(tx *sql.Tx) error {
		_, execErr := tx.Exec(
			`INSERT INTO memory_digests(scope_key, path, sha256, bytes, lines, updated_ms)
			 VALUES(?, ?, ?, ?, ?, ?)
			 ON CONFLICT(scope_key) DO UPDATE SET
			   path = excluded.path,
			   sha256 = excluded.sha256,
			   bytes = excluded.bytes,
			   lines = excluded.lines,
			   updated_ms = excluded.updated_ms`,
			md.ScopeKey, md.Path, md.SHA256, md.Bytes, md.Lines, md.UpdatedMS,
		)
		return execErr
	})
	return md, err
}

func (d *InstanceDB) ListMemoryDigests() ([]MemoryDigest, error) {
	rows, err := d.db.Query(
		`SELECT scope_key, path, sha256, bytes, lines, updated_ms FROM memory_digests ORDER BY scope_key ASC`,
	)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []MemoryDigest{}
	for rows.Next() {
		var md MemoryDigest
		if err := rows.Scan(&md.ScopeKey, &md.Path, &md.SHA256, &md.Bytes, &md.Lines, &md.UpdatedMS); err != nil {
			return nil, err
		}
		out = append(out, md)
	}
	return out, rows.Err()
}

func validateArtifactRelPath(raw string) (string, error) {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" {
		return "", fmt.Errorf("%w: artifact path is required", ErrInvalid)
	}
	if strings.HasPrefix(trimmed, "/") || strings.HasPrefix(trimmed, `\`) || filepath.IsAbs(trimmed) {
		return "", fmt.Errorf("%w: artifact path must be relative", ErrInvalid)
	}
	normalized := strings.ReplaceAll(trimmed, `\`, "/")
	clean := filepath.ToSlash(filepath.Clean(normalized))
	if clean == "." || clean == ".." || strings.HasPrefix(clean, "../") || strings.HasPrefix(clean, "/") {
		return "", fmt.Errorf("%w: artifact path escapes project directory", ErrInvalid)
	}
	return clean, nil
}

// ==================== 6. Crons ====================

const cronSelectCols = `id, name, target_member_id, schedule, timezone, run_at_ms,
	prompt, delivery_mode, enabled, last_run_ms, next_run_ms, created_by, created_ms`

func (d *InstanceDB) CreateCron(c CronJob) (CronJob, error) {
	c.TargetMemberID = strings.TrimSpace(c.TargetMemberID)
	c.Schedule = strings.TrimSpace(c.Schedule)
	c.Timezone = strings.TrimSpace(c.Timezone)
	c.Prompt = strings.TrimSpace(c.Prompt)
	c.CreatedBy = strings.TrimSpace(c.CreatedBy)
	if c.TargetMemberID == "" {
		return CronJob{}, fmt.Errorf("%w: targetMemberId is required", ErrInvalid)
	}
	if c.Prompt == "" {
		return CronJob{}, fmt.Errorf("%w: cron prompt is required", ErrInvalid)
	}
	if c.Schedule == "" && c.RunAtMS <= 0 {
		return CronJob{}, fmt.Errorf("%w: either schedule or runAtMs is required", ErrInvalid)
	}
	deliveryMode, err := NormalizeCronDeliveryMode(c.DeliveryMode)
	if err != nil {
		return CronJob{}, err
	}
	c.DeliveryMode = deliveryMode
	if c.CreatedBy == "" {
		c.CreatedBy = "human"
	}
	if c.ID == "" {
		c.ID, err = randomPrefixedID("crn-", 12)
		if err != nil {
			return CronJob{}, err
		}
	}
	if c.CreatedMS <= 0 {
		c.CreatedMS = d.nowMS()
	}
	if c.NextRunMS == 0 && c.RunAtMS > 0 {
		c.NextRunMS = c.RunAtMS
	}

	err = d.Tx(func(tx *sql.Tx) error {
		_, execErr := tx.Exec(
			`INSERT INTO crons(
				id, name, target_member_id, schedule, timezone, run_at_ms,
				prompt, delivery_mode, enabled, last_run_ms, next_run_ms, created_by, created_ms
			) VALUES(?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`,
			c.ID, c.Name, c.TargetMemberID, c.Schedule, c.Timezone, c.RunAtMS,
			c.Prompt, c.DeliveryMode, boolToInt(c.Enabled), c.LastRunMS, c.NextRunMS, c.CreatedBy, c.CreatedMS,
		)
		if execErr != nil && isForeignKeyViolation(execErr) {
			return fmt.Errorf("%w: target member %q", ErrMemberMissing, c.TargetMemberID)
		}
		return execErr
	})
	return c, err
}

func (d *InstanceDB) GetCron(cronID string) (CronJob, error) {
	return scanCron(d.db.QueryRow(
		`SELECT `+cronSelectCols+` FROM crons WHERE id = ?`,
		cronID,
	))
}

func (d *InstanceDB) ListCrons(enabledOnly bool) ([]CronJob, error) {
	query := `SELECT ` + cronSelectCols + ` FROM crons`
	if enabledOnly {
		query += ` WHERE enabled = 1`
	}
	query += ` ORDER BY created_ms ASC, id ASC`
	return d.queryCrons(query)
}

// ListDueCrons scans enabled cron jobs and one-shot alarms whose next_run_ms <= nowMS.
func (d *InstanceDB) ListDueCrons(nowMS int64) ([]CronJob, error) {
	return d.queryCrons(
		`SELECT `+cronSelectCols+`
		 FROM crons
		 WHERE enabled = 1 AND next_run_ms > 0 AND next_run_ms <= ?
		 ORDER BY next_run_ms ASC, id ASC`,
		nowMS,
	)
}

// RecordCronRun persists the last execution timestamp, next scheduled run, and enabled flag.
func (d *InstanceDB) RecordCronRun(cronID string, lastRunMS, nextRunMS int64, enabled bool) (CronJob, error) {
	var updated CronJob
	err := d.Tx(func(tx *sql.Tx) error {
		res, err := tx.Exec(
			`UPDATE crons SET last_run_ms = ?, next_run_ms = ?, enabled = ? WHERE id = ?`,
			lastRunMS, nextRunMS, boolToInt(enabled), cronID,
		)
		if err != nil {
			return err
		}
		n, err := res.RowsAffected()
		if err != nil {
			return err
		}
		if n == 0 {
			return ErrCronMissing
		}
		updated, err = scanCron(tx.QueryRow(
			`SELECT `+cronSelectCols+` FROM crons WHERE id = ?`,
			cronID,
		))
		return err
	})
	return updated, err
}

func recordCronRunIfMatchTx(tx *sql.Tx, expected CronJob, lastRunMS, nextRunMS int64, enabled bool) (CronJob, bool, error) {
	res, err := tx.Exec(
		`UPDATE crons
		 SET last_run_ms = ?, next_run_ms = ?, enabled = ?
		 WHERE id = ? AND enabled = 1 AND next_run_ms = ? AND schedule = ? AND timezone = ?`,
		lastRunMS, nextRunMS, boolToInt(enabled),
		expected.ID, expected.NextRunMS, expected.Schedule, expected.Timezone,
	)
	if err != nil {
		return CronJob{}, false, err
	}
	n, err := res.RowsAffected()
	if err != nil {
		return CronJob{}, false, err
	}
	if n == 0 {
		return CronJob{}, false, nil
	}
	updated, err := scanCron(tx.QueryRow(
		`SELECT `+cronSelectCols+` FROM crons WHERE id = ?`,
		expected.ID,
	))
	if err != nil {
		return CronJob{}, false, err
	}
	return updated, true, nil
}

// UpdateCron mutates mutable fields on an existing cron job or one-shot reminder.
func (d *InstanceDB) UpdateCron(cronID string, patch CronPatch) (CronJob, error) {
	return d.UpdateCronWith(cronID, func(CronJob) (CronPatch, error) {
		return patch, nil
	})
}

// UpdateCronWith atomically reads the current cron job inside an immediate write transaction,
// computes the patch from that fresh row, validates, and persists the update.
func (d *InstanceDB) UpdateCronWith(cronID string, buildPatch func(cur CronJob) (CronPatch, error)) (CronJob, error) {
	var updated CronJob
	err := d.Tx(func(tx *sql.Tx) error {
		cur, err := scanCron(tx.QueryRow(
			`SELECT `+cronSelectCols+` FROM crons WHERE id = ?`,
			cronID,
		))
		if err != nil {
			return err
		}
		patch, err := buildPatch(cur)
		if err != nil {
			return err
		}
		updated, err = applyCronPatchTx(tx, cur, patch)
		return err
	})
	return updated, err
}

func applyCronPatchTx(tx *sql.Tx, cur CronJob, patch CronPatch) (CronJob, error) {
	if patch.Name != nil {
		cur.Name = strings.TrimSpace(*patch.Name)
	}
	if patch.TargetMemberID != nil {
		targetID := strings.TrimSpace(*patch.TargetMemberID)
		if targetID == "" {
			return CronJob{}, fmt.Errorf("%w: targetMemberId cannot be empty", ErrInvalid)
		}
		var retired int
		if err := tx.QueryRow(`SELECT retired FROM members WHERE id = ?`, targetID).Scan(&retired); err != nil {
			if errors.Is(err, sql.ErrNoRows) {
				return CronJob{}, fmt.Errorf("%w: target member %q", ErrMemberMissing, targetID)
			}
			return CronJob{}, err
		}
		if retired != 0 {
			return CronJob{}, fmt.Errorf("%w: target member %s is retired", ErrInvalid, targetID)
		}
		cur.TargetMemberID = targetID
	}
	if patch.Schedule != nil {
		cur.Schedule = strings.TrimSpace(*patch.Schedule)
	}
	if patch.Timezone != nil {
		cur.Timezone = strings.TrimSpace(*patch.Timezone)
	}
	if patch.Prompt != nil {
		prompt := strings.TrimSpace(*patch.Prompt)
		if prompt == "" {
			return CronJob{}, fmt.Errorf("%w: cron prompt cannot be empty", ErrInvalid)
		}
		cur.Prompt = prompt
	}
	if patch.DeliveryMode != nil {
		mode, err := NormalizeCronDeliveryMode(*patch.DeliveryMode)
		if err != nil {
			return CronJob{}, err
		}
		cur.DeliveryMode = mode
	}
	if patch.Enabled != nil {
		cur.Enabled = *patch.Enabled
	}
	if patch.RunAtMS != nil {
		cur.RunAtMS = *patch.RunAtMS
	}
	if patch.NextRunMS != nil {
		cur.NextRunMS = *patch.NextRunMS
	}
	if cur.Schedule == "" && cur.RunAtMS <= 0 {
		return CronJob{}, fmt.Errorf("%w: either schedule or runAtMs is required", ErrInvalid)
	}

	_, err := tx.Exec(
		`UPDATE crons
		 SET name = ?, target_member_id = ?, schedule = ?, timezone = ?, run_at_ms = ?,
		     prompt = ?, delivery_mode = ?, enabled = ?, next_run_ms = ?
		 WHERE id = ?`,
		cur.Name, cur.TargetMemberID, cur.Schedule, cur.Timezone, cur.RunAtMS,
		cur.Prompt, cur.DeliveryMode, boolToInt(cur.Enabled), cur.NextRunMS, cur.ID,
	)
	if err != nil {
		if isForeignKeyViolation(err) {
			return CronJob{}, fmt.Errorf("%w: target member %q", ErrMemberMissing, cur.TargetMemberID)
		}
		return CronJob{}, err
	}
	return cur, nil
}

func (d *InstanceDB) DeleteCron(cronID string) error {
	return d.Tx(func(tx *sql.Tx) error {
		res, err := tx.Exec(`DELETE FROM crons WHERE id = ?`, cronID)
		if err != nil {
			return err
		}
		n, err := res.RowsAffected()
		if err != nil {
			return err
		}
		if n == 0 {
			return ErrCronMissing
		}
		return nil
	})
}

func (d *InstanceDB) queryCrons(query string, args ...any) ([]CronJob, error) {
	rows, err := d.db.Query(query, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	out := []CronJob{}
	for rows.Next() {
		c, err := scanCron(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, c)
	}
	return out, rows.Err()
}

func scanCron(r rowScanner) (CronJob, error) {
	var c CronJob
	var enabled int
	err := r.Scan(
		&c.ID, &c.Name, &c.TargetMemberID, &c.Schedule, &c.Timezone, &c.RunAtMS,
		&c.Prompt, &c.DeliveryMode, &enabled, &c.LastRunMS, &c.NextRunMS, &c.CreatedBy, &c.CreatedMS,
	)
	if errors.Is(err, sql.ErrNoRows) {
		return CronJob{}, ErrCronMissing
	}
	if err != nil {
		return CronJob{}, err
	}
	if strings.TrimSpace(c.DeliveryMode) == "" {
		c.DeliveryMode = CronDeliveryDirect
	}
	c.Enabled = enabled != 0
	return c, nil
}

// ==================== 7. Tick State ====================

func (d *InstanceDB) GetTickState(memberID string) (TickState, error) {
	if _, err := d.GetMember(memberID); err != nil {
		return TickState{}, err
	}
	var st TickState
	err := d.db.QueryRow(
		`SELECT member_id, last_cursor, repeated_count, last_tick_ms, revive_count, next_revive_ms
		 FROM tick_state WHERE member_id = ?`,
		memberID,
	).Scan(&st.MemberID, &st.LastCursor, &st.RepeatedCount, &st.LastTickMS, &st.ReviveCount, &st.NextReviveMS)
	if errors.Is(err, sql.ErrNoRows) {
		return TickState{MemberID: memberID}, nil
	}
	return st, err
}

func (d *InstanceDB) SaveTickState(st TickState) (TickState, error) {
	if strings.TrimSpace(st.MemberID) == "" {
		return TickState{}, fmt.Errorf("%w: memberId is required", ErrInvalid)
	}
	err := d.Tx(func(tx *sql.Tx) error {
		_, execErr := tx.Exec(
			`INSERT INTO tick_state(
				member_id, last_cursor, repeated_count, last_tick_ms, revive_count, next_revive_ms
			) VALUES(?, ?, ?, ?, ?, ?)
			ON CONFLICT(member_id) DO UPDATE SET
				last_cursor = excluded.last_cursor,
				repeated_count = excluded.repeated_count,
				last_tick_ms = excluded.last_tick_ms,
				revive_count = excluded.revive_count,
				next_revive_ms = excluded.next_revive_ms`,
			st.MemberID, st.LastCursor, st.RepeatedCount, st.LastTickMS, st.ReviveCount, st.NextReviveMS,
		)
		if execErr != nil && isForeignKeyViolation(execErr) {
			return fmt.Errorf("%w: %s", ErrMemberMissing, st.MemberID)
		}
		return execErr
	})
	return st, err
}

func (d *InstanceDB) ListTickStates() ([]TickState, error) {
	rows, err := d.db.Query(
		`SELECT member_id, last_cursor, repeated_count, last_tick_ms, revive_count, next_revive_ms
		 FROM tick_state ORDER BY member_id ASC`,
	)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	out := []TickState{}
	for rows.Next() {
		var st TickState
		if err := rows.Scan(&st.MemberID, &st.LastCursor, &st.RepeatedCount, &st.LastTickMS, &st.ReviveCount, &st.NextReviveMS); err != nil {
			return nil, err
		}
		out = append(out, st)
	}
	return out, rows.Err()
}

// ==================== Internal SQL helpers ====================

func boolToInt(v bool) int {
	if v {
		return 1
	}
	return 0
}

func nullableString(s string) sql.NullString {
	if s == "" {
		return sql.NullString{}
	}
	return sql.NullString{String: s, Valid: true}
}

func isUniqueViolation(err error) bool {
	if err == nil {
		return false
	}
	msg := err.Error()
	return strings.Contains(msg, "UNIQUE constraint failed") ||
		strings.Contains(msg, "PRIMARY KEY constraint failed")
}

func isForeignKeyViolation(err error) bool {
	if err == nil {
		return false
	}
	return strings.Contains(err.Error(), "FOREIGN KEY constraint failed")
}
