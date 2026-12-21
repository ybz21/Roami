package sessions

import (
	"context"
	"encoding/json"
	"fmt"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"github.com/ybz21/Roami/internal/agent"
	"github.com/ybz21/Roami/internal/api/conversations"

	agentlifecycle "github.com/ybz21/Roami/internal/agent/lifecycle"
	"github.com/ybz21/Roami/internal/id"
	"github.com/ybz21/Roami/internal/modelgateway"

	sessionbackend "github.com/ybz21/Roami/internal/session/backend"

	life "github.com/ybz21/Roami/internal/session/lifecycle"

	sessionreview "github.com/ybz21/Roami/internal/session/review"

	sessmeta "github.com/ybz21/Roami/internal/session/store"

	runtime "github.com/ybz21/Roami/internal/runtime"
)

type reviewPlan struct {
	Session string                     `json:"session"`
	Base    string                     `json:"base"`
	Backend sessionbackend.BackendKind `json:"backend,omitempty"`
}

func (a *Handler) lifecycleReview(ctx context.Context, o life.Operation) (any, error) {
	if o.CancelRequested {
		return nil, nil
	}
	spec := o.Intent.Review
	if spec == nil {
		return nil, a.stopLifecycleReview(ctx, o)
	}
	if !agent.IsAPI(spec.Agent) {
		if err := validateScopedCommand(spec.Agent, spec.Command); err != nil {
			return nil, lifecycleFailure(err)
		}
	}
	prepared, err := life.Result[lifecycleWorkspace](o, "workspace")
	if err != nil {
		return nil, err
	}
	rt := lifecycleRuntime(ctx)
	runner := agent.Get(spec.Agent)
	if runner == nil || !agent.Describe(runner).Interactive {
		return nil, lifecycleFailure(fmt.Errorf("LIFECYCLE_REVIEW_INVALID"))
	}
	apiReviewer := agent.IsAPI(spec.Agent)
	if !apiReviewer {
		if spec.Agent == "mcode" {
			binary, _, err := agent.MCodeInvocation(spec.Command)
			if err != nil {
				return nil, lifecycleFailure(err)
			}
			if binary == runner.Bin() {
				if _, err = agent.ResolveBinary(spec.Agent); err != nil {
					return nil, lifecycleFailure(fmt.Errorf("LIFECYCLE_REVIEW_NOT_READY: %w", err))
				}
			}
		} else {
			fields := strings.Fields(spec.Command)
			if len(fields) > 0 && fields[0] == runner.Bin() {
				if _, err = agent.ResolveBinary(spec.Agent); err != nil {
					return nil, lifecycleFailure(fmt.Errorf("LIFECYCLE_REVIEW_NOT_READY: %w", err))
				}
			}
		}
	}
	plan := reviewPlan{}
	if o.Has("review-intent") {
		if err = o.Receipt("review-intent", &plan); err != nil {
			return nil, err
		}
	} else {
		plan.Base, err = sessionreview.Baseline(ctx, prepared.Path)
		if err != nil {
			return nil, lifecycleFailure(fmt.Errorf("LIFECYCLE_REVIEW_REPOSITORY: %w", err))
		}
		plan.Session = id.NewAt(time.Now())
		if apiReviewer {
			plan.Backend = sessionbackend.BackendAgentAPI
		} else {
			plan.Backend = sessionbackend.BackendNative
		}
		o, err = a.lifecycleCheckpoint(o, "review-intent", plan)
		if err != nil {
			return nil, err
		}
	}
	authorSession, err := life.Result[lifecycleSession](o, "session")
	if err != nil {
		return nil, err
	}
	var author sessionreview.Endpoint
	if isAPIAgentCreate(o.Intent) {
		author = sessionreview.Endpoint{
			Session:    o.ResourceID,
			Identity:   authorSession.Identity,
			Agent:      o.Intent.Launch.Agent,
			VerifyPane: false,
		}
	} else {
		if authorSession.Pane == nil && conversations.IsNativeIdentity(authorSession.Identity) {
			// A resumed older operation can reuse the author pane from an already bound pair.
			pair, err := sessionreview.Open(rt).Load(o.ResourceID)
			if err == nil && pair.Author.Session == o.ResourceID && pair.Author.Identity == authorSession.Identity &&
				pair.Author.Agent == o.Intent.Launch.Agent {
				authorSession.Pane = &sessionbackend.PaneProcess{
					PaneID: pair.Author.Pane, PID: pair.Author.RootPID, ProcessID: pair.Author.ProcessID,
				}
			}
		}
		author, err = a.reviewEndpoint(ctx, o.ResourceID, authorSession.Identity, o.Intent.Launch.Agent, authorSession.Pane)
		if err != nil {
			return nil, lifecycleFailure(err)
		}
	}
	var reviewer sessionreview.Endpoint
	var next life.Operation
	if apiReviewer {
		reviewer, next, err = a.prepareAPIReviewChild(ctx, rt, o, plan, prepared, author.Session, spec.Agent)
	} else {
		reviewer, next, err = a.prepareReviewChild(ctx, rt, o, plan, prepared.Path, spec.Agent)
	}
	if err != nil {
		return nil, err
	}
	o = next
	if !apiReviewer {
		if !o.Has("review-launch-intent") {
			prompt := reviewerPromptForPair(author.Session, o.Intent.Launch.Task)
			modelgateway.TriggerPreLaunchInject(ctx, rt.HomeDir, rt.DataDir, spec.Agent)
			command := spec.Command
			if spec.Agent == "mcode" {
				command, err = buildMCodeInteractiveCommand(ctx, rt, prepared.Path, spec.Command, prompt)
				if err != nil {
					return nil, lifecycleFailure(fmt.Errorf("LIFECYCLE_REVIEW_NOT_READY: %w", err))
				}
			} else {
				if command == runner.Bin() {
					command = strings.Join(append([]string{command}, runner.InteractiveArgs(agent.StartOpts{Permission: "dangerously-skip-permissions"})...), " ")
				}
				command = reviewerAgentCommand(ctx, spec.Agent, command)
				if spec.Command != runner.Bin() {
					if flag := agent.Describe(runner).PromptFlag; flag != "" {
						command += " " + flag
					}
				}
				command += " " + shellQuote(prompt)
			}
			o, err = a.lifecycleCheckpoint(o, "review-launch-intent", true)
			if err != nil {
				return nil, err
			}
			if err = a.submitLifecycleLaunch(ctx, reviewer.Session, reviewer.Pane, o.ID+"-review", command); err != nil {
				return nil, lifecycleFailure(fmt.Errorf("LIFECYCLE_REVIEW_NOT_READY: %w", err))
			}
		}
		wait, stop := context.WithTimeout(ctx, 75*time.Second)
		defer stop()
		ticker := time.NewTicker(500 * time.Millisecond)
		defer ticker.Stop()
		for !a.reviewLaunchReady(ctx, reviewer) {
			current, err := a.Lifecycle.Get(o.ID)
			if err != nil || current.CancelRequested {
				return nil, err
			}
			select {
			case <-wait.Done():
				return nil, lifecycleFailure(fmt.Errorf("LIFECYCLE_REVIEW_NOT_READY"))
			case <-ticker.C:
			}
		}
	}
	pair := sessionreview.Pair{Author: author, Reviewer: reviewer, Directory: prepared.Path, Base: plan.Base, Trigger: spec.Trigger}
	if err = sessionreview.Open(rt).Bind(ctx, pair); err != nil {
		return nil, err
	}
	return reviewer, nil
}

func (a *Handler) prepareAPIReviewChild(ctx context.Context, rt runtime.Runtime, o life.Operation, plan reviewPlan, prepared lifecycleWorkspace, authorSession, agentKind string) (sessionreview.Endpoint, life.Operation, error) {
	if o.Has("review-endpoint-intent") {
		var endpoint sessionreview.Endpoint
		if err := o.Receipt("review-endpoint-intent", &endpoint); err != nil {
			return endpoint, o, err
		}
		identity, err := a.observeSessionIdentity(ctx, endpoint.Session, false)
		if err != nil || identity == "" || identity != endpoint.Identity {
			return endpoint, o, lifecycleFailure(fmt.Errorf("LIFECYCLE_IDENTITY_CHANGED"))
		}
		return endpoint, o, nil
	}
	task := ""
	if o.Intent.Launch != nil {
		task = o.Intent.Launch.Task
	}
	ref, err := a.createAPISession(ctx, sessionbackend.CreateSpec{
		SessionID:   plan.Session,
		OperationID: "lifecycle:" + o.ID + ":review",
		Label:       "review",
		Dir:         prepared.Path,
		Task:        reviewerPromptForPair(authorSession, task),
		Env:         []string{"ROAMI_SESSION=" + plan.Session},
	})
	if err != nil {
		return sessionreview.Endpoint{}, o, nativeAgentFailure(err)
	}
	if err := a.recordAPISessionLedger(ctx, rt, plan.Session, "review", o.ResourceID, "review", prepared.Path, o.Intent.ProjectID, agentKind, ref.AgentSessionUUID); err != nil {
		return sessionreview.Endpoint{}, o, err
	}
	endpoint := sessionreview.Endpoint{
		Session:    plan.Session,
		Identity:   ref.ProcessID,
		Agent:      agentKind,
		VerifyPane: false,
	}
	o, err = a.lifecycleCheckpoint(o, "review-endpoint-intent", endpoint)
	return endpoint, o, err
}

func reviewCodexBinary(kind, command string) (string, []string, bool) {
	args := strings.Fields(command)
	if kind != "codex" || len(args) == 0 {
		return "", nil, false
	}
	binary := strings.Trim(args[0], "'\"")
	if filepath.Base(binary) != "codex" {
		return "", nil, false
	}
	return binary, args, true
}

func codexHasFeatureOverride(args []string, feature string) bool {
	for i := 0; i < len(args); i++ {
		arg := args[i]
		if (arg == "--disable" || arg == "--enable") && i+1 < len(args) && args[i+1] == feature {
			return true
		}
		if arg == "--disable="+feature || arg == "--enable="+feature {
			return true
		}
		if (arg == "-c" || arg == "--config") && i+1 < len(args) {
			if strings.HasPrefix(strings.Trim(args[i+1], "'\""), "features."+feature+"=") {
				return true
			}
		}
		if strings.HasPrefix(arg, "--config=features."+feature+"=") || strings.HasPrefix(arg, "-c=features."+feature+"=") {
			return true
		}
	}
	return false
}

func reviewAgentCommand(ctx context.Context, kind, command string) string {
	binary, args, ok := reviewCodexBinary(kind, command)
	if !ok || slices.Contains(args, "--no-daemon") {
		return command
	}
	// The review CLI must run under its pane; Codex's shared daemon uses the daemon's session context.
	probe, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	if agentlifecycle.CodexSupportsLocalLaunch(probe, binary) {
		return command + " --no-daemon"
	}
	return command
}

func reviewerAgentCommand(ctx context.Context, kind, command string) string {
	command = reviewAgentCommand(ctx, kind, command)
	binary, args, ok := reviewCodexBinary(kind, command)
	if !ok || codexHasFeatureOverride(args, "sleep_tool") {
		return command
	}
	// A reviewer that calls clock.sleep stays busy and blocks both readiness and idle-gated review deliveries.
	probe, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	if agentlifecycle.CodexSupportsFeature(probe, binary, "sleep_tool") {
		return command + " --disable sleep_tool"
	}
	return command
}

func (a *Handler) lifecycleCheckpoint(o life.Operation, key string, value any) (life.Operation, error) {
	encoded, err := json.Marshal(value)
	if err != nil {
		return o, err
	}
	return a.Lifecycle.Mutate(o.ID, o.Revision, func(o *life.Operation) error {
		o.Receipts[key] = encoded
		return nil
	})
}

func (a *Handler) prepareReviewChild(ctx context.Context, rt runtime.Runtime, o life.Operation, plan reviewPlan, directory, kind string) (sessionreview.Endpoint, life.Operation, error) {
	if o.Has("review-endpoint-intent") {
		var endpoint sessionreview.Endpoint
		if err := o.Receipt("review-endpoint-intent", &endpoint); err != nil {
			return endpoint, o, err
		}
		if endpoint.Session != plan.Session || endpoint.Agent != kind || !a.boundReviewPaneExists(ctx, endpoint) {
			return endpoint, o, lifecycleFailure(fmt.Errorf("LIFECYCLE_IDENTITY_CHANGED"))
		}
		return endpoint, o, nil
	}
	if a.NativeBackend == nil {
		return sessionreview.Endpoint{}, o, lifecycleFailure(fmt.Errorf("LIFECYCLE_UNAVAILABLE"))
	}

	return a.prepareNativeReviewChild(ctx, rt, o, plan, directory, kind)
}

func (a *Handler) prepareNativeReviewChild(ctx context.Context, rt runtime.Runtime, o life.Operation, plan reviewPlan, directory, kind string) (sessionreview.Endpoint, life.Operation, error) {
	ref, err := rt.CreateNativeSession(ctx, a.NativeBackend, sessionbackend.CreateSpec{
		SessionID:   plan.Session,
		OperationID: o.ID + ":review",
		Label:       "review",
		Dir:         directory,
		LoginShell:  true,
	})
	if err != nil {
		return sessionreview.Endpoint{}, o, lifecycleFailure(err)
	}
	if ref.Backend != sessionbackend.BackendNative || ref.SessionID != plan.Session || ref.HostInstanceID == "" {
		return sessionreview.Endpoint{}, o, lifecycleFailure(fmt.Errorf("LIFECYCLE_IDENTITY_CHANGED"))
	}
	pane := &sessionbackend.PaneProcess{PaneID: ref.PaneID, PID: ref.PID, ProcessID: ref.ProcessID}
	return a.recordReviewChild(ctx, rt, o, plan, directory, kind, conversations.NativeIdentity(ref.HostInstanceID, ref.SessionID), ref.HostInstanceID, pane, ref.Backend)
}

func (a *Handler) recordReviewChild(ctx context.Context, rt runtime.Runtime, o life.Operation, plan reviewPlan, directory, kind, identity, hostInstanceID string, pane *sessionbackend.PaneProcess, backend sessionbackend.BackendKind) (sessionreview.Endpoint, life.Operation, error) {
	endpoint, err := a.reviewEndpoint(ctx, plan.Session, identity, kind, pane)
	if err != nil {
		return endpoint, o, err
	}
	repo, err := a.WT.ResolveRepo(ctx, directory)
	if err != nil {
		return endpoint, o, err
	}
	projectID := a.resolveSessionProjectID(o.Intent.ProjectID, directory, repo.Root)
	meta := sessmeta.New(rt.HomeDir)
	meta.DataDir = rt.DataDir
	if err = meta.Put(sessmeta.Row{
		Session:        plan.Session,
		Label:          "review",
		Parent:         o.ResourceID,
		CreatedBy:      "review",
		InitialCwd:     directory,
		ProjectID:      projectID,
		Backend:        string(backend),
		HostInstanceID: hostInstanceID,
	}); err != nil {
		return endpoint, o, err
	}
	if err = meta.SetAgentKind(plan.Session, kind); err != nil {
		return endpoint, o, err
	}
	if err = meta.SetHome(plan.Session, directory, repo.Root); err != nil {
		return endpoint, o, err
	}
	if projectID != "" {
		_ = meta.SetProject(plan.Session, projectID)
	}
	a.WT.BindSessionHome(plan.Session, directory)
	o, err = a.lifecycleCheckpoint(o, "review-endpoint-intent", endpoint)
	return endpoint, o, err
}

func (a *Handler) boundReviewPaneExists(ctx context.Context, endpoint sessionreview.Endpoint) bool {
	if !conversations.IsNativeIdentity(endpoint.Identity) {
		return false
	}
	state, ok := a.NativeSession(ctx, endpoint.Session)
	return ok && endpoint.NativeRoot(state) > 1
}

func (a *Handler) reviewEndpoint(ctx context.Context, name, identity, kind string, initialPane *sessionbackend.PaneProcess) (sessionreview.Endpoint, error) {
	if !conversations.IsNativeIdentity(identity) {
		return sessionreview.Endpoint{}, lifecycleFailure(fmt.Errorf("LIFECYCLE_IDENTITY_CHANGED"))
	}
	st, ok := a.NativeSession(ctx, name)
	if !ok || st.Status != sessionbackend.StatusAlive || conversations.NativeIdentity(st.HostInstanceID, st.SessionID) != identity {
		return sessionreview.Endpoint{}, lifecycleFailure(fmt.Errorf("LIFECYCLE_IDENTITY_CHANGED"))
	}
	endpoint := sessionreview.Endpoint{Session: name, Identity: identity, Agent: kind, Pane: st.ActivePaneID, VerifyPane: true}
	if initialPane != nil && initialPane.PaneID != "" {
		endpoint.Pane, endpoint.RootPID, endpoint.ProcessID = initialPane.PaneID, initialPane.PID, initialPane.ProcessID
	} else {
		// An older one-pane receipt is unambiguous even without a recorded binding.
		for _, window := range st.Windows {
			for _, paneID := range window.Layout.PaneIDs() {
				if paneID != endpoint.Pane {
					return sessionreview.Endpoint{}, lifecycleFailure(fmt.Errorf("LIFECYCLE_REVIEW_NOT_READY"))
				}
			}
		}
	}
	if root, live := st.ProcessForPane(endpoint.Pane); live {
		endpoint.RootPID, endpoint.ProcessID = root.PID, root.ProcessID
	}
	if endpoint.NativeRoot(st) <= 1 {
		return sessionreview.Endpoint{}, lifecycleFailure(fmt.Errorf("LIFECYCLE_REVIEW_NOT_READY"))
	}
	return endpoint, nil
}

func (a *Handler) reviewPaneReady(ctx context.Context, endpoint sessionreview.Endpoint) bool {
	_, ok := a.readyReviewPaneScreen(ctx, endpoint)
	return ok
}

func (a *Handler) readyReviewPaneScreen(ctx context.Context, endpoint sessionreview.Endpoint) (string, bool) {
	st, ok := a.NativeSession(ctx, endpoint.Session)
	if !ok || st.Status != sessionbackend.StatusAlive || conversations.NativeIdentity(st.HostInstanceID, st.SessionID) != endpoint.Identity {
		return "", false
	}
	root := endpoint.NativeRoot(st)
	if root <= 1 {
		return "", false
	}
	kind, _ := conversations.FindRunningAgent(root)
	if kind != endpoint.Agent {
		return "", false
	}
	screen := a.captureReviewPane(ctx, endpoint)
	if strings.TrimSpace(screen) == "" || screenBusy(screen) || SessionWaiting(screen) {
		return "", false
	}
	return screen, true
}

func (a *Handler) captureReviewPane(ctx context.Context, endpoint sessionreview.Endpoint) string {
	ctx, cancel := context.WithTimeout(ctx, 3*time.Second)
	defer cancel()
	result, _ := a.NativeBackend.Capture(ctx, sessionbackend.Target{SessionID: endpoint.Session, PaneID: endpoint.Pane}, sessionbackend.CaptureOpts{Lines: 120})
	return result.Text
}

const reviewReadyLine = "ROAMI_REVIEW_READY"

func (a *Handler) reviewLaunchReady(ctx context.Context, reviewer sessionreview.Endpoint) bool {
	out, ok := a.readyReviewPaneScreen(ctx, reviewer)
	if !ok {
		return false
	}
	for _, line := range strings.Split(out, "\n") {
		if strings.TrimSpace(strings.TrimLeft(waitClean(line), "●•◆")) == reviewReadyLine {
			return true
		}
	}
	return false
}

func (a *Handler) stopLifecycleReview(ctx context.Context, o life.Operation) error {
	if !o.Has("review-intent") {
		return nil
	}
	var plan reviewPlan
	if err := o.Receipt("review-intent", &plan); err != nil {
		return err
	}
	rt := lifecycleRuntime(ctx)
	if err := sessionreview.Open(rt).Interrupt(ctx, o.ResourceID, "creation_cancelled"); err != nil {
		return err
	}
	release, err := a.Lifecycle.Acquire(ctx, "resource:"+plan.Session, false)
	if err != nil {
		return err
	}
	defer release()
	var reviewer sessionreview.Endpoint
	hasReviewer := o.Has("review-endpoint-intent")
	if hasReviewer {
		if err = o.Receipt("review-endpoint-intent", &reviewer); err != nil {
			return err
		}
	}
	if hasReviewer {
		if reviewer.Session != plan.Session {
			return lifecycleFailure(fmt.Errorf("LIFECYCLE_STOP_UNCONFIRMED"))
		}
		if !conversations.IsNativeIdentity(reviewer.Identity) && !isAPIBackendIdentity(reviewer.Identity) {
			return lifecycleFailure(fmt.Errorf("LIFECYCLE_STOP_UNCONFIRMED"))
		}
		return a.lifecycleStopNative(ctx, plan.Session, reviewer.Identity)
	}
	if plan.Backend != sessionbackend.BackendNative && plan.Backend != sessionbackend.BackendAgentAPI {
		return lifecycleFailure(fmt.Errorf("LIFECYCLE_STOP_UNCONFIRMED"))
	}
	identity, err := a.resolveSessionIdentity(ctx, plan.Session)
	if err != nil || identity == "" {
		return err
	}
	state, ok := a.NativeSession(ctx, plan.Session)
	meta := sessmeta.New(rt.HomeDir)
	meta.DataDir = rt.DataDir
	row, found := meta.Get(plan.Session)
	if !ok || !found || row.Parent != o.ResourceID || row.CreatedBy != "review" ||
		row.HostInstanceID != state.HostInstanceID || identity != sessionStateIdentity(state) {
		return lifecycleFailure(fmt.Errorf("LIFECYCLE_RESULT_UNKNOWN"))
	}
	return a.lifecycleStopNative(ctx, plan.Session, identity)
}

func reviewerPromptForPair(author, task string) string {
	return fmt.Sprintf("# Peer review\n\nYou are the reviewer. For this initial turn, reply with %s on a line of its own and end your turn immediately. Do not call any tools (including sleep or wait tools) or inspect files until a [review.request] arrives as a new message while your session is idle.\n\nWhen a [review.request] arrives, read the immutable patch at Read-only patch, use the requested snapshot as the review scope and the original task as background, and leave the workspace unchanged. Send one verdict with concrete evidence. Substitute the exact round and full revision from the request. Use one of:\n\nroami session send %s '[review.changes_requested] rN rev=REVISION File:line, issue, evidence and suggested fix'\nroami session send %s '[review.approved] rN rev=REVISION What was checked and the result'\n\nAfter submitting a verdict, end your turn immediately without calling sleep or wait tools; the host delivers the next request only while your session is idle. Approval covers one snapshot. Future versions will use the same pair. A batch allows up to %d rounds.\n\n# Original task for reference\n\n%s", reviewReadyLine, author, author, sessionreview.MaxRounds, task)
}

func authorReviewAppendix(reviewer string, trigger string) string {
	first := "When your first verifiable version is ready, send it for review before closing your session."
	if trigger == "idle" {
		first = "The host submits the first version when you are idle and there are workspace changes. Keep your session open to receive the findings."
	}
	return fmt.Sprintf("\n\n# Peer review\n\nYour reviewer is the review session %s. %s After changes are requested, address or explain the findings, verify the new version and submit it again. The host records the exact workspace snapshot and sends the request.\n\nroami session send %s '[review.request] Summarize the changes and verification for this version'\n\nAfter sending a review request, end your turn without calling sleep or wait tools so the host can deliver the verdict while your session is idle. Keep the author session open. After the first request, the host also submits new, stable versions when you are idle. Approval covers one snapshot. A batch allows up to %d rounds. Preserve unresolved findings at the round limit.", reviewer, first, reviewer, sessionreview.MaxRounds)
}
