package sessions

import (
	"context"
	"errors"
	"fmt"
	"strings"

	"github.com/ybz21/Roami/internal/agent"
	agentapi "github.com/ybz21/Roami/internal/api/agent"
	"github.com/ybz21/Roami/internal/api/conversations"
	runtime "github.com/ybz21/Roami/internal/runtime"
	sessionbackend "github.com/ybz21/Roami/internal/session/backend"
	backendagentapi "github.com/ybz21/Roami/internal/session/backend/agentapi"
	driverapi "github.com/ybz21/Roami/internal/session/driver/api"
	life "github.com/ybz21/Roami/internal/session/lifecycle"
	sessionreview "github.com/ybz21/Roami/internal/session/review"
	sessmeta "github.com/ybz21/Roami/internal/session/store"
)

func isAPIAgentCreate(intent life.Intent) bool {
	return intent.Launch != nil && agent.IsAPI(intent.Launch.Agent)
}

func isAPIBackendIdentity(identity string) bool {
	return strings.HasPrefix(identity, backendagentapi.IdentityPrefix)
}

func sessionStateIdentity(st sessionbackend.SessionState) string {
	if st.Backend == sessionbackend.BackendAgentAPI && st.ProcessID != "" {
		return st.ProcessID
	}
	return conversations.NativeIdentity(st.HostInstanceID, st.SessionID)
}

func sessionSummaryIdentity(s sessionbackend.SessionSummary) string {
	if s.Backend == sessionbackend.BackendAgentAPI && s.AgentSessionUUID != "" {
		return backendagentapi.Identity(s.AgentSessionUUID)
	}
	return conversations.NativeIdentity(s.HostInstanceID, s.ID)
}

func nativeAgentFailure(err error) error {
	var apiErr *driverapi.RuntimeAPIError
	if errors.As(err, &apiErr) {
		code := apiErr.Code
		if code == "" {
			if apiErr.Status >= 500 {
				code = "AGENT_RUNTIME_UNAVAILABLE"
			} else {
				code = "LIFECYCLE_STEP_FAILED"
			}
		}
		return &life.Failure{Code: code, Err: apiErr}
	}
	return &life.Failure{Code: "AGENT_RUNTIME_UNAVAILABLE", Err: err}
}

func buildNativeStartupPrompt(o life.Operation, prepared lifecycleWorkspace) (string, error) {
	launch := o.Intent.Launch
	if launch == nil || strings.TrimSpace(launch.Preamble) == "" {
		return "", nil
	}
	guide, err := agentapi.ReadCapabilities()
	if err != nil {
		return "", err
	}
	executionGuide, err := agentapi.ReadSessionExecutionGuide()
	if err != nil {
		return "", err
	}
	guide = strings.TrimSpace(executionGuide + "\n\n" + strings.TrimSpace(guide))
	fileBase := launch.FileBase
	if !(fileBase == "/api/file" || (strings.HasPrefix(fileBase, "/n/") && strings.HasSuffix(fileBase, "/api/file") && !strings.ContainsAny(fileBase, "\r\n?#"))) {
		fileBase = "/api/file"
	}
	guide = strings.NewReplacer(
		"{{FILE_BASE}}", fileBase,
		"{{FILE_RAW_BASE}}", fileBase+"/raw",
		"{{FILE_SERVE_BASE}}", fileBase+"/serve",
	).Replace(guide)
	branch := prepared.Branch
	if branch == "" {
		branch = "HEAD"
	}
	base := prepared.Base
	if base == "" {
		base = "HEAD"
	}
	preamble := strings.NewReplacer(
		"{{PATH}}", prepared.Path,
		"{{BASE}}", base,
		"{{BRANCH}}", branch,
		"{{SESSION}}", o.ResourceID,
	).Replace(launch.Preamble)
	setup := strings.TrimSpace(launch.SetupHeading + "\n\n" + preamble)
	if guide != "" {
		setup += "\n\n" + guide
	}
	return launch.TaskHeading + "\n\n{{TASK}}\n\n" + setup, nil
}

func (a *Handler) createAPISession(ctx context.Context, spec sessionbackend.CreateSpec) (sessionbackend.SessionRef, error) {
	if router, ok := a.NativeBackend.(*sessionbackend.Router); ok {
		return router.CreateWithBackend(ctx, string(sessionbackend.BackendAgentAPI), spec)
	}
	rt := lifecycleRuntime(ctx)
	return backendagentapi.New(rt.HomeDir, rt.DataDir).Create(ctx, spec)
}

func (a *Handler) recordAPISessionLedger(ctx context.Context, rt runtime.Runtime, sessionID, label, parent, createdBy, dir, explicitProjectID, agentKind, agentUUID string) error {
	repoRoot := ""
	if dir != "" {
		if repo, err := a.WT.ResolveRepo(ctx, dir); err == nil {
			repoRoot = repo.Root
		}
	}
	projectID := a.resolveSessionProjectID(explicitProjectID, dir, repoRoot)
	meta := sessmeta.New(rt.HomeDir)
	meta.DataDir = rt.DataDir
	if err := meta.Put(sessmeta.Row{
		Session:    sessionID,
		Label:      label,
		Parent:     parent,
		CreatedBy:  createdBy,
		InitialCwd: dir,
		ProjectID:  projectID,
		Backend:    string(sessionbackend.BackendAgentAPI),
	}); err != nil {
		return err
	}
	if err := meta.SetAgentKind(sessionID, agentKind); err != nil {
		return err
	}
	if agentUUID != "" {
		if err := meta.SetAgentSession(sessionID, agentUUID); err != nil {
			return err
		}
	}
	if dir != "" {
		if err := meta.SetHome(sessionID, dir, repoRoot); err != nil {
			return err
		}
		a.WT.BindSessionHome(sessionID, dir)
	}
	if projectID != "" {
		_ = meta.SetProject(sessionID, projectID)
	}
	return nil
}

func (a *Handler) lifecyclePrepareAPISession(ctx context.Context, o life.Operation, rt runtime.Runtime, prepared lifecycleWorkspace) (lifecycleSession, error) {
	if !o.Has("session-intent") {
		var err error
		o, err = a.lifecycleCheckpoint(o, "session-intent", sessionbackend.BackendAgentAPI)
		if err != nil {
			return lifecycleSession{}, err
		}
	}
	if err := a.recordAPISessionLedger(ctx, rt, o.ResourceID, o.Intent.Name, o.Intent.Parent, "lifecycle", prepared.Path, o.Intent.ProjectID, o.Intent.Launch.Agent, ""); err != nil {
		return lifecycleSession{}, err
	}
	return lifecycleSession{Identity: backendagentapi.IdentityPrefix + "pending:" + o.ID}, nil
}

func (a *Handler) lifecycleLaunchAPIAgent(ctx context.Context, o life.Operation, rt runtime.Runtime, prepared lifecycleWorkspace) (any, error) {
	startupPrompt, err := buildNativeStartupPrompt(o, prepared)
	if err != nil {
		return nil, lifecycleFailure(err)
	}
	if o.Intent.Review != nil {
		reviewer, err := life.Result[sessionreview.Endpoint](o, "review")
		if err != nil || reviewer.Session == "" {
			return nil, lifecycleFailure(fmt.Errorf("LIFECYCLE_REVIEW_NOT_READY"))
		}
		if identity, err := a.resolveSessionIdentity(ctx, reviewer.Session); err != nil || identity == "" || identity != reviewer.Identity {
			return nil, lifecycleFailure(fmt.Errorf("LIFECYCLE_REVIEW_NOT_READY"))
		}
		appendix := authorReviewAppendix(reviewer.Session, o.Intent.Review.Trigger)
		if startupPrompt != "" {
			startupPrompt += appendix
		} else {
			startupPrompt = "{{TASK}}" + appendix
		}
	}
	if !o.Has("launch-intent") {
		o, err = a.lifecycleCheckpoint(o, "launch-intent", true)
		if err != nil {
			return nil, err
		}
	}
	task := o.Intent.Task
	if o.Intent.Launch != nil && o.Intent.Launch.Task != "" {
		task = o.Intent.Launch.Task
	}
	// CreateSession is idempotent via RequestKey ("lifecycle:" + o.ID), so retrying after a transient failure is safe.
	ref, err := a.createAPISession(ctx, sessionbackend.CreateSpec{
		SessionID:     o.ResourceID,
		OperationID:   "lifecycle:" + o.ID,
		Label:         o.Intent.Name,
		Dir:           prepared.Path,
		Task:          task,
		StartupPrompt: startupPrompt,
		Env:           []string{"ROAMI_SESSION=" + o.ResourceID},
	})
	if err != nil {
		return nil, nativeAgentFailure(err)
	}
	meta := sessmeta.New(rt.HomeDir)
	meta.DataDir = rt.DataDir
	if err := meta.SetAgentSession(o.ResourceID, ref.AgentSessionUUID); err != nil {
		return nil, err
	}
	if o.Intent.Review != nil {
		_ = sessionreview.Open(rt).Change(ctx, o.ResourceID, func(p *sessionreview.Pair) (bool, error) {
			if p.Author.Identity == ref.ProcessID {
				return false, nil
			}
			p.Author.Identity = ref.ProcessID
			return true, nil
		})
	}
	return lifecycleLaunchResult{HandedOff: true, AgentUUID: ref.AgentSessionUUID, TaskID: ref.TaskID}, nil
}
