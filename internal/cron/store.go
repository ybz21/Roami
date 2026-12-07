package cron

import (
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"log"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"github.com/ybz21/Roami/internal/api/inbox"
	metadb "github.com/ybz21/Roami/internal/storage"
)

const (
	jobColumns   = "name,cron,timezone,action,enabled,provider,prompt,workdir,interactive,command,notify,artifact,next_run,last_run,runs"
	runColumns   = "job_name,at,trigger,action,ok,error,session,interactive,exit_code,output,done_at,took_sec,artifact,artifact_size,command_sha256,notify"
	historyLimit = 50
	importKey    = "legacy_roam_cron_imported"
	heartbeatKey = "scheduler_heartbeat"
)

type scanner interface {
	Scan(...any) error
}

func scanJob(row scanner) (Job, error) {
	var j Job
	err := row.Scan(&j.Name, &j.Cron, &j.Timezone, &j.Action, &j.Enabled, &j.Provider,
		&j.Prompt, &j.Workdir, &j.Interactive, &j.Command, &j.Notify, &j.Artifact, &j.NextRun, &j.LastRun, &j.Runs)
	j.format()
	return j, err
}

func lookup(q interface{ QueryRow(string, ...any) *sql.Row }, name string) (Job, error) {
	j, err := scanJob(q.QueryRow("SELECT "+jobColumns+" FROM cron_jobs WHERE name=?", name))
	if errors.Is(err, sql.ErrNoRows) {
		return j, fmt.Errorf("%w: %s", ErrNotFound, name)
	}
	return j, err
}

func listJobs(q metadb.Queryer, where string, args ...any) ([]Job, error) {
	rows, err := q.Query("SELECT "+jobColumns+" FROM cron_jobs "+where+" ORDER BY next_run,name", args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	jobs := []Job{}
	for rows.Next() {
		j, err := scanJob(rows)
		if err != nil {
			return nil, err
		}
		jobs = append(jobs, j)
	}
	return jobs, rows.Err()
}

func insertJob(tx *sql.Tx, j Job, at int64, conflict string) (sql.Result, error) {
	return tx.Exec("INSERT INTO cron_jobs ("+jobColumns+",created_at,updated_at) VALUES (?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?) "+conflict,
		j.Name, j.Cron, j.Timezone, j.Action, j.Enabled, j.Provider, j.Prompt, j.Workdir, j.Interactive,
		j.Command, j.Notify, j.Artifact, j.NextRun, j.LastRun, j.Runs, at, at)
}

func scanRun(row scanner) (Run, error) {
	var r Run
	err := row.Scan(&r.ID, &r.Name, &r.At, &r.Trigger, &r.Action, &r.OK, &r.Error, &r.Session,
		&r.Interactive, &r.Exit, &r.Output, &r.DoneAt, &r.TookSec, &r.Artifact, &r.ArtifactSize, &r.CommandSHA256, &r.notify)
	r.AtStr = formatTime(r.At, time.Local)
	return r, err
}

func listRuns(q metadb.Queryer, suffix string, args ...any) ([]Run, error) {
	rows, err := q.Query("SELECT id,"+runColumns+" FROM cron_runs "+suffix, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	runs := []Run{}
	for rows.Next() {
		r, err := scanRun(rows)
		if err != nil {
			return nil, err
		}
		runs = append(runs, r)
	}
	return runs, rows.Err()
}

func insertRun(tx *sql.Tx, r Run) (int64, error) {
	result, err := tx.Exec("INSERT INTO cron_runs ("+runColumns+") VALUES (?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?)",
		r.Name, r.At, r.Trigger, r.Action, r.OK, r.Error, r.Session, r.Interactive, r.Exit,
		r.Output, r.DoneAt, r.TookSec, r.Artifact, r.ArtifactSize, r.CommandSHA256, r.notify)
	if err != nil {
		return 0, err
	}
	return result.LastInsertId()
}

func trimRuns(tx *sql.Tx, name string) error {
	_, err := tx.Exec(`DELETE FROM cron_runs WHERE id IN (
		SELECT id FROM cron_runs WHERE job_name=? ORDER BY at DESC,id DESC LIMIT -1 OFFSET ?
	)`, name, historyLimit)
	return err
}

func (s *Service) finish(r Run, artifactTail string) error {
	return s.db.Tx(func(tx *sql.Tx) error {
		subject := r.Session
		result, err := tx.Exec(`UPDATE cron_runs SET ok=?,error=?,exit_code=?,output=?,done_at=?,took_sec=?,artifact=?,artifact_size=?,session=?
			WHERE id=? AND done_at=0`, r.OK, r.Error, r.Exit, r.Output, r.DoneAt, r.TookSec, r.Artifact, r.ArtifactSize, subject, r.ID)
		if err != nil {
			return err
		}
		if n, err := result.RowsAffected(); err != nil || n == 0 {
			return err
		}
		if r.notify || r.Action == "exec" && !r.OK {
			typ, severity := "cron.done", "info"
			if !r.OK {
				typ, severity = "cron.error", "error"
			}
			_, err = inbox.Publish(tx, typ, severity, subject, r.Name, notificationBody(r, artifactTail), time.Unix(r.DoneAt, 0))
		}
		return err
	})
}

func importLegacy(db *metadb.DB, dataDir string, now time.Time) error {
	var marker string
	err := db.QueryRow("SELECT value FROM cron_meta WHERE key=?", importKey).Scan(&marker)
	if !errors.Is(err, sql.ErrNoRows) {
		return err
	}
	path := filepath.Join(dataDir, "plugins", "storage", "roam.cron", "kv.json")
	raw, err := os.ReadFile(path)
	if os.IsNotExist(err) {
		return nil
	}
	if err != nil {
		return err
	}
	if err = importSnapshot(db, raw, now); err != nil {
		return fmt.Errorf("import %s: %w", path, err)
	}
	return nil
}

func importSnapshot(db *metadb.DB, raw []byte, now time.Time) error {
	var kv map[string]json.RawMessage
	if err := json.Unmarshal(raw, &kv); err != nil {
		return err
	}
	var jobs []Job
	if err := decodeLegacyValue(kv["jobs"], &jobs); err != nil {
		return fmt.Errorf("legacy jobs: %w", err)
	}
	runs, err := decodeLegacyRuns(kv["runs"])
	if err != nil {
		log.Printf("cron: skipping corrupt legacy run history: %v", err)
	}
	return db.Tx(func(tx *sql.Tx) error {
		result, err := tx.Exec("INSERT OR IGNORE INTO cron_meta VALUES (?,?,?)", importKey, "1", now.Unix())
		if err != nil {
			return err
		}
		if n, err := result.RowsAffected(); err != nil || n == 0 {
			return err
		}
		imported := make(map[string]Job, len(jobs))
		for _, j := range jobs {
			if j.Timezone == "Local" {
				j.Timezone = ""
			}
			res, err := insertJob(tx, j, now.Unix(), "ON CONFLICT(name) DO NOTHING")
			if err != nil {
				return err
			}
			n, err := res.RowsAffected()
			if err != nil {
				return err
			}
			if n != 0 {
				imported[j.Name] = j
			}
		}
		// The legacy array is newest first, including runs from the same second.
		slices.Reverse(runs)
		for _, r := range runs {
			j, ok := imported[r.Name]
			if !ok {
				continue
			}
			r.notify = j.Notify
			if r.DoneAt == 0 && (r.Action == "exec" || r.Session == "") {
				r.DoneAt = r.At
			}
			if r.DoneAt != 0 {
				r.TookSec = max(0, r.DoneAt-r.At)
			} else {
				r.Artifact = artifactPath(j)
			}
			if _, err := insertRun(tx, r); err != nil {
				return err
			}
		}
		for name := range imported {
			if err := trimRuns(tx, name); err != nil {
				return err
			}
		}
		return nil
	})
}

func decodeLegacyValue(raw json.RawMessage, target any) error {
	if len(raw) == 0 {
		return nil
	}
	var value string
	if err := json.Unmarshal(raw, &value); err != nil {
		return err
	}
	if strings.TrimSpace(value) == "" {
		return nil
	}
	return json.Unmarshal([]byte(value), target)
}

func decodeLegacyRuns(raw json.RawMessage) ([]Run, error) {
	var runs []Run
	if err := decodeLegacyValue(raw, &runs); err != nil {
		return nil, err
	}
	for i, run := range runs {
		if run.Action != "agent" && run.Action != "exec" || run.Trigger != "schedule" && run.Trigger != "manual" {
			return nil, fmt.Errorf("invalid action or trigger in run %d", i+1)
		}
	}
	return runs, nil
}
