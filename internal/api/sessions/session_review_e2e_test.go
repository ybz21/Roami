package sessions

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/gin-gonic/gin"
	"github.com/ybz21/Roami/internal/gitcontext"
	"github.com/ybz21/Roami/internal/runtime"
	sessionbackend "github.com/ybz21/Roami/internal/session/backend"
	sessionreview "github.com/ybz21/Roami/internal/session/review"
	sessmeta "github.com/ybz21/Roami/internal/session/store"
)

type fakeReviewSubmitBackend struct {
	sessionbackend.SessionBackend
	submitted []struct {
		session string
		payload string
	}
}

func (f *fakeReviewSubmitBackend) Submit(_ context.Context, target sessionbackend.Target, req sessionbackend.SubmitReq) (sessionbackend.SubmitReceipt, error) {
	f.submitted = append(f.submitted, struct {
		session string
		payload string
	}{session: target.SessionID, payload: req.Payload})
	return sessionbackend.SubmitReceipt{RequestID: req.RequestID}, nil
}

func initReviewTestRepo(t *testing.T) (string, string) {
	t.Helper()
	dir := t.TempDir()
	run := func(args ...string) {
		t.Helper()
		cmd := exec.Command("git", args...)
		cmd.Dir = dir
		cmd.Env = gitcontext.ForDirectory(os.Environ())
		if out, err := cmd.CombinedOutput(); err != nil {
			t.Fatalf("git %v: %v\n%s", args, err, out)
		}
	}
	run("init")
	run("config", "user.email", "test@example.com")
	run("config", "user.name", "Test")
	if err := os.WriteFile(filepath.Join(dir, "app.go"), []byte("package app\n"), 0644); err != nil {
		t.Fatal(err)
	}
	run("add", "app.go")
	run("commit", "-m", "initial")
	base, err := sessionreview.Baseline(context.Background(), dir)
	if err != nil {
		t.Fatal(err)
	}
	return dir, base
}

func TestSessionReviewAutoIdleAndManualSubmitE2E(t *testing.T) {
	gin.SetMode(gin.TestMode)
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("ROAMI_DATA_DIR", "")

	dir, base := initReviewTestRepo(t)
	rt := runtime.New()
	author := "2026-1223-1100-auth"
	reviewer := "2026-1223-1100-revw"

	meta := sessmeta.New(rt.HomeDir)
	meta.DataDir = rt.DataDir
	if err := meta.Put(sessmeta.Row{Session: reviewer, Parent: author, CreatedBy: "review"}); err != nil {
		t.Fatal(err)
	}

	store := sessionreview.Open(rt)
	if err := store.Bind(context.Background(), sessionreview.Pair{
		Author:    sessionreview.Endpoint{Session: author, Agent: "claude"},
		Reviewer:  sessionreview.Endpoint{Session: reviewer, Agent: "codex"},
		Directory: dir,
		Base:      base,
	}); err != nil {
		t.Fatal(err)
	}

	backend := &fakeReviewSubmitBackend{}
	handler := &Handler{Live: &LiveState{}, NativeBackend: backend}

	engine := gin.New()
	engine.GET("/sessions/:name/review/history", handler.SessionReviewHistory)
	engine.POST("/sessions/:name/review/submit", handler.SubmitSessionReview)

	// Manual submit with no changes returns 409 SESSION_REVIEW_NO_CHANGES.
	rec := httptest.NewRecorder()
	engine.ServeHTTP(rec, httptest.NewRequest(http.MethodPost, "/sessions/"+author+"/review/submit", nil))
	if rec.Code != http.StatusConflict || !strings.Contains(rec.Body.String(), "SESSION_REVIEW_NO_CHANGES") {
		t.Fatalf("expected SESSION_REVIEW_NO_CHANGES, got %d %s", rec.Code, rec.Body.String())
	}

	// Write a change and let auto-idle observer trigger round 1.
	if err := os.WriteFile(filepath.Join(dir, "work.go"), []byte("package app\nfunc work() {}\n"), 0644); err != nil {
		t.Fatal(err)
	}
	now := time.Now()
	handler.Live.set(author, liveSnap{Agent: "claude", At: now})
	handler.Live.set(reviewer, liveSnap{Agent: "codex", At: now})
	sessionsMap := map[string]string{author: "author", reviewer: "review"}
	authors := map[string]bool{author: true, reviewer: true}
	probes := map[string]idleReviewProbe{}

	// First tick records idleSince; second tick after idle window submits automatically.
	handler.driveSessionReviews(sessionsMap, authors, nil, probes, now)
	if len(backend.submitted) != 0 {
		t.Fatalf("expected no immediate submit before idle window, got %d", len(backend.submitted))
	}
	handler.driveSessionReviews(sessionsMap, authors, nil, probes, now.Add(reviewIdleWindow+time.Second))
	if len(backend.submitted) != 1 || backend.submitted[0].session != reviewer || !strings.Contains(backend.submitted[0].payload, "[review.request] r1") {
		t.Fatalf("expected auto idle submit to reviewer, got %+v", backend.submitted)
	}

	// While reviewing, manual submit returns 409 SESSION_REVIEW_BUSY.
	rec = httptest.NewRecorder()
	engine.ServeHTTP(rec, httptest.NewRequest(http.MethodPost, "/sessions/"+author+"/review/submit", nil))
	if rec.Code != http.StatusConflict || !strings.Contains(rec.Body.String(), "SESSION_REVIEW_BUSY") {
		t.Fatalf("expected SESSION_REVIEW_BUSY, got %d %s", rec.Code, rec.Body.String())
	}

	// Reviewer submits approval via HandleCLIMessage without needing 64-char hash.
	if handled, err := store.HandleCLIMessage(context.Background(), rt, reviewer, author, "[review.approved] verified work.go", func(to, body string) error {
		_, err := backend.Submit(context.Background(), sessionbackend.Target{SessionID: to}, sessionbackend.SubmitReq{Payload: body})
		return err
	}); !handled || err != nil {
		t.Fatalf("HandleCLIMessage verdict failed: handled=%v err=%v", handled, err)
	}

	// History endpoint returns round 1 for both author and reviewer.
	for _, id := range []string{author, reviewer} {
		rec = httptest.NewRecorder()
		engine.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/sessions/"+id+"/review/history", nil))
		if rec.Code != http.StatusOK {
			t.Fatalf("history for %s failed: %d %s", id, rec.Code, rec.Body.String())
		}
		var payload struct {
			Data struct {
				Rounds []struct {
					Round   int    `json:"round"`
					Verdict string `json:"verdict"`
					Result  string `json:"result"`
				} `json:"rounds"`
			} `json:"data"`
		}
		if err := json.Unmarshal(rec.Body.Bytes(), &payload); err != nil {
			t.Fatal(err)
		}
		if len(payload.Data.Rounds) != 1 || payload.Data.Rounds[0].Verdict != "approved" {
			t.Fatalf("unexpected history for %s: %+v", id, payload.Data.Rounds)
		}
	}

	// Manual submit from reviewer session triggers round 2 immediately.
	rec = httptest.NewRecorder()
	engine.ServeHTTP(rec, httptest.NewRequest(http.MethodPost, "/sessions/"+reviewer+"/review/submit", nil))
	if rec.Code != http.StatusOK {
		t.Fatalf("manual submit failed: %d %s", rec.Code, rec.Body.String())
	}
	if len(backend.submitted) != 3 || backend.submitted[2].session != reviewer || !strings.Contains(backend.submitted[2].payload, "[review.request] r2") {
		t.Fatalf("expected manual round 2 submit, got %+v", backend.submitted)
	}

	// Missing peer interrupts the pair.
	handler.driveSessionReviews(map[string]string{author: "author"}, authors, nil, probes, now.Add(time.Minute))
	pair, err := store.Load(author)
	if err != nil || pair.Phase != "interrupted" {
		t.Fatalf("expected interrupted pair when reviewer vanishes, got %+v err=%v", pair, err)
	}
}
