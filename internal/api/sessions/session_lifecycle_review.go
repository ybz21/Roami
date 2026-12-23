package sessions

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"
	"time"

	"github.com/ybz21/Roami/internal/agent"
	"github.com/ybz21/Roami/internal/id"
	"github.com/ybz21/Roami/internal/modelgateway"
	runtime "github.com/ybz21/Roami/internal/runtime"
	sessionbackend "github.com/ybz21/Roami/internal/session/backend"
	life "github.com/ybz21/Roami/internal/session/lifecycle"
	sessionreview "github.com/ybz21/Roami/internal/session/review"
	sessmeta "github.com/ybz21/Roami/internal/session/store"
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
	author := sessionreview.Endpoint{Session: o.ResourceID, Agent: o.Intent.Launch.Agent}

	var reviewer sessionreview.Endpoint
	var next life.Operation
	if apiReviewer {
		reviewer, next, err = a.prepareAPIReviewChild(ctx, rt, o, plan, prepared, author.Session, spec.Agent)
	} else {
		reviewer, next, err = a.prepareNativeReviewChild(ctx, rt, o, plan, prepared.Path, spec.Agent)
	}
	if err != nil {
		return nil, err
	}
	o = next
	if !apiReviewer && !o.Has("review-launch-intent") {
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
		if err = a.submitLifecycleLaunch(ctx, reviewer.Session, "", o.ID+"-review", command); err != nil {
			return nil, lifecycleFailure(fmt.Errorf("LIFECYCLE_REVIEW_NOT_READY: %w", err))
		}
	}
	pair := sessionreview.Pair{Author: author, Reviewer: reviewer, Directory: prepared.Path, Base: plan.Base}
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
	endpoint := sessionreview.Endpoint{Session: plan.Session, Agent: agentKind}
	o, err = a.lifecycleCheckpoint(o, "review-endpoint-intent", endpoint)
	return endpoint, o, err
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

func (a *Handler) prepareNativeReviewChild(ctx context.Context, rt runtime.Runtime, o life.Operation, plan reviewPlan, directory, kind string) (sessionreview.Endpoint, life.Operation, error) {
	if o.Has("review-endpoint-intent") {
		var endpoint sessionreview.Endpoint
		if err := o.Receipt("review-endpoint-intent", &endpoint); err != nil {
			return endpoint, o, err
		}
		return endpoint, o, nil
	}
	if a.NativeBackend == nil {
		return sessionreview.Endpoint{}, o, lifecycleFailure(fmt.Errorf("LIFECYCLE_UNAVAILABLE"))
	}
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
	repo, err := a.WT.ResolveRepo(ctx, directory)
	if err != nil {
		return sessionreview.Endpoint{}, o, err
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
		Backend:        string(ref.Backend),
		HostInstanceID: ref.HostInstanceID,
	}); err != nil {
		return sessionreview.Endpoint{}, o, err
	}
	if err = meta.SetAgentKind(plan.Session, kind); err != nil {
		return sessionreview.Endpoint{}, o, err
	}
	if err = meta.SetHome(plan.Session, directory, repo.Root); err != nil {
		return sessionreview.Endpoint{}, o, err
	}
	if projectID != "" {
		_ = meta.SetProject(plan.Session, projectID)
	}
	a.WT.BindSessionHome(plan.Session, directory)
	endpoint := sessionreview.Endpoint{Session: plan.Session, Agent: kind}
	o, err = a.lifecycleCheckpoint(o, "review-endpoint-intent", endpoint)
	return endpoint, o, err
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
	identity, err := a.resolveSessionIdentity(ctx, plan.Session)
	if err != nil || identity == "" {
		return err
	}
	return a.lifecycleStopNative(ctx, plan.Session, identity)
}

func reviewerPromptForPair(author, task string) string {
	return fmt.Sprintf("# Peer review\n\nYou are the reviewer for author session %s. Wait for a [review.request] message; do not call sleep or wait tools.\n\nWhen a [review.request] arrives, inspect the read-only patch against the original task, leave the workspace unchanged, and reply with one verdict:\n\nroami session send %s '[review.approved] <brief verification summary>'\nroami session send %s '[review.changes_requested] <file:line, issue, and suggested fix>'\n\n# Original task for reference\n\n%s", author, author, author, task)
}

func authorReviewAppendix(reviewer string) string {
	return fmt.Sprintf("\n\n# Peer review\n\nYour reviewer is session %s. The host automatically sends new changes for review when you are idle. You can also trigger a review anytime with:\n\nroami session send %s '[review.request] <brief summary of changes>'\n\nWhen [review.changes_requested] arrives, address or explain the findings and keep your session open for the next round.", reviewer, reviewer)
}
