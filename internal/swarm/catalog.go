package swarm

import (
	"crypto/rand"
	"database/sql"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
)

const (
	swarmIDPrefix    = "sw-"
	swarmIDRandLen   = 8
	swarmIDAlphabet  = "abcdefghijklmnopqrstuvwxyz0123456789"
	swarmIDMaxLen    = 64
	swarmIDSuffixMin = 4
)

// NewSwarmID generates a random 8-character lowercase alphanumeric Swarm ID prefixed with "sw-"
// (for example, "sw-a7k9m2p4").
func NewSwarmID() (string, error) {
	return randomPrefixedID(swarmIDPrefix, swarmIDRandLen)
}

func randomPrefixedID(prefix string, length int) (string, error) {
	const alphabetLen = len(swarmIDAlphabet) // 36
	const maxUnbiased = (256 / alphabetLen) * alphabetLen

	out := make([]byte, len(prefix)+length)
	copy(out, prefix)

	buf := make([]byte, length*2)
	pos := len(prefix)
	for pos < len(out) {
		if _, err := rand.Read(buf); err != nil {
			return "", fmt.Errorf("generate id: %w", err)
		}
		for _, b := range buf {
			if int(b) >= maxUnbiased {
				continue
			}
			out[pos] = swarmIDAlphabet[int(b)%alphabetLen]
			pos++
			if pos == len(out) {
				break
			}
		}
	}
	return string(out), nil
}

// ValidateSwarmID rejects empty, malformed, or path-traversing Swarm IDs.
// It accepts both newly generated 8-char IDs ("sw-a7k9m2p4") and legacy hex IDs
// ("sw-63020cb635af47eeb76d1025a865aa56").
func ValidateSwarmID(id string) error {
	if len(id) > swarmIDMaxLen || !strings.HasPrefix(id, swarmIDPrefix) {
		return fmt.Errorf("%w: invalid swarm id %q", ErrInvalid, id)
	}
	suffix := id[len(swarmIDPrefix):]
	if len(suffix) < swarmIDSuffixMin {
		return fmt.Errorf("%w: invalid swarm id %q", ErrInvalid, id)
	}
	for i := 0; i < len(suffix); i++ {
		c := suffix[i]
		isLower := c >= 'a' && c <= 'z'
		isDigit := c >= '0' && c <= '9'
		isDash := c == '-' && i > 0 && i < len(suffix)-1
		if !isLower && !isDigit && !isDash {
			return fmt.Errorf("%w: invalid swarm id %q", ErrInvalid, id)
		}
	}
	return nil
}

// CreateSwarm registers a Swarm in swarm-catalog.db, creates its isolated swarm.db,
// and atomically inserts any initialMembers.
func (s *Store) CreateSwarm(entry SwarmEntry, initialMembers []Member) (SwarmEntry, error) {
	entry.Name = strings.TrimSpace(entry.Name)
	entry.Slug = strings.TrimSpace(entry.Slug)
	entry.ProjectID = strings.TrimSpace(entry.ProjectID)
	entry.ProjectDir = strings.TrimSpace(entry.ProjectDir)
	if entry.Name == "" {
		return SwarmEntry{}, fmt.Errorf("%w: swarm name is required", ErrInvalid)
	}
	if entry.Slug != "" {
		if err := ValidateSlug(entry.Slug); err != nil {
			return SwarmEntry{}, err
		}
	}
	if entry.ProjectDir == "" || !filepath.IsAbs(entry.ProjectDir) {
		return SwarmEntry{}, fmt.Errorf("%w: projectDir must be an absolute path", ErrInvalid)
	}
	entry.ProjectDir = filepath.Clean(entry.ProjectDir)

	if entry.ID == "" {
		var err error
		entry.ID, err = NewSwarmID()
		if err != nil {
			return SwarmEntry{}, err
		}
	}
	if err := ValidateSwarmID(entry.ID); err != nil {
		return SwarmEntry{}, err
	}

	dir, err := s.SwarmDir(entry.ID)
	if err != nil {
		return SwarmEntry{}, err
	}

	var slot *swarmSlot
	for {
		slot, err = s.getOrCreateSlot(entry.ID)
		if err != nil {
			return SwarmEntry{}, err
		}
		slot.mu.Lock()
		if slot.deleted {
			slot.mu.Unlock()
			continue
		}
		break
	}
	defer slot.mu.Unlock()

	if s.isClosed() {
		return SwarmEntry{}, errors.New("swarm store is closed")
	}

	_, statErr := os.Stat(dir)
	dirExisted := statErr == nil

	now := s.nowMS()
	if entry.CreatedMS <= 0 {
		entry.CreatedMS = now
	}
	if entry.UpdatedMS <= 0 {
		entry.UpdatedMS = entry.CreatedMS
	}

	err = s.catalog.Tx(func(tx *sql.Tx) error {
		if entry.Slug == "" {
			used, usedErr := activeSwarmSlugsTx(tx, entry.ProjectDir, entry.ProjectID, "")
			if usedErr != nil {
				return usedErr
			}
			// Avoid colliding with any existing .roami/teams/<dir> on disk (e.g. archived teams).
			for k := range existingTeamDirs(entry.ProjectDir) {
				used[k] = true
			}
			entry.Slug = GenerateUniqueSlug(entry.Name, "team", used)
		} else {
			if dirErr := ensureTargetTeamDirAvailable(entry.ProjectDir, entry.Slug); dirErr != nil {
				return dirErr
			}
		}
		_, execErr := tx.Exec(
			`INSERT INTO swarm_catalog(id, name, slug, project_id, project_dir, paused, archived, created_ms, updated_ms)
			 VALUES(?, ?, ?, ?, ?, ?, ?, ?, ?)`,
			entry.ID,
			entry.Name,
			entry.Slug,
			entry.ProjectID,
			entry.ProjectDir,
			boolToInt(entry.Paused),
			boolToInt(entry.Archived),
			entry.CreatedMS,
			entry.UpdatedMS,
		)
		if execErr != nil {
			if isUniqueViolation(execErr) {
				return fmt.Errorf("%w: swarm %s or slug %q already exists", ErrConflict, entry.ID, entry.Slug)
			}
			return execErr
		}
		return nil
	})
	if err != nil {
		return SwarmEntry{}, err
	}

	inst, err := s.openInstanceLocked(entry.ID, slot)
	if err != nil {
		s.rollbackCatalogCreationLocked(entry.ID, slot, dir, dirExisted)
		return SwarmEntry{}, err
	}

	if len(initialMembers) > 0 {
		err = inst.Tx(func(tx *sql.Tx) error {
			for _, m := range initialMembers {
				if _, insErr := insertMemberTx(tx, m, inst.nowMS()); insErr != nil {
					return insErr
				}
			}
			return nil
		})
		if err != nil {
			s.rollbackCatalogCreationLocked(entry.ID, slot, dir, dirExisted)
			return SwarmEntry{}, err
		}
	}

	slot.archived = entry.Archived
	if entry.Archived && slot.inst != nil {
		_ = slot.inst.Close()
		slot.inst = nil
	}
	return entry, nil
}

func (s *Store) rollbackCatalogCreationLocked(swarmID string, slot *swarmSlot, dir string, dirExisted bool) {
	if slot.inst != nil {
		_ = slot.inst.Close()
		slot.inst = nil
	}
	slot.deleted = true
	s.removeSlotIfMatch(swarmID, slot)
	if !dirExisted {
		_ = os.RemoveAll(dir)
	} else {
		dbPath := filepath.Join(dir, "swarm.db")
		_ = os.Remove(dbPath)
		_ = os.Remove(dbPath + "-wal")
		_ = os.Remove(dbPath + "-shm")
	}
	_, _ = s.catalog.Exec(`DELETE FROM swarm_catalog WHERE id = ?`, swarmID)
}

const catalogSelectCols = `id, name, slug, project_id, project_dir, paused, archived, created_ms, updated_ms`

func activeSwarmSlugsTx(tx *sql.Tx, projectDir, projectID, excludeID string) (map[string]bool, error) {
	used := make(map[string]bool)
	query := `SELECT slug FROM swarm_catalog WHERE archived = 0 AND (project_dir = ?`
	args := []any{projectDir}
	if projectID != "" {
		query += ` OR project_id = ?`
		args = append(args, projectID)
	}
	query += `)`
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

// GetSwarm fetches a single Swarm entry from the global catalog.
func (s *Store) GetSwarm(swarmID string) (SwarmEntry, error) {
	if err := ValidateSwarmID(swarmID); err != nil {
		return SwarmEntry{}, err
	}
	return scanSwarmEntry(s.catalog.QueryRow(
		`SELECT `+catalogSelectCols+` FROM swarm_catalog WHERE id = ?`,
		swarmID,
	))
}

// ListSwarms returns Swarm entries matching filter from the global catalog.
func (s *Store) ListSwarms(filter SwarmFilter) ([]SwarmEntry, error) {
	var where []string
	var args []any
	if pid := strings.TrimSpace(filter.ProjectID); pid != "" {
		where = append(where, "project_id = ?")
		args = append(args, pid)
	}
	if !filter.IncludeArchived {
		where = append(where, "archived = 0")
	}

	query := `SELECT ` + catalogSelectCols + ` FROM swarm_catalog`
	if len(where) > 0 {
		query += " WHERE " + strings.Join(where, " AND ")
	}
	query += " ORDER BY updated_ms DESC, created_ms DESC, id ASC"

	rows, err := s.catalog.Query(query, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	entries := []SwarmEntry{}
	for rows.Next() {
		entry, err := scanSwarmEntry(rows)
		if err != nil {
			return nil, err
		}
		entries = append(entries, entry)
	}
	return entries, rows.Err()
}

// UpdateSwarm updates mutable catalog fields (name, paused, archived).
// Archiving a Swarm atomically waits for in-flight WithInstance calls, closes its cached
// instance connection, and blocks reopening until unarchived.
func (s *Store) UpdateSwarm(swarmID string, patch SwarmPatch) (SwarmEntry, error) {
	if err := ValidateSwarmID(swarmID); err != nil {
		return SwarmEntry{}, err
	}

	slot, err := s.getOrCreateSlot(swarmID)
	if err != nil {
		return SwarmEntry{}, err
	}
	slot.mu.Lock()
	defer slot.mu.Unlock()
	if slot.deleted {
		return SwarmEntry{}, fmt.Errorf("%w: %s", ErrNotFound, swarmID)
	}

	var updated SwarmEntry
	err = s.catalog.Tx(func(tx *sql.Tx) error {
		cur, err := scanSwarmEntry(tx.QueryRow(
			`SELECT `+catalogSelectCols+` FROM swarm_catalog WHERE id = ?`,
			swarmID,
		))
		if err != nil {
			return err
		}
		if patch.Slug != nil {
			reqSlug := strings.TrimSpace(*patch.Slug)
			if cur.Slug != "" && reqSlug != cur.Slug {
				return fmt.Errorf("%w: swarm slug %q cannot be modified via UpdateSwarm; use RenameSwarmSlug", ErrSlugImmutable, cur.Slug)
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
				return fmt.Errorf("%w: swarm name cannot be empty", ErrInvalid)
			}
			cur.Name = name
		}
		if patch.Paused != nil {
			cur.Paused = *patch.Paused
		}
		if patch.Archived != nil {
			cur.Archived = *patch.Archived
		}
		cur.UpdatedMS = s.nowMS()

		_, err = tx.Exec(
			`UPDATE swarm_catalog SET name = ?, slug = ?, paused = ?, archived = ?, updated_ms = ? WHERE id = ?`,
			cur.Name,
			cur.Slug,
			boolToInt(cur.Paused),
			boolToInt(cur.Archived),
			cur.UpdatedMS,
			cur.ID,
		)
		if err != nil {
			if isUniqueViolation(err) {
				return fmt.Errorf("%w: swarm slug %q already exists", ErrConflict, cur.Slug)
			}
			return err
		}
		updated = cur
		return nil
	})
	if err != nil {
		if errors.Is(err, ErrNotFound) {
			slot.deleted = true
			s.removeSlotIfMatch(swarmID, slot)
		}
		return SwarmEntry{}, err
	}

	slot.archived = updated.Archived
	if updated.Archived && slot.inst != nil {
		closeErr := slot.inst.Close()
		slot.inst = nil
		if closeErr != nil {
			return updated, closeErr
		}
	}
	return updated, nil
}

// DeleteSwarm waits for any in-flight WithInstance calls on swarmID, marks the slot deleted,
// closes the database connection, removes its catalog row, and deletes ~/.roami/swarms/<swarm_id>.
func (s *Store) DeleteSwarm(swarmID string) error {
	if err := ValidateSwarmID(swarmID); err != nil {
		return err
	}
	dir, err := s.SwarmDir(swarmID)
	if err != nil {
		return err
	}

	slot, err := s.getOrCreateSlot(swarmID)
	if err != nil {
		return err
	}
	slot.mu.Lock()
	defer slot.mu.Unlock()
	if slot.deleted {
		return fmt.Errorf("%w: %s", ErrNotFound, swarmID)
	}

	var deleted bool
	err = s.catalog.Tx(func(tx *sql.Tx) error {
		res, execErr := tx.Exec(`DELETE FROM swarm_catalog WHERE id = ?`, swarmID)
		if execErr != nil {
			return execErr
		}
		n, err := res.RowsAffected()
		if err != nil {
			return err
		}
		deleted = n > 0
		return nil
	})
	if err != nil {
		return err
	}
	if !deleted {
		slot.deleted = true
		s.removeSlotIfMatch(swarmID, slot)
		return fmt.Errorf("%w: %s", ErrNotFound, swarmID)
	}

	slot.deleted = true
	var closeErr error
	if slot.inst != nil {
		closeErr = slot.inst.Close()
		slot.inst = nil
	}
	s.removeSlotIfMatch(swarmID, slot)

	removeErr := os.RemoveAll(dir)
	return errors.Join(closeErr, removeErr)
}

type rowScanner interface {
	Scan(dest ...any) error
}

// existingTeamDirs returns directory/entry names already present under <projectDir>/.roami/teams/.
func existingTeamDirs(projectDir string) map[string]bool {
	out := make(map[string]bool)
	entries, err := os.ReadDir(filepath.Join(projectDir, ".roami", "teams"))
	if err != nil {
		return out
	}
	for _, e := range entries {
		if name := strings.TrimSpace(e.Name()); name != "" {
			out[name] = true
		}
	}
	return out
}

// ensureTargetTeamDirAvailable unconditionally checks via Lstat that .roami/teams/<slug>
// does not already exist on disk (preventing reuse of archived/orphaned team directories)
// and that parent components are not symlinks.
func ensureTargetTeamDirAvailable(projectDir, slug string) error {
	if projectDir == "" || slug == "" {
		return nil
	}
	if err := verifyNoSymlinkComponents(projectDir, filepath.ToSlash(filepath.Join(".roami", "teams", slug))); err != nil {
		return err
	}
	targetDir := filepath.Join(projectDir, ".roami", "teams", slug)
	if _, err := os.Lstat(targetDir); err == nil {
		return fmt.Errorf("%w: target team directory %s already exists", ErrConflict, targetDir)
	} else if !errors.Is(err, os.ErrNotExist) {
		return fmt.Errorf("stat target team directory %s: %w", targetDir, err)
	}
	return nil
}

// RenameSwarmSlug atomically validates newSlug uniqueness, unconditionally rejects any
// existing target directory .roami/teams/<new>/, renames .roami/teams/<old>/ when present,
// and rolls back the directory rename if either SQL UPDATE or transaction commit fails.
func (s *Store) RenameSwarmSlug(swarmID, newSlug string) (SwarmEntry, error) {
	if err := ValidateSwarmID(swarmID); err != nil {
		return SwarmEntry{}, err
	}
	newSlug = strings.TrimSpace(newSlug)
	if err := ValidateSlug(newSlug); err != nil {
		return SwarmEntry{}, err
	}

	slot, err := s.getOrCreateSlot(swarmID)
	if err != nil {
		return SwarmEntry{}, err
	}
	slot.mu.Lock()
	defer slot.mu.Unlock()
	if slot.deleted {
		return SwarmEntry{}, fmt.Errorf("%w: %s", ErrNotFound, swarmID)
	}

	var updated SwarmEntry
	var oldDir, newDir string
	var renamed bool
	err = s.catalog.Tx(func(tx *sql.Tx) error {
		cur, err := scanSwarmEntry(tx.QueryRow(
			`SELECT `+catalogSelectCols+` FROM swarm_catalog WHERE id = ?`,
			swarmID,
		))
		if err != nil {
			return err
		}
		if cur.Slug == newSlug {
			updated = cur
			return nil
		}
		if !cur.Archived {
			used, usedErr := activeSwarmSlugsTx(tx, cur.ProjectDir, cur.ProjectID, cur.ID)
			if usedErr != nil {
				return usedErr
			}
			if used[newSlug] {
				return fmt.Errorf("%w: swarm slug %q is already in use", ErrConflict, newSlug)
			}
		}

		// Unconditionally verify target directory does not exist (even if oldDir doesn't exist yet).
		if err := ensureTargetTeamDirAvailable(cur.ProjectDir, newSlug); err != nil {
			return err
		}

		if cur.Slug != "" && cur.ProjectDir != "" {
			if err := verifyNoSymlinkComponents(cur.ProjectDir, filepath.ToSlash(filepath.Join(".roami", "teams", cur.Slug))); err != nil {
				return err
			}
			oldDir = filepath.Join(cur.ProjectDir, ".roami", "teams", cur.Slug)
			newDir = filepath.Join(cur.ProjectDir, ".roami", "teams", newSlug)
			if _, statErr := os.Lstat(oldDir); statErr == nil {
				if err := os.Rename(oldDir, newDir); err != nil {
					return fmt.Errorf("rename team directory %s -> %s: %w", oldDir, newDir, err)
				}
				renamed = true
			} else if !errors.Is(statErr, os.ErrNotExist) {
				return fmt.Errorf("stat team directory %s: %w", oldDir, statErr)
			}
		}

		cur.Slug = newSlug
		cur.UpdatedMS = s.nowMS()
		if _, err := tx.Exec(
			`UPDATE swarm_catalog SET slug = ?, updated_ms = ? WHERE id = ?`,
			cur.Slug, cur.UpdatedMS, cur.ID,
		); err != nil {
			if isUniqueViolation(err) {
				return fmt.Errorf("%w: swarm slug %q is already in use", ErrConflict, newSlug)
			}
			return err
		}
		updated = cur
		return nil
	})
	if err != nil {
		// Compensate directory rename on ANY failure, including tx.Commit() failure.
		if renamed {
			_ = os.Rename(newDir, oldDir)
		}
		if errors.Is(err, ErrNotFound) {
			slot.deleted = true
			s.removeSlotIfMatch(swarmID, slot)
		}
		return SwarmEntry{}, err
	}
	return updated, nil
}

func scanSwarmEntry(r rowScanner) (SwarmEntry, error) {
	var e SwarmEntry
	var paused, archived int
	err := r.Scan(&e.ID, &e.Name, &e.Slug, &e.ProjectID, &e.ProjectDir, &paused, &archived, &e.CreatedMS, &e.UpdatedMS)
	if errors.Is(err, sql.ErrNoRows) {
		return SwarmEntry{}, ErrNotFound
	}
	if err != nil {
		return SwarmEntry{}, err
	}
	e.Paused = paused != 0
	e.Archived = archived != 0
	return e, nil
}
