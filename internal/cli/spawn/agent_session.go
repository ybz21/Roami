package spawn

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"time"

	"github.com/ybz21/Roami/internal/agent"
	"github.com/ybz21/Roami/internal/session/backend"
	"github.com/ybz21/Roami/internal/session/store"
	rtmux "github.com/ybz21/Roami/internal/terminal/tmux"
)

type AgentSession struct {
	ID          string
	Label       string
	Provider    string
	Prompt      string
	Workdir     string
	Interactive bool
	CreatedBy   string
	Source      string
}

func LaunchAgentSession(ctx context.Context, rt rtmux.Runtime, req AgentSession,
	start func(context.Context, sessionbackend.CreateSpec) (sessionbackend.SessionRef, error),
	stop func(string) error, register func() error, preparationWarning func(error)) (sessionbackend.SessionRef, string, error) {
	var ref sessionbackend.SessionRef
	if err := rt.EnsureDirs(); err != nil {
		return ref, "", err
	}
	ac := DefaultAgentConfig(req.Workdir)
	if req.Provider != "" {
		if agent.Get(req.Provider) == nil {
			return ref, "", fmt.Errorf("unknown agent provider: %s", req.Provider)
		}
		ac.Kind = req.Provider
	}
	ac.Interactive = req.Interactive
	ac, err := ac.PrepareInteractive(rt)
	if err != nil {
		if ac.Kind == "mcode" {
			return ref, "", err
		}
		if preparationWarning != nil {
			preparationWarning(err)
		}
	}
	promptFile := filepath.Join(rt.LogsDir, req.ID+".prompt")
	if err := os.WriteFile(promptFile, []byte(req.Prompt), 0o600); err != nil {
		return ref, "", err
	}
	launch := ac.CommandFromPromptFile(promptFile)
	if req.Interactive {
		launch = ac.InteractiveFromPromptFile(promptFile)
	}
	createCtx, cancel := context.WithTimeout(ctx, 6*time.Second)
	defer cancel()
	ref, err = start(createCtx, sessionbackend.CreateSpec{
		SessionID: req.ID, Label: rtmux.SanitizeLabel(req.Label), Dir: req.Workdir,
		Cols: 220, Rows: 50, Exe: "/bin/sh", Args: []string{"-c", launch},
	})
	if err != nil {
		_ = os.Remove(promptFile)
		return ref, "", err
	}
	meta := sessmeta.New(rt.HomeDir)
	meta.DataDir = rt.DataDir
	err = meta.Put(sessmeta.Row{
		Session: req.ID, Label: ref.Label, InitialCwd: req.Workdir, CreatedBy: req.CreatedBy,
		Backend: string(ref.Backend), HostInstanceID: ref.HostInstanceID,
	})
	if err == nil {
		RecordAgentSession(rt, req.ID, ac)
		_ = rt.WriteTaskMeta(req.ID, "agent", req.Source, req.Workdir, req.Label)
		if register != nil {
			err = register()
		}
	}
	if err != nil {
		_ = stop(req.ID)
		_ = meta.OnKill(req.ID)
		_ = os.Remove(promptFile)
		return ref, "", err
	}
	if req.Interactive && ac.Kind == "claude" {
		LaunchNativeAutoconfirm(ref)
	}
	return ref, ac.Kind, nil
}
