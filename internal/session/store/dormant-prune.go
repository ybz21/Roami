package sessmeta

import (
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"reflect"
	"time"

	"github.com/ybz21/Roami/internal/session/lifecycle"
	metadb "github.com/ybz21/Roami/internal/storage"
)

const dormantMaintenance = "dormant-maintenance"

// LockRecovery keeps an in-flight revival out of the maintenance window.
func (s *Store) LockRecovery(ctx context.Context) (func(), error) {
	db, err := s.db()
	if err != nil {
		return nil, err
	}
	return sessionlifecycle.New(db, db.Path()).Acquire(ctx, dormantMaintenance, true)
}

type DormantBatch struct {
	Epoch   string         `json:"epoch"`
	BootID  string         `json:"bootId"`
	Backend string         `json:"backend"`
	Counts  map[string]int `json:"counts"`
}

type DormantPruneCandidate struct {
	ID     string `json:"id"`
	Dir    string `json:"dir"`
	DiedAt string `json:"diedAt"`
	Epoch  string `json:"epoch"`
	BootID string `json:"bootId"`
}

type DormantPrunePlan struct {
	Database   string                  `json:"database"`
	Before     time.Time               `json:"before"`
	Batches    []DormantBatch          `json:"batches"`
	Candidates []DormantPruneCandidate `json:"candidates"`
	Token      string                  `json:"token"`
	Removed    int                     `json:"removed"`
	Backup     string                  `json:"backup,omitempty"`
}

type DormantObservations struct {
	Live    map[string]bool
	Managed map[string]bool
	team    map[string]bool
}

func (s *Store) PruneDormant(before time.Time, token string, observe func() (DormantObservations, error)) (DormantPrunePlan, error) {
	paths, err := metadb.ResolvePaths(s.HomeDir, s.DataDir)
	if err != nil {
		return DormantPrunePlan{}, err
	}
	path := paths.MainPath()
	reader, err := metadb.OpenReadOnly(path)
	if err != nil {
		return DormantPrunePlan{}, err
	}
	observed, err := observe()
	if err != nil {
		reader.Close()
		return DormantPrunePlan{}, err
	}
	observed.team, _, err = dormantTeamSessions(paths, false)
	if err != nil {
		reader.Close()
		return DormantPrunePlan{}, err
	}
	plan, err := dormantPrunePlan(reader, path, before, observed, pruneDirectoryStatus)
	reader.Close()
	if err != nil {
		return plan, fmt.Errorf("读取休眠台账失败，请检查数据库与迁移状态: %w", err)
	}
	if token == "" || len(plan.Candidates) == 0 {
		return plan, nil
	}
	if token != plan.Token {
		return plan, fmt.Errorf("休眠台账候选已变化，请重新预览")
	}

	storageRelease, err := paths.Lock("storage", false)
	if err != nil {
		return plan, err
	}
	defer storageRelease()
	db, err := s.db()
	if err != nil {
		return plan, err
	}
	if db.Path() != path {
		return plan, fmt.Errorf("休眠台账路径已变化，请重新预览")
	}
	release, err := sessionlifecycle.New(db, db.Path()).Lock(dormantMaintenance, false, true)
	if err != nil {
		return plan, fmt.Errorf("无法锁定休眠台账，请等待会话恢复或清理结束后重新预览: %w", err)
	}
	defer release()
	backup, err := db.Backup("")
	if err != nil {
		return plan, err
	}
	applied, err := applyDormantPrune(db, paths, plan, backup, observe)
	if err != nil {
		return plan, fmt.Errorf("清理未提交（备份 %s）: %w", backup, err)
	}
	return applied, nil
}

func applyDormantPrune(db *metadb.DB, paths metadb.Paths, plan DormantPrunePlan, backup string, observe func() (DormantObservations, error)) (DormantPrunePlan, error) {
	observed, err := observe()
	if err != nil {
		return plan, err
	}
	team, release, err := dormantTeamSessions(paths, true)
	if err != nil {
		return plan, err
	}
	defer release()
	observed.team = team
	checkedDirs := make(map[string]string)
	rechecked, err := dormantPrunePlan(db.DB, db.Path(), plan.Before, observed, func(dir string) string {
		status, checked := checkedDirs[dir]
		if !checked {
			status = pruneDirectoryStatus(dir)
			checkedDirs[dir] = status
		}
		return status
	})
	if err != nil {
		return plan, err
	}
	if plan.Token != rechecked.Token {
		return plan, fmt.Errorf("休眠台账候选已变化，请重新预览")
	}
	snapshot, err := metadb.OpenReadOnly(backup)
	if err != nil {
		return plan, err
	}
	defer snapshot.Close()
	saved := make(map[string][]any, len(plan.Candidates))
	for _, candidate := range plan.Candidates {
		row, err := dormantRecord(snapshot, candidate.ID)
		if err != nil {
			return plan, err
		}
		saved[candidate.ID] = row
	}
	// Recheck the SQLite rows under the writer lock using the completed external probes.
	err = db.Tx(func(tx *sql.Tx) error {
		current, err := dormantPrunePlan(tx, db.Path(), plan.Before, observed, func(dir string) string {
			if status, checked := checkedDirs[dir]; checked {
				return status
			}
			return "directory-unverified"
		})
		if err != nil {
			return err
		}
		if plan.Token != current.Token {
			return fmt.Errorf("休眠台账候选已变化，请重新预览")
		}
		return removeBackedUpDormantRows(tx, saved, current.Candidates)
	})
	if err != nil {
		return plan, err
	}
	plan.Removed, plan.Backup = len(plan.Candidates), backup
	return plan, nil
}

func dormantPrunePlan(db metadb.Queryer, path string, before time.Time, observed DormantObservations, probeDirectory func(string) string) (DormantPrunePlan, error) {
	plan := DormantPrunePlan{
		Database: path, Before: before.UTC(),
		Batches: []DormantBatch{}, Candidates: []DormantPruneCandidate{},
	}
	rows, err := db.Query(`SELECT d.id, COALESCE(NULLIF(d.home_dir,''),d.initial_cwd,''),
		COALESCE(d.died_at,''), COALESCE(d.tmux_epoch,''), COALESCE(d.boot_id,''),
		COALESCE(NULLIF(d.backend,''),'native'), COALESCE(d.host_instance_id,'') <> '' OR COALESCE(d.boot_id,'') <> '',
		COALESCE(d.agent_session_uuid,'') <> '',
		COALESCE(d.parent_id,'') <> '' OR COALESCE(d.restored_from,'') <> ''
		OR EXISTS (SELECT 1 FROM sessions r WHERE r.restored_from=d.id OR r.parent_id=d.id)
		OR EXISTS (SELECT 1 FROM swarm_members m WHERE m.session=d.id)
		OR EXISTS (SELECT 1 FROM plugin_sessions p WHERE p.session=d.id)
		OR EXISTS (SELECT 1 FROM session_lifecycle_operations o WHERE o.resource_id=d.id)
		FROM sessions d WHERE ` + dormantPredicate + `
		ORDER BY 6, 5, 4, d.id`)
	if err != nil {
		return plan, err
	}
	defer rows.Close()
	for rows.Next() {
		var c DormantPruneCandidate
		var backend string
		var hosted, agent, linked bool
		if err := rows.Scan(&c.ID, &c.Dir, &c.DiedAt, &c.Epoch, &c.BootID, &backend, &hosted, &agent, &linked); err != nil {
			return plan, err
		}
		i := len(plan.Batches) - 1
		if i < 0 || plan.Batches[i].Backend != backend || plan.Batches[i].BootID != c.BootID || plan.Batches[i].Epoch != c.Epoch {
			plan.Batches = append(plan.Batches, DormantBatch{Backend: backend, BootID: c.BootID, Epoch: c.Epoch, Counts: map[string]int{}})
			i++
		}
		died, _ := time.Parse(time.RFC3339, c.DiedAt)
		var reason string
		switch {
		case hosted:
			reason = "hosted"
		case observed.Live[c.ID]:
			reason = "live"
		case observed.Managed[c.ID]:
			reason = "managed"
		case observed.team[c.ID]:
			reason = "linked"
		case linked:
			reason = "linked"
		case agent:
			reason = "agent-linked"
		case died.IsZero() || !died.Before(before):
			reason = "outside-cutoff"
		default:
			reason = probeDirectory(c.Dir)
		}
		plan.Batches[i].Counts[reason]++
		if reason == "missing-directory" {
			plan.Candidates = append(plan.Candidates, c)
		}
	}
	if err := rows.Err(); err != nil {
		return plan, err
	}
	// Only the exact reviewed candidate set and scope authorize deletion.
	encoded, err := json.Marshal(plan)
	if err != nil {
		return plan, err
	}
	plan.Token = fmt.Sprintf("%x", sha256.Sum256(encoded))
	return plan, nil
}

// The backup precedes the write transaction, so only delete rows that still match it.
func removeBackedUpDormantRows(tx *sql.Tx, snapshot map[string][]any, candidates []DormantPruneCandidate) error {
	for _, candidate := range candidates {
		current, err := dormantRecord(tx, candidate.ID)
		if err != nil {
			return err
		}
		if !reflect.DeepEqual(current, snapshot[candidate.ID]) {
			return fmt.Errorf("会话 %s 的台账在备份后发生变化，请重新预览", candidate.ID)
		}
		result, err := tx.Exec("DELETE FROM sessions AS d WHERE id=? AND "+dormantPredicate, candidate.ID)
		if err != nil {
			return err
		}
		n, err := result.RowsAffected()
		if err != nil {
			return err
		}
		if n != 1 {
			return fmt.Errorf("会话 %s 的台账已变化，请重新预览", candidate.ID)
		}
	}
	return nil
}

func dormantRecord(db metadb.Queryer, id string) ([]any, error) {
	rows, err := db.Query("SELECT * FROM sessions WHERE id=?", id)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	if !rows.Next() {
		if err := rows.Err(); err != nil {
			return nil, err
		}
		return nil, sql.ErrNoRows
	}
	columns, err := rows.Columns()
	if err != nil {
		return nil, err
	}
	values, targets := make([]any, len(columns)), make([]any, len(columns))
	for i := range values {
		targets[i] = &values[i]
	}
	return values, rows.Scan(targets...)
}

func pruneDirectoryStatus(dir string) string {
	if !filepath.IsAbs(dir) || filepath.Clean(dir) != dir {
		return "directory-unverified"
	}
	if _, err := os.Lstat(dir); err == nil {
		return "directory-present"
	} else if !errors.Is(err, os.ErrNotExist) {
		return "directory-unverified"
	}
	// A missing parent can mean that an entire volume is unavailable.
	if parent, err := os.Stat(filepath.Dir(dir)); err == nil && parent.IsDir() {
		return "missing-directory"
	}
	return "directory-unverified"
}
