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
	entry.ProjectID = strings.TrimSpace(entry.ProjectID)
	entry.ProjectDir = strings.TrimSpace(entry.ProjectDir)
	if entry.Name == "" {
		return SwarmEntry{}, fmt.Errorf("%w: swarm name is required", ErrInvalid)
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

	now := s.nowMS()
	if entry.CreatedMS <= 0 {
		entry.CreatedMS = now
	}
	if entry.UpdatedMS <= 0 {
		entry.UpdatedMS = entry.CreatedMS
	}

	err := s.catalog.Tx(func(tx *sql.Tx) error {
		_, execErr := tx.Exec(
			`INSERT INTO swarm_catalog(id, name, project_id, project_dir, paused, archived, created_ms, updated_ms)
			 VALUES(?, ?, ?, ?, ?, ?, ?, ?)`,
			entry.ID,
			entry.Name,
			entry.ProjectID,
			entry.ProjectDir,
			boolToInt(entry.Paused),
			boolToInt(entry.Archived),
			entry.CreatedMS,
			entry.UpdatedMS,
		)
		if execErr != nil {
			if isUniqueViolation(execErr) {
				return fmt.Errorf("%w: swarm %s already exists", ErrConflict, entry.ID)
			}
			return execErr
		}
		return nil
	})
	if err != nil {
		return SwarmEntry{}, err
	}

	inst, err := s.openInstanceUnchecked(entry.ID)
	if err != nil {
		s.rollbackCatalogCreation(entry.ID)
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
			_ = s.CloseInstance(entry.ID)
			s.rollbackCatalogCreation(entry.ID)
			return SwarmEntry{}, err
		}
	}

	if entry.Archived {
		_ = s.CloseInstance(entry.ID)
	}
	return entry, nil
}

func (s *Store) rollbackCatalogCreation(swarmID string) {
	if dir, err := s.SwarmDir(swarmID); err == nil {
		_ = os.RemoveAll(dir)
	}
	_, _ = s.catalog.Exec(`DELETE FROM swarm_catalog WHERE id = ?`, swarmID)
}

// GetSwarm fetches a single Swarm entry from the global catalog.
func (s *Store) GetSwarm(swarmID string) (SwarmEntry, error) {
	if err := ValidateSwarmID(swarmID); err != nil {
		return SwarmEntry{}, err
	}
	return scanSwarmEntry(s.catalog.QueryRow(
		`SELECT id, name, project_id, project_dir, paused, archived, created_ms, updated_ms
		 FROM swarm_catalog WHERE id = ?`,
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

	query := `SELECT id, name, project_id, project_dir, paused, archived, created_ms, updated_ms FROM swarm_catalog`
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
// Archiving a Swarm closes its cached instance database connection.
func (s *Store) UpdateSwarm(swarmID string, patch SwarmPatch) (SwarmEntry, error) {
	if err := ValidateSwarmID(swarmID); err != nil {
		return SwarmEntry{}, err
	}

	var updated SwarmEntry
	err := s.catalog.Tx(func(tx *sql.Tx) error {
		cur, err := scanSwarmEntry(tx.QueryRow(
			`SELECT id, name, project_id, project_dir, paused, archived, created_ms, updated_ms
			 FROM swarm_catalog WHERE id = ?`,
			swarmID,
		))
		if err != nil {
			return err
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
			`UPDATE swarm_catalog SET name = ?, paused = ?, archived = ?, updated_ms = ? WHERE id = ?`,
			cur.Name,
			boolToInt(cur.Paused),
			boolToInt(cur.Archived),
			cur.UpdatedMS,
			cur.ID,
		)
		if err != nil {
			return err
		}
		updated = cur
		return nil
	})
	if err != nil {
		return SwarmEntry{}, err
	}

	if patch.Archived != nil && *patch.Archived {
		if closeErr := s.CloseInstance(swarmID); closeErr != nil {
			return updated, closeErr
		}
	}
	return updated, nil
}

// DeleteSwarm closes the Swarm's database connection, removes its catalog row,
// and deletes ~/.roami/swarms/<swarm_id>.
func (s *Store) DeleteSwarm(swarmID string) error {
	if err := ValidateSwarmID(swarmID); err != nil {
		return err
	}
	dir, err := s.SwarmDir(swarmID)
	if err != nil {
		return err
	}

	if err := s.CloseInstance(swarmID); err != nil {
		return err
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
		return fmt.Errorf("%w: %s", ErrNotFound, swarmID)
	}

	return os.RemoveAll(dir)
}

type rowScanner interface {
	Scan(dest ...any) error
}

func scanSwarmEntry(r rowScanner) (SwarmEntry, error) {
	var e SwarmEntry
	var paused, archived int
	err := r.Scan(&e.ID, &e.Name, &e.ProjectID, &e.ProjectDir, &paused, &archived, &e.CreatedMS, &e.UpdatedMS)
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
