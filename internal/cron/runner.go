package cron

import (
	"context"
	"errors"
	"fmt"
	"io"
	"log"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"time"

	"github.com/ybz21/Roami/internal/cli/spawn"
	"github.com/ybz21/Roami/internal/procctl"
	"github.com/ybz21/Roami/internal/session/backend"
	"github.com/ybz21/Roami/internal/session/ipc"
	"github.com/ybz21/Roami/internal/session/store"
	metadb "github.com/ybz21/Roami/internal/storage"
	rtmux "github.com/ybz21/Roami/internal/terminal/tmux"
)

const (
	execTimeout   = 10 * time.Minute
	outputLimit   = 4000
	artifactLimit = 700
)

type runner struct {
	rt         rtmux.Runtime
	paths      metadb.Paths
	configPath string
}

func (r runner) manager() *sessionipc.Manager {
	self, _ := os.Executable()
	return sessionipc.NewManager(r.paths.Data, sessionipc.ResolveTerminalBinary(self), r.configPath)
}

func (r runner) startAgent(ctx context.Context, j Job, session string) error {
	manager := r.manager()
	defer manager.Close()
	var host *sessionbackend.Router
	_, _, err := spawn.LaunchAgentSession(ctx, r.rt, spawn.AgentSession{
		ID: session, Label: fmt.Sprintf("cron-%s-%d", j.Name, j.Runs),
		Provider: j.Provider, Prompt: j.Prompt, Workdir: expandHome(j.Workdir),
		Interactive: j.Interactive, CreatedBy: "cron", Source: "cron",
	}, func(ctx context.Context, spec sessionbackend.CreateSpec) (sessionbackend.SessionRef, error) {
		var err error
		host, err = manager.Router(ctx)
		if err != nil {
			return sessionbackend.SessionRef{}, err
		}
		spec.Env = []string{
			"ROAMI_HOME=" + r.paths.Home, "ROAMI_DATA=" + r.paths.Data,
			"ROAMI_DATABASE_DIR=" + r.paths.Database, "ROAMI_BACKUP_DIR=" + r.paths.Backup,
			"ROAMI_CONFIG=" + r.configPath,
		}
		return r.rt.CreateNativeSession(ctx, host, spec)
	}, func(session string) error {
		stopCtx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		return host.Close(stopCtx, session)
	}, nil, func(err error) {
		log.Printf("cron: prepare agent: %v", err)
	})
	return err
}

func (r runner) followAgent(ctx context.Context, run Run, finish func(*int)) error {
	manager := r.manager()
	defer manager.Close()
	probe, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	host, err := manager.ExistingRouter(probe)
	if errors.Is(err, sessionipc.ErrNoActiveHost) {
		return nil
	}
	if err != nil {
		return err
	}
	state, err := host.Observe(probe, run.Session)
	if errors.Is(err, sessionbackend.ErrSessionNotFound) {
		meta := sessmeta.New(r.paths.Home)
		meta.DataDir = r.paths.Data
		if row, ok := meta.Get(run.Session); ok && row.Status == "dead" {
			finish(nil)
		}
		return nil
	}
	if err != nil {
		return err
	}
	if state.Status == sessionbackend.StatusExited {
		finish(state.ExitCode)
		return nil
	}
	if state.Status != sessionbackend.StatusAlive || state.ActivePaneID == "" {
		return nil
	}
	cancel()
	stream, err := host.Attach(ctx, sessionbackend.Target{SessionID: run.Session, PaneID: state.ActivePaneID},
		sessionbackend.AttachOpts{ReadOnly: true, ExitOnly: true})
	if err != nil {
		return err
	}
	defer stream.Close()
	for {
		select {
		case <-ctx.Done():
			return nil
		case event, ok := <-stream.Events():
			if !ok {
				return nil
			}
			if event.Kind != sessionbackend.EventExited {
				continue
			}
			// A pane can exit while an interactive session still has other panes.
			check, stop := context.WithTimeout(ctx, 3*time.Second)
			state, err := host.Observe(check, run.Session)
			stop()
			if err == nil && state.Status == sessionbackend.StatusExited {
				finish(state.ExitCode)
			}
			return err
		}
	}
}

func execute(ctx context.Context, job Job, env []string, timeout time.Duration) (string, *int, error) {
	ctx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()
	cmd := exec.CommandContext(ctx, "sh", "-lc", job.Command)
	cmd.Dir = expandHome(job.Workdir)
	cmd.Env = append(os.Environ(), env...)
	var output tailBuffer
	cmd.Stdout, cmd.Stderr = &output, &output
	procctl.SetDetached(cmd)
	cmd.Cancel = func() error {
		procctl.SignalGroup(cmd.Process.Pid, true)
		return nil
	}
	cmd.WaitDelay = time.Second
	err := cmd.Run()
	if ctx.Err() != nil {
		return output.String(), nil, ctx.Err()
	}
	var exitErr *exec.ExitError
	if errors.As(err, &exitErr) {
		code := exitErr.ExitCode()
		return output.String(), &code, nil
	}
	if err != nil {
		return output.String(), nil, err
	}
	code := 0
	return output.String(), &code, nil
}

type tailBuffer struct {
	data      []byte
	truncated bool
}

func (b *tailBuffer) Write(p []byte) (int, error) {
	if len(b.data)+len(p) > outputLimit {
		b.truncated = true
		if len(p) >= outputLimit {
			b.data = append(b.data[:0], p[len(p)-outputLimit:]...)
			return len(p), nil
		}
		drop := len(b.data) + len(p) - outputLimit
		b.data = append(b.data[:0], b.data[drop:]...)
	}
	b.data = append(b.data, p...)
	return len(p), nil
}

func (b *tailBuffer) String() string {
	tail := strings.ToValidUTF8(string(b.data), "�")
	if b.truncated {
		return "…" + tail
	}
	return tail
}

func expandHome(path string) string {
	if path == "~" || strings.HasPrefix(path, "~/") {
		if home, err := os.UserHomeDir(); err == nil {
			return filepath.Join(home, strings.TrimPrefix(path, "~"))
		}
	}
	return path
}

func artifactPath(job Job) string {
	if job.Artifact == "" {
		return ""
	}
	path := expandHome(job.Artifact)
	if !filepath.IsAbs(path) {
		path = filepath.Join(expandHome(job.Workdir), path)
	}
	if abs, err := filepath.Abs(path); err == nil {
		return abs
	}
	return path
}

func artifactSummary(path string) (int64, string) {
	if path == "" {
		return 0, ""
	}
	info, err := os.Stat(path)
	if err != nil || !info.Mode().IsRegular() {
		return -1, ""
	}
	file, err := os.Open(path)
	if err != nil {
		return info.Size(), ""
	}
	defer file.Close()
	offset := max(0, info.Size()-artifactLimit)
	out, _ := io.ReadAll(io.NewSectionReader(file, offset, artifactLimit))
	return info.Size(), strings.TrimSpace(strings.ToValidUTF8(string(out), "�"))
}

func notificationBody(run Run, tail string) string {
	var parts []string
	if run.Error != "" {
		parts = append(parts, run.Error)
	}
	if run.Artifact != "" {
		artifact := run.Artifact
		if run.ArtifactSize >= 0 {
			artifact = fmt.Sprintf("%s (%d B)", artifact, run.ArtifactSize)
		}
		parts = append(parts, artifact)
	}
	if tail != "" {
		parts = append(parts, tail)
	} else if run.Output != "" {
		parts = append(parts, run.Output[max(0, len(run.Output)-artifactLimit):])
	}
	return strings.ToValidUTF8(strings.Join(parts, "\n"), "�")
}
