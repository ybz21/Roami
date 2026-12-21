package sessions

import (
	"bufio"
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/gin-gonic/gin"
	"github.com/ybz21/Roami/internal/api/conversations"
	"github.com/ybz21/Roami/internal/api/internal/apitest"
	"github.com/ybz21/Roami/internal/gitcontext"
	"github.com/ybz21/Roami/internal/id"

	sessionbackend "github.com/ybz21/Roami/internal/session/backend"

	sessionipc "github.com/ybz21/Roami/internal/session/ipc"

	life "github.com/ybz21/Roami/internal/session/lifecycle"

	sessionreview "github.com/ybz21/Roami/internal/session/review"

	sessmeta "github.com/ybz21/Roami/internal/session/store"

	runtime "github.com/ybz21/Roami/internal/runtime"
)

func TestReviewCodexLaunchKeepsToolsInPane(t *testing.T) {
	binary := filepath.Join(t.TempDir(), "codex")
	if err := os.WriteFile(binary, []byte("#!/bin/sh\nprintf '%s\\n' --no-daemon\n"), 0700); err != nil {
		t.Fatal(err)
	}
	command := shellQuote(binary) + " -m fixture"
	local := reviewAgentCommand(context.Background(), "codex", command)
	if local != command+" --no-daemon" || reviewAgentCommand(context.Background(), "codex", local) != local {
		t.Fatalf("expected a single local-launch flag: %q", local)
	}
	if err := os.WriteFile(binary, []byte("#!/bin/sh\nprintf '%s\\n' 'older codex'\n"), 0700); err != nil {
		t.Fatal(err)
	}
	if got := reviewAgentCommand(context.Background(), "codex", command); got != command {
		t.Fatalf("changed unsupported launch: %q", got)
	}
}

func TestReviewerCodexLaunchDisablesSleepTool(t *testing.T) {
	binary := filepath.Join(t.TempDir(), "codex")
	script := "#!/bin/sh\nif [ \"$1\" = \"--help\" ]; then\n  printf '%s\\n' --no-daemon\n  exit 0\nfi\nif [ \"$1\" = \"features\" ] && [ \"$2\" = \"list\" ]; then\n  printf '%s\\n' 'sleep_tool stable true'\n  exit 0\nfi\nexit 1\n"
	if err := os.WriteFile(binary, []byte(script), 0700); err != nil {
		t.Fatal(err)
	}
	command := shellQuote(binary) + " -m fixture"
	got := reviewerAgentCommand(context.Background(), "codex", command)
	want := command + " --no-daemon --disable sleep_tool"
	if got != want {
		t.Fatalf("reviewer command: got %q want %q", got, want)
	}
	if again := reviewerAgentCommand(context.Background(), "codex", got); again != want {
		t.Fatalf("reviewer command not idempotent: got %q want %q", again, want)
	}
	withNoDaemon := command + " --no-daemon"
	if got := reviewerAgentCommand(context.Background(), "codex", withNoDaemon); got != want {
		t.Fatalf("existing --no-daemon should still disable sleep_tool: got %q want %q", got, want)
	}
	for _, explicit := range []string{
		command + " --no-daemon --enable sleep_tool",
		command + " --no-daemon --disable=sleep_tool",
		command + " --no-daemon -c features.sleep_tool=false",
	} {
		if got := reviewerAgentCommand(context.Background(), "codex", explicit); got != explicit {
			t.Fatalf("explicit sleep_tool override was modified: got %q want %q", got, explicit)
		}
	}
	if got := reviewerAgentCommand(context.Background(), "claude", command); got != command {
		t.Fatalf("non-codex reviewer was modified: %q", got)
	}
	if err := os.WriteFile(binary, []byte("#!/bin/sh\nif [ \"$1\" = \"--help\" ]; then printf '%s\\n' --no-daemon; fi\n"), 0700); err != nil {
		t.Fatal(err)
	}
	if got := reviewerAgentCommand(context.Background(), "codex", command); got != command+" --no-daemon" {
		t.Fatalf("older codex without sleep_tool should only get --no-daemon: %q", got)
	}
}

func TestReviewerPromptRequiresImmediateIdleTurn(t *testing.T) {
	prompt := reviewerPromptForPair("2026-1217-1605-gqyo", "Check peer review")
	for _, want := range []string{
		reviewReadyLine,
		"end your turn immediately",
		"sleep or wait tools",
		"while your session is idle",
	} {
		if !strings.Contains(prompt, want) {
			t.Fatalf("reviewer prompt missing %q:\n%s", want, prompt)
		}
	}
}

func TestSessionReviewHarness(t *testing.T) {
	mode := os.Getenv("ROAMI_REVIEW_FIXTURE_MODE")
	if mode == "" {
		return
	}
	args := os.Args
	for args[0] != "--" {
		args = args[1:]
	}
	args = args[1:]
	file := args[0]
	if err := os.WriteFile(file+".prompt", []byte(args[1]), 0600); err != nil {
		t.Fatal(err)
	}
	fmt.Println(reviewReadyLine)
	go func() {
		input := bufio.NewScanner(os.Stdin)
		incoming, err := os.Create(file + ".received")
		if err != nil {
			return
		}
		defer incoming.Close()
		for input.Scan() {
			_, _ = fmt.Fprintln(incoming, input.Text())
		}
	}()
	tick := time.NewTicker(5 * time.Millisecond)
	defer tick.Stop()
	for range tick.C {
		contents, err := os.ReadFile(file + ".send")
		if err != nil {
			continue
		}
		var send []string
		if json.Unmarshal(contents, &send) != nil {
			continue
		}
		_ = os.Remove(file + ".send")
		cmd := exec.Command(os.Getenv("ROAMI_REVIEW_FIXTURE_BIN"), append([]string{"session", "send"}, send...)...)
		out, err := cmd.CombinedOutput()
		result := "sent"
		if err != nil {
			result = strings.TrimSpace(string(out))
		}
		_ = os.WriteFile(file+".result.tmp", []byte(result), 0600)
		_ = os.Rename(file+".result.tmp", file+".result")
	}
}

func TestSessionReviewIsolatedE2E(t *testing.T) {
	t.Parallel()
	if os.Getenv("ROAMI_REVIEW_TEST_CHILD") != "1" {
		root := apitest.RepoRoot()
		instance := t.TempDir()
		launcher := filepath.Join(root, "scripts/dev/isolated-roami.sh")
		t.Cleanup(func() {
			if out, err := exec.Command(launcher, instance, "--stop").CombinedOutput(); err != nil {
				t.Errorf("stop isolated fixture: %v %s", err, out)
			}
		})
		ctx, cancel := context.WithTimeout(context.Background(), 90*time.Second)
		defer cancel()
		cmd := exec.CommandContext(ctx, launcher, instance, "env", "ROAMI_REVIEW_TEST_CHILD=1", os.Args[0], "-test.run=^TestSessionReviewIsolatedE2E$", "-test.v")
		out, err := cmd.CombinedOutput()
		if err != nil {
			t.Fatalf("review fixture: %v\n%s", err, out)
		}
		t.Log(string(out))
		return
	}
	rt := runtime.New()
	fixture, repo := t.TempDir(), t.TempDir()
	build := exec.Command("go", "build", "-buildvcs=false", "-o", fixture+string(os.PathSeparator), "./cmd/roami", "./cmd/roami-term")
	build.Dir = apitest.RepoRoot()
	if out, err := build.CombinedOutput(); err != nil {
		t.Fatalf("build review fixture: %v\n%s", err, out)
	}
	bin := filepath.Join(fixture, "roami")
	if err := os.WriteFile(rt.EnvFile, []byte("ROAMI_REVIEW_FIXTURE_BIN="+bin+"\n"), 0600); err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 65*time.Second)
	defer cancel()
	manager := sessionipc.NewManager(rt.DataDir, filepath.Join(fixture, "roami-term"), os.Getenv("ROAMI_CONFIG"))
	defer manager.Close()
	t.Cleanup(func() {
		statusCtx, statusCancel := context.WithTimeout(context.Background(), 2*time.Second)
		defer statusCancel()
		if report, err := manager.HostStatus(statusCtx); err == nil {
			for _, h := range report.Hosts {
				if h.PID > 0 {
					if proc, err := os.FindProcess(h.PID); err == nil {
						_ = proc.Kill()
					}
				}
			}
		}
	})
	host, err := manager.Router(ctx)
	if err != nil {
		t.Fatal(err)
	}
	handler := newSessionFixture(rt.DataDir)
	handler.NativeBackend = host
	git := func(args ...string) {
		t.Helper()
		cmd := exec.Command("git", append([]string{"-C", repo}, args...)...)
		cmd.Env = append(gitcontext.ForDirectory(os.Environ()), "GIT_AUTHOR_NAME=test", "GIT_AUTHOR_EMAIL=test@example.invalid", "GIT_COMMITTER_NAME=test", "GIT_COMMITTER_EMAIL=test@example.invalid")
		if out, err := cmd.CombinedOutput(); err != nil {
			t.Fatalf("git %v: %v %s", args, err, out)
		}
	}
	git("init", "-b", "main")
	git("commit", "--allow-empty", "-m", "baseline")

	prepare := func(kind, role string) (string, string) {
		t.Helper()
		binary := filepath.Join(fixture, kind+"-review-fixture")
		if err := os.Symlink(os.Args[0], binary); err != nil {
			t.Fatal(err)
		}
		file := filepath.Join(fixture, role)
		return "ROAMI_REVIEW_FIXTURE_MODE=listen " + shellQuote(binary) + " -test.run=^TestSessionReviewHarness$ -- " + shellQuote(file), file
	}
	authorCommand, authorFile := prepare("codex", "author")
	reviewerCommand, reviewerFile := prepare("claude", "reviewer")
	launch := &life.Launch{Agent: "codex", Command: authorCommand, TaskHeading: "Original task", Task: "Keep 'quotes' and $(literal)", SetupHeading: "Setup", Preamble: "Use {{PATH}}"}
	intent := life.Intent{Name: "review integration", Dir: repo, Worktree: true, Launch: launch, Review: &life.Review{Agent: "claude", Command: reviewerCommand, Trigger: "submit"}}
	operation, err := handler.Lifecycle.Accept(lifecycleID(), id.New(), "review-integration-key", "create", intent)
	if err != nil {
		t.Fatal(err)
	}
	worker := life.Worker{Store: handler.Lifecycle, Steps: handler.lifecycleSteps}
	if err = worker.RunOne(ctx, operation.ID); err != nil {
		t.Fatal(err)
	}
	operation, err = handler.Lifecycle.Get(operation.ID)
	if err != nil || operation.State != "succeeded" {
		t.Fatalf("creation failed: %v %s %s", err, operation.ErrorCode, operation.ErrorDetail)
	}
	store := sessionreview.Open(rt)
	pair, err := store.Load(operation.ResourceID)
	if err != nil {
		t.Fatal(err)
	}
	for _, endpoint := range []sessionreview.Endpoint{pair.Author, pair.Reviewer} {
		if !conversations.IsNativeIdentity(endpoint.Identity) {
			t.Fatalf("review endpoint is not native: %+v", endpoint)
		}
	}
	t.Log("Both review panes were created on roami-term")
	meta := sessmeta.New(rt.HomeDir)
	meta.DataDir = rt.DataDir
	if row, ok := meta.Get(pair.Reviewer.Session); !ok || row.Parent != pair.Author.Session || row.CreatedBy != "review" || row.Home != pair.Directory {
		t.Fatalf("review child lineage: %+v", row)
	}
	await := func(path, want string) string {
		t.Helper()
		deadline := time.Now().Add(6 * time.Second)
		for time.Now().Before(deadline) {
			if data, err := os.ReadFile(path); err == nil && strings.Contains(string(data), want) {
				return string(data)
			}
			time.Sleep(5 * time.Millisecond)
		}
		data, _ := os.ReadFile(path)
		t.Fatalf("missing %q in %s: %s", want, path, data)
		return ""
	}
	prompt := await(authorFile+".prompt", "# Peer review")
	if !strings.HasPrefix(prompt, launch.TaskHeading+"\n\n"+launch.Task) || !strings.Contains(prompt, "roami session send "+pair.Reviewer.Session) {
		t.Fatal("author lost the original prompt or peer binding")
	}
	await(reviewerFile+".prompt", "roami session send "+pair.Author.Session)

	for _, ep := range []sessionreview.Endpoint{pair.Author, pair.Reviewer} {
		window, err := host.NewWindow(ctx, ep.Session, sessionbackend.WindowSpec{Dir: pair.Directory, Exe: "/bin/sh"})
		if err != nil || window.ActivePaneID == ep.Pane {
			t.Fatalf("switch review window: %+v %v", window, err)
		}
		if err := host.SelectWindow(ctx, ep.Session, window.ID); err != nil {
			t.Fatal(err)
		}
	}
	var plan reviewPlan
	if err := operation.Receipt("review-intent", &plan); err != nil {
		t.Fatal(err)
	}
	recovered, _, err := handler.prepareReviewChild(ctx, rt, operation, plan, pair.Directory, pair.Reviewer.Agent)
	if err != nil || recovered != pair.Reviewer {
		t.Fatalf("recover review with an inactive bound pane: %+v %v", recovered, err)
	}
	sessions := map[string]string{pair.Author.Session: "author", pair.Reviewer.Session: "review"}
	authors := map[string]bool{pair.Author.Session: true}
	probes := map[string]idleReviewProbe{}
	for _, endpoint := range []sessionreview.Endpoint{pair.Author, pair.Reviewer} {
		handler.Live.set(endpoint.Session, liveSnap{Agent: endpoint.Agent, At: time.Now()})
	}
	send := func(file, to, prompt, want string) {
		t.Helper()
		_ = os.Remove(file + ".result")
		content, _ := json.Marshal([]string{to, prompt})
		if err := os.WriteFile(file+".send.tmp", content, 0600); err != nil {
			t.Fatal(err)
		}
		if err := os.Rename(file+".send.tmp", file+".send"); err != nil {
			t.Fatal(err)
		}
		await(file+".result", want)
	}
	queue := func(file, to, prompt string) {
		t.Helper()
		send(file, to, prompt, "sent")
	}
	drive := func(phase string) sessionreview.Pair {
		t.Helper()
		handler.driveSessionReviews(sessions, authors, nil, probes, time.Now())
		got, err := store.Load(pair.Author.Session)
		if err != nil || got.Phase != phase {
			t.Fatalf("review phase: want %s got %+v %v", phase, got, err)
		}
		return got
	}
	status := func(p sessionreview.Pair, now time.Time, phase string) {
		t.Helper()
		version, verified := handler.reviewWorkspaces.get(p.Author.Session, now)
		view := map[string]sessionreview.Status{}
		p.Statuses(view, version, verified)
		for _, endpoint := range []sessionreview.Endpoint{p.Author, p.Reviewer} {
			if got := view[endpoint.Session].Phase; got != phase {
				t.Fatalf("%s review status: %s != %s", endpoint.Session, got, phase)
			}
		}
	}
	notes := filepath.Join(pair.Directory, "notes.md")
	if err := os.WriteFile(notes, []byte("Review analysis first\n"), 0600); err != nil {
		t.Fatal(err)
	}
	queue(authorFile, pair.Reviewer.Session, "[review.request] Review the analysis")
	first := drive("reviewing")
	queue(reviewerFile, pair.Author.Session, fmt.Sprintf("[review.approved] r1 rev=%s Analysis verified", first.Rounds[0].Version))
	first = drive("approved")
	status(first, time.Now(), "approved")
	if err := os.Remove(notes); err != nil {
		t.Fatal(err)
	}
	now := time.Now().Add(reviewProbeInterval)
	handler.driveSessionReviews(sessions, authors, nil, probes, now)
	status(first, now, "clean")
	path := filepath.Join(pair.Directory, "changed.txt")
	if err := os.WriteFile(path, []byte("workspace content 2"), 0600); err != nil {
		t.Fatal(err)
	}
	git("-C", pair.Directory, "add", "changed.txt")
	git("-C", pair.Directory, "commit", "-m", "Code after notes review")
	now = now.Add(reviewProbeInterval)
	handler.driveSessionReviews(sessions, authors, nil, probes, now)
	status(first, now, "stale")
	for _, elapsed := range []time.Duration{reviewIdleWindow, reviewIdleWindow + time.Second} {
		handler.driveSessionReviews(sessions, authors, nil, probes, now.Add(elapsed))
	}
	engine := gin.New()
	engine.GET("/sessions/:name/review/history", handler.SessionReviewHistory)
	engine.POST("/sessions/:name/review/continue", handler.ContinueSessionReview)
	continueReview := func(session string, round, want int) {
		t.Helper()
		body := strings.NewReader(fmt.Sprintf(`{"round":%d}`, round))
		response := httptest.NewRecorder()
		engine.ServeHTTP(response, httptest.NewRequest(http.MethodPost, "/sessions/"+session+"/review/continue", body))
		if response.Code != want {
			t.Fatalf("continue review from round %d: want %d, got %d %s", round, want, response.Code, response.Body)
		}
	}
	const batchSize = 10
	for batch, session := range []string{pair.Author.Session, pair.Reviewer.Session} {
		batchStart := 1 + batch*batchSize
		lastRound := batchStart + batchSize
		for round := batchStart + 1; round <= lastRound; round++ {
			summary := fmt.Sprintf("workspace content %d", round)
			if round > 2 {
				if err := os.WriteFile(path, []byte(summary), 0600); err != nil {
					t.Fatal(err)
				}
				queue(authorFile, pair.Reviewer.Session, "[review.request] "+summary)
			}
			request := drive("reviewing")
			version := request.Rounds[round-1].Version
			await(reviewerFile+".received", fmt.Sprintf("[review.request] r%d rev=%s", round, version))
			await(store.SnapshotPath(pair.Author.Session, round), summary)
			queue(reviewerFile, pair.Author.Session, fmt.Sprintf("[review.changes_requested] r%d rev=%s Finding %d", round, version, round))
			want := "changes"
			if round == lastRound {
				want = "limit"
			}
			drive(want)
			await(authorFile+".received", fmt.Sprintf("Finding %d", round))
		}
		await(authorFile+".received", fmt.Sprintf("Finding %d\n\nReview is paused", lastRound))
		if err := os.WriteFile(path, []byte(fmt.Sprintf("unsubmitted workspace content %d", lastRound+1)), 0600); err != nil {
			t.Fatal(err)
		}
		send(authorFile, pair.Reviewer.Session, "[review.request] Review beyond the limit", "this review is not accepting a new revision")
		paused := drive("limit")
		if paused.AutoQueue() || paused.Pending != nil || len(paused.Rounds) != lastRound {
			t.Fatalf("paused review accepted another round: %+v", paused)
		}
		continueReview(session, batchStart, http.StatusConflict)
		continueReview(session, lastRound, http.StatusNoContent)
		continueReview(session, lastRound, http.StatusConflict)
		t.Logf("Paused after round %d and continued only after user confirmation", lastRound)
	}
	history := httptest.NewRecorder()
	engine.ServeHTTP(history, httptest.NewRequest(http.MethodGet, "/sessions/"+pair.Reviewer.Session+"/review/history", nil))
	lastRound := 1 + 2*batchSize
	if history.Code != http.StatusOK || !strings.Contains(history.Body.String(), "Analysis verified") || !strings.Contains(history.Body.String(), fmt.Sprintf("Finding %d", lastRound)) {
		t.Fatalf("review history: %d %s", history.Code, history.Body)
	}
	now = time.Now().Add(reviewProbeInterval)
	for _, elapsed := range []time.Duration{0, reviewIdleWindow, reviewIdleWindow + time.Second} {
		handler.driveSessionReviews(sessions, authors, nil, probes, now.Add(elapsed))
	}
	resumed := drive("reviewing")
	await(reviewerFile+".received", fmt.Sprintf("[review.request] r%d rev=%s", lastRound+1, resumed.Rounds[lastRound].Version))
	queue(reviewerFile, pair.Author.Session, fmt.Sprintf("[review.approved] r%d rev=%s Resumed version verified", lastRound+1, resumed.Rounds[lastRound].Version))
	status(drive("approved"), time.Now(), "approved")
	t.Log("Review request, findings, continuation and approval delivered through native panes")
}
