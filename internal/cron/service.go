package cron

import (
	"context"
	"crypto/sha256"
	"database/sql"
	"errors"
	"fmt"
	"log"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"github.com/ybz21/Roami/internal/filelock"
	"github.com/ybz21/Roami/internal/id"
	metadb "github.com/ybz21/Roami/internal/storage"
	rtmux "github.com/ybz21/Roami/internal/terminal/tmux"
)

const TickInterval = 15 * time.Second

type Service struct {
	db     *metadb.DB
	runner runner
	now    func() time.Time
	tickMu sync.Mutex
}

func Open(homeDir, dataDir, configPath string) (*Service, error) {
	paths, err := metadb.ResolvePaths(homeDir, dataDir)
	if err != nil {
		return nil, err
	}
	db, err := metadb.Open(paths.Home, metadb.Options{DataDir: paths.Data})
	if err != nil {
		return nil, err
	}
	if err := importLegacy(db, paths.Data, time.Now()); err != nil {
		return nil, err
	}
	if configPath == "" {
		configPath = filepath.Join(paths.Home, "config.yaml")
		if paths.Home == os.Getenv("ROAMI_HOME") && os.Getenv("ROAMI_CONFIG") != "" {
			configPath = os.Getenv("ROAMI_CONFIG")
		}
	}
	rt := rtmux.Runtime{
		HomeDir: paths.Home, DataDir: paths.Data, LogsDir: filepath.Join(paths.Data, "logs"),
		GroupsDir: filepath.Join(paths.Data, "groups"), MetaDir: filepath.Join(paths.Data, "meta"),
		EnvFile: filepath.Join(paths.Data, "env"), Now: time.Now,
	}
	return &Service{db: db, now: time.Now, runner: runner{rt: rt, paths: paths, configPath: configPath}}, nil
}

type WriteMode int

const (
	Upsert WriteMode = iota
	Create
	Update
)

type WriteOptions struct {
	Mode               WriteMode
	Enabled            *bool
	PreserveTimezone   bool
	RequireSameEnabled bool
}

func (s *Service) AddOrUpdate(cfg Config, options WriteOptions) (Job, error) {
	cfg.Name = strings.TrimSpace(cfg.Name)
	cfg.Cron = strings.Join(strings.Fields(cfg.Cron), " ")
	cfg.Timezone = strings.TrimSpace(cfg.Timezone)
	cfg.Artifact = strings.TrimSpace(cfg.Artifact)
	if cfg.Name == "" || strings.ContainsRune(cfg.Name, 0) {
		return Job{}, fmt.Errorf("%w: job name is required", ErrInvalid)
	}
	if cfg.Action == "" {
		cfg.Action = "agent"
	}
	if err := validateAction(cfg); err != nil {
		return Job{}, err
	}
	job := Job{Config: cfg, Enabled: true}
	err := s.db.Tx(func(tx *sql.Tx) error {
		current, err := lookup(tx, cfg.Name)
		switch {
		case err == nil:
			if options.Mode == Create {
				return fmt.Errorf("%w: %s", ErrExists, cfg.Name)
			}
			job.Enabled, job.Runs, job.LastRun = current.Enabled, current.Runs, current.LastRun
			if options.PreserveTimezone {
				job.Timezone = current.Timezone
			}
			if options.RequireSameEnabled && options.Enabled != nil && *options.Enabled != current.Enabled {
				return fmt.Errorf("%w: use enable or disable to change an existing job", ErrInvalid)
			}
		case !errors.Is(err, ErrNotFound) || options.Mode == Update:
			return err
		}
		if options.Enabled != nil {
			job.Enabled = *options.Enabled
		}
		now := s.now()
		if current.NextRun > 0 && current.Cron == job.Cron && current.Timezone == job.Timezone && current.Enabled == job.Enabled {
			job.NextRun = current.NextRun
		} else {
			next, err := nextRun(job, now)
			if err != nil {
				return fmt.Errorf("%w: %v", ErrInvalid, err)
			}
			job.NextRun = next.Unix()
		}
		_, err = insertJob(tx, job, now.Unix(), `ON CONFLICT(name) DO UPDATE SET
			cron=excluded.cron,timezone=excluded.timezone,action=excluded.action,enabled=excluded.enabled,
			provider=excluded.provider,prompt=excluded.prompt,workdir=excluded.workdir,interactive=excluded.interactive,
			command=excluded.command,notify=excluded.notify,artifact=excluded.artifact,next_run=excluded.next_run,updated_at=excluded.updated_at`)
		return err
	})
	job.format()
	return job, err
}

func (s *Service) List() ([]Job, error) { return listJobs(s.db, "") }

func (s *Service) Get(name string) (Job, error) { return lookup(s.db, name) }

func (s *Service) Remove(name string) error {
	result, err := s.db.Exec("DELETE FROM cron_jobs WHERE name=?", name)
	if err != nil {
		return err
	}
	n, err := result.RowsAffected()
	if err == nil && n == 0 {
		return fmt.Errorf("%w: %s", ErrNotFound, name)
	}
	return err
}

func (s *Service) SetEnabled(name string, enabled bool) (Job, error) {
	var job Job
	err := s.db.Tx(func(tx *sql.Tx) error {
		var err error
		job, err = lookup(tx, name)
		if err != nil {
			return err
		}
		now := s.now()
		if enabled && (!job.Enabled || job.NextRun <= now.Unix()) {
			next, err := nextRun(job, now)
			if err != nil {
				return fmt.Errorf("%w: %v", ErrInvalid, err)
			}
			job.NextRun = next.Unix()
		}
		job.Enabled = enabled
		_, err = tx.Exec("UPDATE cron_jobs SET enabled=?,next_run=?,updated_at=? WHERE name=?", enabled, job.NextRun, now.Unix(), name)
		return err
	})
	job.format()
	return job, err
}

func (s *Service) Preview(expr, tz string, count int) (PreviewResult, error) {
	return previewFrom(expr, tz, count, s.now())
}

func (s *Service) Runs(name string, limit int) ([]Run, error) {
	if limit < 1 {
		return nil, fmt.Errorf("%w: history limit must be positive", ErrInvalid)
	}
	if name == "" {
		return listRuns(s.db, "ORDER BY at DESC,id DESC LIMIT ?", limit)
	}
	return listRuns(s.db, "WHERE job_name=? ORDER BY at DESC,id DESC LIMIT ?", name, min(limit, historyLimit))
}

type execution struct {
	job Job
	run Run
}

func reserve(tx *sql.Tx, j Job, now time.Time, trigger string) (execution, error) {
	j.Runs++
	j.LastRun = now.Unix()
	r := Run{Name: j.Name, At: j.LastRun, AtStr: formatTime(j.LastRun, time.Local), Trigger: trigger,
		Action: j.Action, Interactive: j.Interactive, Artifact: artifactPath(j), notify: j.Notify}
	if j.Action == "agent" {
		r.Session = id.New()
	} else {
		r.CommandSHA256 = fmt.Sprintf("%x", sha256.Sum256([]byte(j.Command)))
	}
	if trigger == "schedule" {
		next, err := nextRun(j, now)
		if err == nil {
			j.NextRun = next.Unix()
		} else {
			j.Enabled = false
			r.Error = err.Error()
			r.DoneAt = r.At
			r.Session = ""
		}
	}
	if _, err := tx.Exec("UPDATE cron_jobs SET next_run=?,last_run=?,runs=?,enabled=?,updated_at=? WHERE name=?",
		j.NextRun, j.LastRun, j.Runs, j.Enabled, j.LastRun, j.Name); err != nil {
		return execution{}, err
	}
	var err error
	r.ID, err = insertRun(tx, r)
	if err != nil {
		return execution{}, err
	}
	return execution{job: j, run: r}, trimRuns(tx, j.Name)
}

func (s *Service) RunNow(ctx context.Context, name string) (Run, error) {
	var claim execution
	err := s.db.Tx(func(tx *sql.Tx) error {
		job, err := lookup(tx, name)
		if err != nil {
			return err
		}
		claim, err = reserve(tx, job, s.now(), "manual")
		return err
	})
	if err != nil {
		return Run{}, err
	}
	return s.fire(ctx, claim)
}

// claimDue commits each occurrence before any external action can start.
func (s *Service) claimDue(ctx context.Context, names []string) ([]execution, error) {
	if names != nil && len(names) == 0 {
		return nil, fmt.Errorf("%w: empty tick scope", ErrInvalid)
	}
	seen := make(map[string]bool, len(names))
	for _, name := range names {
		if name == "" || strings.TrimSpace(name) != name || seen[name] {
			return nil, fmt.Errorf("%w: scope names must be nonempty and unique", ErrInvalid)
		}
		seen[name] = true
	}
	dir := filepath.Join(s.runner.paths.Data, "locks")
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return nil, err
	}
	file, err := os.OpenFile(filepath.Join(dir, "cron.lock"), os.O_CREATE|os.O_RDWR, 0o600)
	if err != nil {
		return nil, err
	}
	defer file.Close()
	unlock, err := filelock.LockContext(ctx, file, false)
	if err != nil {
		return nil, err
	}
	defer unlock()
	s.tickMu.Lock()
	defer s.tickMu.Unlock()
	var claims []execution
	err = s.db.Tx(func(tx *sql.Tx) error {
		for _, name := range names {
			if _, err := lookup(tx, name); err != nil {
				return err
			}
		}
		now := s.now()
		jobs, err := listJobs(tx, "WHERE enabled=1 AND next_run>0 AND next_run<=?", now.Unix())
		if err != nil {
			return err
		}
		for _, j := range jobs {
			if names != nil && !seen[j.Name] {
				continue
			}
			claim, err := reserve(tx, j, now, "schedule")
			if err != nil {
				return err
			}
			claims = append(claims, claim)
		}
		return nil
	})
	return claims, err
}

func (s *Service) Tick(ctx context.Context, names []string) ([]string, error) {
	claims, err := s.claimDue(ctx, names)
	if err != nil {
		return nil, err
	}
	fired := []string{}
	for _, claim := range claims {
		run, e := s.fire(ctx, claim)
		err = errors.Join(err, e)
		if run.Error == "" && e == nil {
			fired = append(fired, run.Name)
		}
	}
	return fired, err
}

func (s *Service) fire(ctx context.Context, claim execution) (Run, error) {
	r := claim.run
	if r.DoneAt != 0 {
		return r, nil
	}
	if r.Action == "agent" {
		if err := s.runner.startAgent(ctx, claim.job, r.Session); err == nil {
			r.OK = true
			_, err := s.db.Exec("UPDATE cron_runs SET ok=1 WHERE id=? AND done_at=0", r.ID)
			return r, err
		} else {
			r.Error = err.Error()
			r.Session = ""
		}
	} else {
		out, exit, err := execute(ctx, claim.job, s.runner.rt.EnvPairs(), execTimeout)
		r.Output, r.Exit = out, exit
		r.OK = err == nil && *exit == 0
		if err != nil {
			r.Error = err.Error()
		}
	}
	return s.complete(r)
}

func (s *Service) complete(r Run) (Run, error) {
	r.DoneAt = s.now().Unix()
	r.TookSec = max(0, r.DoneAt-r.At)
	var tail string
	r.ArtifactSize, tail = artifactSummary(r.Artifact)
	return r, s.finish(r, tail)
}

func (s *Service) followAgents(ctx context.Context, workers *sync.WaitGroup, tracking *sync.Map) error {
	runs, err := listRuns(s.db, "WHERE session<>'' AND done_at=0")
	if err != nil {
		return err
	}
	pending := make(map[int64]bool, len(runs))
	for _, run := range runs {
		pending[run.ID] = true
		if _, exists := tracking.Load(run.ID); exists {
			continue
		}
		watchCtx, cancel := context.WithCancel(ctx)
		tracking.Store(run.ID, cancel)
		workers.Add(1)
		go func() {
			defer workers.Done()
			defer tracking.Delete(run.ID)
			defer cancel()
			err := s.runner.followAgent(watchCtx, run, func(code *int) {
				run.Exit = code
				run.OK = code != nil && *code == 0
				if code == nil {
					run.Error = "agent exit code unavailable"
				}
				if _, err := s.complete(run); err != nil {
					log.Printf("cron: complete run %d: %v", run.ID, err)
				}
			})
			if err != nil && watchCtx.Err() == nil {
				log.Printf("cron: observe run %d: %v", run.ID, err)
			}
		}()
	}
	tracking.Range(func(key, value any) bool {
		if !pending[key.(int64)] {
			value.(context.CancelFunc)()
		}
		return true
	})
	return nil
}

func (s *Service) Status() (Status, error) {
	status := Status{Resident: true, TickIntervalSec: int(TickInterval / time.Second)}
	err := s.db.QueryRow(`SELECT COALESCE((SELECT updated_at FROM cron_meta WHERE key=?),0),
		COUNT(*),COALESCE(SUM(enabled),0) FROM cron_jobs`, heartbeatKey).Scan(&status.HeartbeatAt, &status.TotalJobs, &status.EnabledJobs)
	if err != nil {
		return status, err
	}
	age := s.now().Sub(time.Unix(status.HeartbeatAt, 0))
	status.Running = status.HeartbeatAt != 0 && age >= -TickInterval && age <= 3*TickInterval
	j, err := scanJob(s.db.QueryRow("SELECT " + jobColumns + " FROM cron_jobs WHERE enabled=1 AND next_run>0 ORDER BY next_run,name LIMIT 1"))
	if errors.Is(err, sql.ErrNoRows) {
		return status, nil
	}
	status.NextJob, status.NextRunAt, status.NextRun = j.Name, j.NextRunAt, j.NextRun
	return status, err
}

func (s *Service) Serve(ctx context.Context) {
	owner := id.New()
	ticker := time.NewTicker(TickInterval)
	defer ticker.Stop()
	var actions sync.WaitGroup
	var tracking sync.Map
	defer actions.Wait()
	defer func() {
		if _, err := s.db.Exec("DELETE FROM cron_meta WHERE key=? AND value=?", heartbeatKey, owner); err != nil {
			log.Printf("cron: clear heartbeat: %v", err)
		}
	}()
	for ctx.Err() == nil {
		if _, err := s.db.Exec(`INSERT INTO cron_meta VALUES (?,?,?) ON CONFLICT(key)
			DO UPDATE SET value=excluded.value,updated_at=excluded.updated_at`, heartbeatKey, owner, s.now().Unix()); err != nil {
			log.Printf("cron: heartbeat: %v", err)
		}
		// Keep the resident heartbeat and other jobs independent of long commands.
		scanCtx, cancel := context.WithTimeout(ctx, TickInterval)
		claims, err := s.claimDue(scanCtx, nil)
		if err != nil && ctx.Err() == nil {
			log.Printf("cron: claim due jobs: %v", err)
		}
		if err == nil {
			for _, claim := range claims {
				actions.Add(1)
				go func() {
					defer actions.Done()
					if _, err := s.fire(ctx, claim); err != nil {
						log.Printf("cron: finish run %d: %v", claim.run.ID, err)
					}
				}()
			}
		}
		if err := s.followAgents(ctx, &actions, &tracking); err != nil && ctx.Err() == nil {
			log.Printf("cron: reconcile agent exits: %v", err)
		}
		cancel()
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
		}
	}
}
