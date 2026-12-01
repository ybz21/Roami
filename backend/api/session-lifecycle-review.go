package api

import (
	"context"
	"encoding/json"
	"fmt"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/ybz21/Roami/internal/agent"
	"github.com/ybz21/Roami/internal/agentlifecycle"
	"github.com/ybz21/Roami/internal/id"
	"github.com/ybz21/Roami/internal/memguard"
	"github.com/ybz21/Roami/internal/sessionbackend"
	life "github.com/ybz21/Roami/internal/sessionlifecycle"
	"github.com/ybz21/Roami/internal/sessionreview"
	"github.com/ybz21/Roami/internal/sessionstore"
	"github.com/ybz21/Roami/internal/tmuxruntime"
)

type reviewPlan struct {
	Session string                     `json:"session"`
	Base    string                     `json:"base"`
	Backend sessionbackend.BackendKind `json:"backend,omitempty"`
}

func (a *API) lifecycleReview(ctx context.Context, o life.Operation) (any, error) {
	if o.CancelRequested {
		return nil, nil
	}
	spec := o.Intent.Review
	if spec == nil {
		return nil, a.stopLifecycleReview(ctx, o)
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
	fields := strings.Fields(spec.Command)
	if len(fields) > 0 && fields[0] == runner.Bin() {
		if _, err = agent.ResolveBinary(spec.Agent); err != nil {
			return nil, lifecycleFailure(fmt.Errorf("LIFECYCLE_REVIEW_NOT_READY: %w", err))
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
		plan.Backend = sessionbackend.BackendNative
		o, err = a.lifecycleCheckpoint(o, "review-intent", plan)
		if err != nil {
			return nil, err
		}
	}
	authorSession, err := life.Result[lifecycleSession](o, "session")
	if err != nil {
		return nil, err
	}
	if authorSession.Pane == nil && isNativeIdentity(authorSession.Identity) {
		// A resumed older operation can reuse the author pane from an already bound pair.
		pair, err := sessionreview.Open(rt).Load(o.ResourceID)
		if err == nil && pair.Author.Session == o.ResourceID && pair.Author.Identity == authorSession.Identity &&
			pair.Author.Agent == o.Intent.Launch.Agent {
			authorSession.Pane = &sessionbackend.PaneProcess{
				PaneID: pair.Author.Pane, PID: pair.Author.RootPID, ProcessID: pair.Author.ProcessID,
			}
		}
	}
	author, err := a.reviewEndpoint(ctx, rt, o.ResourceID, authorSession.Identity, o.Intent.Launch.Agent, authorSession.Pane)
	if err != nil {
		return nil, lifecycleFailure(err)
	}
	reviewer, next, err := a.prepareReviewChild(ctx, rt, o, plan, prepared.Path, spec.Agent, author.Identity)
	if err != nil {
		return nil, err
	}
	o = next
	if !o.Has("review-launch-intent") {
		prompt := reviewerPromptForPair(author.Session, o.Intent.Launch.Task)
		command := spec.Command
		if command == runner.Bin() {
			command = strings.Join(append([]string{command}, runner.InteractiveArgs(agent.StartOpts{Permission: "dangerously-skip-permissions"})...), " ")
		} else if flag := agent.Describe(runner).PromptFlag; flag != "" {
			command += " " + flag
		}
		command = reviewAgentCommand(ctx, spec.Agent, command)
		command += " " + shellQuote(prompt)
		o, err = a.lifecycleCheckpoint(o, "review-launch-intent", true)
		if err != nil {
			return nil, err
		}
		if isNativeIdentity(reviewer.Identity) {
			if err = a.submitLifecycleLaunch(ctx, reviewer.Session, reviewer.Pane, o.ID+"-review", true, command); err != nil {
				return nil, lifecycleFailure(fmt.Errorf("LIFECYCLE_REVIEW_NOT_READY: %w", err))
			}
		} else if err = rt.SendShellCommand("="+reviewer.Session+":", command); err != nil {
			return nil, lifecycleFailure(fmt.Errorf("LIFECYCLE_REVIEW_NOT_READY: %w", err))
		}
	}
	wait, stop := context.WithTimeout(ctx, 75*time.Second)
	defer stop()
	ticker := time.NewTicker(500 * time.Millisecond)
	defer ticker.Stop()
	for !a.reviewLaunchReady(ctx, rt, reviewer) {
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
	pair := sessionreview.Pair{Author: author, Reviewer: reviewer, Directory: prepared.Path, Base: plan.Base, Trigger: spec.Trigger}
	if err = sessionreview.Open(rt).Bind(ctx, pair); err != nil {
		return nil, err
	}
	return reviewer, nil
}

func reviewAgentCommand(ctx context.Context, kind, command string) string {
	args := strings.Fields(command)
	if kind != "codex" || len(args) == 0 || slices.Contains(args, "--no-daemon") {
		return command
	}
	binary := strings.Trim(args[0], "'\"")
	if filepath.Base(binary) != "codex" {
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

func (a *API) lifecycleCheckpoint(o life.Operation, key string, value any) (life.Operation, error) {
	encoded, err := json.Marshal(value)
	if err != nil {
		return o, err
	}
	return a.Lifecycle.Mutate(o.ID, o.Revision, func(o *life.Operation) error {
		o.Receipts[key] = encoded
		return nil
	})
}

func (a *API) prepareReviewChild(ctx context.Context, rt runtime.Runtime, o life.Operation, plan reviewPlan, directory, kind, authorIdentity string) (sessionreview.Endpoint, life.Operation, error) {
	if o.Has("review-endpoint-intent") {
		var endpoint sessionreview.Endpoint
		if err := o.Receipt("review-endpoint-intent", &endpoint); err != nil {
			return endpoint, o, err
		}
		if endpoint.Session != plan.Session || endpoint.Agent != kind || !a.boundReviewPaneExists(ctx, rt, endpoint) {
			return endpoint, o, lifecycleFailure(fmt.Errorf("LIFECYCLE_IDENTITY_CHANGED"))
		}
		return endpoint, o, nil
	}
	if a.NativeBackend == nil {
		return sessionreview.Endpoint{}, o, lifecycleFailure(fmt.Errorf("LIFECYCLE_UNAVAILABLE"))
	}
	// Recover a reviewer created by an older build before the endpoint receipt was written.
	if plan.Backend == "" && !isNativeIdentity(authorIdentity) {
		identity, err := rt.SessionIdentity(plan.Session)
		if err != nil {
			return sessionreview.Endpoint{}, o, err
		}
		if identity != "" {
			if err = verifyLifecycleSessionOwner(rt, plan.Session, o.ID); err != nil {
				return sessionreview.Endpoint{}, o, err
			}
			return a.recordReviewChild(ctx, rt, o, plan, directory, kind, identity, "", nil, sessionbackend.BackendTmux)
		}
	}
	return a.prepareNativeReviewChild(ctx, rt, o, plan, directory, kind)
}

func (a *API) prepareNativeReviewChild(ctx context.Context, rt runtime.Runtime, o life.Operation, plan reviewPlan, directory, kind string) (sessionreview.Endpoint, life.Operation, error) {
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
	return a.recordReviewChild(ctx, rt, o, plan, directory, kind, nativeSessionIdentity(ref.HostInstanceID, ref.SessionID), ref.HostInstanceID, pane, ref.Backend)
}

func (a *API) recordReviewChild(ctx context.Context, rt runtime.Runtime, o life.Operation, plan reviewPlan, directory, kind, identity, hostInstanceID string, pane *sessionbackend.PaneProcess, backend sessionbackend.BackendKind) (sessionreview.Endpoint, life.Operation, error) {
	endpoint, err := a.reviewEndpoint(ctx, rt, plan.Session, identity, kind, pane)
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

func verifyLifecycleSessionOwner(rt runtime.Runtime, child, op string) error {
	owner, err := rt.TmuxOutput("show-environment", "-t", "="+child, "ROAMI_LIFECYCLE_OPERATION")
	if err != nil || strings.TrimSpace(owner) != "ROAMI_LIFECYCLE_OPERATION="+op {
		return lifecycleFailure(fmt.Errorf("LIFECYCLE_IDENTITY_CHANGED"))
	}
	return nil
}

func (a *API) boundReviewPaneExists(ctx context.Context, rt runtime.Runtime, endpoint sessionreview.Endpoint) bool {
	if isNativeIdentity(endpoint.Identity) {
		state, ok := a.nativeSession(ctx, endpoint.Session)
		return ok && endpoint.NativeRoot(state) > 1
	}
	identity, err := rt.SessionIdentity(endpoint.Session)
	if err != nil || identity != endpoint.Identity {
		return false
	}
	out, err := rt.TmuxOutput("display-message", "-p", "-t", endpoint.Pane, "#{session_name}\t#{pane_dead}")
	name, dead, ok := strings.Cut(strings.TrimSpace(out), "\t")
	return err == nil && ok && name == endpoint.Session && dead == "0"
}

func (a *API) reviewEndpoint(ctx context.Context, rt runtime.Runtime, name, identity, kind string, initialPane *sessionbackend.PaneProcess) (sessionreview.Endpoint, error) {
	if isNativeIdentity(identity) {
		st, ok := a.nativeSession(ctx, name)
		if !ok || st.Status != sessionbackend.StatusAlive || nativeSessionIdentity(st.HostInstanceID, st.SessionID) != identity {
			return sessionreview.Endpoint{}, lifecycleFailure(fmt.Errorf("LIFECYCLE_IDENTITY_CHANGED"))
		}
		endpoint := sessionreview.Endpoint{Session: name, Identity: identity, Agent: kind, Pane: st.ActivePaneID}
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
	actual, err := rt.SessionIdentity(name)
	if err != nil || actual == "" || actual != identity {
		return sessionreview.Endpoint{}, lifecycleFailure(fmt.Errorf("LIFECYCLE_IDENTITY_CHANGED"))
	}
	out, err := rt.TmuxOutput("list-panes", "-s", "-t", "="+name, "-F", "#{pane_id}")
	pane := strings.TrimSpace(out)
	if err != nil || !strings.HasPrefix(pane, "%") || strings.ContainsAny(pane, "\r\n\t ") {
		return sessionreview.Endpoint{}, lifecycleFailure(fmt.Errorf("LIFECYCLE_REVIEW_NOT_READY"))
	}
	return sessionreview.Endpoint{Session: name, Identity: identity, Pane: pane, Agent: kind}, nil
}

func (a *API) reviewPaneReady(ctx context.Context, rt runtime.Runtime, endpoint sessionreview.Endpoint) bool {
	if isNativeIdentity(endpoint.Identity) {
		st, ok := a.nativeSession(ctx, endpoint.Session)
		if !ok || st.Status != sessionbackend.StatusAlive || nativeSessionIdentity(st.HostInstanceID, st.SessionID) != endpoint.Identity {
			return false
		}
		root := endpoint.NativeRoot(st)
		if root <= 1 {
			return false
		}
		kind, _ := registeredAgentInTree(root, procChildren(), func(pid int) []string {
			if procStopped(pid) {
				return nil
			}
			return processArgv(pid)
		})
		if kind != endpoint.Agent {
			return false
		}
		screen := a.captureReviewPane(ctx, endpoint)
		return strings.TrimSpace(screen) != "" && !screenBusy(screen) && !sessionWaiting(screen)
	}
	out, err := rt.TmuxOutput("display-message", "-p", "-t", endpoint.Pane, "#{session_name}\t#{pane_pid}\t#{pane_in_mode}\t#{pane_dead}")
	fields := strings.Split(strings.TrimSpace(out), "\t")
	if err != nil || len(fields) != 4 || fields[0] != endpoint.Session || fields[2] != "0" || fields[3] != "0" {
		return false
	}
	pid, _ := strconv.Atoi(fields[1])
	if pid <= 1 {
		return false
	}
	kind, _ := registeredAgentInTree(pid, procChildren(), func(pid int) []string {
		if procStopped(pid) {
			return nil
		}
		return processArgv(pid)
	})
	if kind != endpoint.Agent {
		return false
	}
	screen, err := rt.TmuxOutput("capture-pane", "-p", "-t", endpoint.Pane)
	return err == nil && strings.TrimSpace(screen) != "" && !screenBusy(screen) && !sessionWaiting(screen)
}

func (a *API) captureReviewPane(ctx context.Context, endpoint sessionreview.Endpoint) string {
	ctx, cancel := context.WithTimeout(ctx, 3*time.Second)
	defer cancel()
	result, _ := a.NativeBackend.Capture(ctx, sessionbackend.Target{SessionID: endpoint.Session, PaneID: endpoint.Pane}, sessionbackend.CaptureOpts{Lines: 120})
	return result.Text
}

const reviewReadyLine = "ROAMI_REVIEW_READY"

func (a *API) reviewLaunchReady(ctx context.Context, rt runtime.Runtime, reviewer sessionreview.Endpoint) bool {
	if !a.reviewPaneReady(ctx, rt, reviewer) {
		return false
	}
	var out string
	if isNativeIdentity(reviewer.Identity) {
		out = a.captureReviewPane(ctx, reviewer)
	} else {
		var err error
		out, err = rt.TmuxOutput("capture-pane", "-p", "-t", reviewer.Pane)
		if err != nil {
			return false
		}
	}
	for _, line := range strings.Split(out, "\n") {
		if strings.TrimSpace(strings.TrimLeft(waitClean(line), "●•◆")) == reviewReadyLine {
			return true
		}
	}
	return false
}

func (a *API) stopLifecycleReview(ctx context.Context, o life.Operation) error {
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
	nativeSt, nativeExists := a.nativeSession(ctx, plan.Session)
	if plan.Backend == sessionbackend.BackendNative || (hasReviewer && isNativeIdentity(reviewer.Identity)) || nativeExists {
		if a.NativeBackend == nil {
			return lifecycleFailure(fmt.Errorf("LIFECYCLE_UNAVAILABLE"))
		}
		if hasReviewer {
			return a.lifecycleStopNative(ctx, plan.Session, reviewer.Identity)
		}
		if !nativeExists {
			return nil
		}
		meta := sessmeta.New(rt.HomeDir)
		meta.DataDir = rt.DataDir
		row, ok := meta.Get(plan.Session)
		if !ok || row.Parent != o.ResourceID || row.CreatedBy != "review" || row.HostInstanceID != nativeSt.HostInstanceID {
			return lifecycleFailure(fmt.Errorf("LIFECYCLE_RESULT_UNKNOWN"))
		}
		return a.lifecycleStopNative(ctx, plan.Session, nativeSessionIdentity(nativeSt.HostInstanceID, nativeSt.SessionID))
	}
	identity, err := rt.SessionIdentity(plan.Session)
	if err != nil {
		return err
	}
	var proof memguard.PaneStopProof
	if o.Has("review-stop-intent") {
		if err = o.Receipt("review-stop-intent", &proof); err != nil {
			return err
		}
	}
	if identity != "" {
		if err = verifyLifecycleSessionOwner(rt, plan.Session, o.ID); err != nil {
			return err
		}
		if hasReviewer && identity != reviewer.Identity {
			return lifecycleFailure(fmt.Errorf("LIFECYCLE_IDENTITY_CHANGED"))
		}
		if o.Has("review-launch-intent") && len(proof.Scopes) == 0 {
			proof, err = memguard.CapturePaneStopProof(rt.PanePIDs(plan.Session))
			if err != nil {
				return lifecycleFailure(fmt.Errorf("LIFECYCLE_STOP_UNCONFIRMED: %w", err))
			}
			if _, err = a.lifecycleCheckpoint(o, "review-stop-intent", proof); err != nil {
				return err
			}
		}
	} else if o.Has("review-launch-intent") && len(proof.Scopes) == 0 {
		return lifecycleFailure(fmt.Errorf("LIFECYCLE_STOP_UNCONFIRMED"))
	}
	if len(proof.Scopes) != 0 {
		if err = memguard.StopPaneScopes(ctx, proof); err != nil {
			return lifecycleFailure(fmt.Errorf("LIFECYCLE_STOP_UNCONFIRMED: %w", err))
		}
	}
	current, err := rt.SessionIdentity(plan.Session)
	if err != nil {
		return err
	}
	if current != "" {
		if current != identity {
			return lifecycleFailure(fmt.Errorf("LIFECYCLE_IDENTITY_CHANGED"))
		}
		if err = rt.Tmux("kill-session", "-t", "="+plan.Session); err != nil {
			return err
		}
	}
	meta := sessmeta.New(rt.HomeDir)
	meta.DataDir = rt.DataDir
	return meta.OnKill(plan.Session)
}

func reviewerPromptForPair(author, task string) string {
	return fmt.Sprintf("# Peer review\n\nYou are the reviewer. Start by replying with %s on a line of its own. Wait for a [review.request] from the paired author before using tools or inspecting files. Read the immutable patch at Read-only patch, use the requested snapshot as the review scope and the original task as background, and leave the workspace unchanged. Send one verdict with concrete evidence. Substitute the exact round and full revision from the request. Use one of:\n\nroami session send %s '[review.changes_requested] rN rev=REVISION File:line, issue, evidence and suggested fix'\nroami session send %s '[review.approved] rN rev=REVISION What was checked and the result'\n\nAfter submitting, wait for the next request. Approval covers one snapshot. Future versions will use the same pair. A batch allows up to %d rounds.\n\n# Original task for reference\n\n%s", reviewReadyLine, author, author, sessionreview.MaxRounds, task)
}

func authorReviewAppendix(reviewer string, trigger string) string {
	first := "When your first verifiable version is ready, send it for review before closing your session."
	if trigger == "idle" {
		first = "The host submits the first version when you are idle and there are workspace changes. Keep your session open to receive the findings."
	}
	return fmt.Sprintf("\n\n# Peer review\n\nYour reviewer is the review session %s. %s After changes are requested, address or explain the findings, verify the new version and submit it again. The host records the exact workspace snapshot and sends the request.\n\nroami session send %s '[review.request] Summarize the changes and verification for this version'\n\nKeep the author session open. After the first request, the host also submits new, stable versions when you are idle. Approval covers one snapshot. A batch allows up to %d rounds. Preserve unresolved findings at the round limit.", reviewer, first, reviewer, sessionreview.MaxRounds)
}
