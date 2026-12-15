package api

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"testing"
	"time"

	"github.com/gin-gonic/gin"
	"github.com/ybz21/Roami/internal/api/sessions"

	sessionbackend "github.com/ybz21/Roami/internal/session/backend"

	sessionhost "github.com/ybz21/Roami/internal/session/host"

	runtime "github.com/ybz21/Roami/internal/terminal/tmux"
)

type observedSession struct {
	Name         string
	Parent       string
	ProjectKey   string
	LastActivity int64
}

const activityFixture = "ROAMI_ACTIVITY_TEST_CHILD"

func TestSessionActivityIsolatedE2E(t *testing.T) {
	if os.Getenv(activityFixture) != "1" {
		launcher, err := filepath.Abs("../../scripts/dev/isolated-roami.sh")
		if err != nil {
			t.Fatal(err)
		}
		instance := t.TempDir()
		t.Cleanup(func() {
			if out, err := exec.Command(launcher, instance, "--stop").CombinedOutput(); err != nil {
				t.Errorf("stop isolated instance: %v: %s", err, out)
			}
		})
		ctx, cancel := context.WithTimeout(context.Background(), 60*time.Second)
		defer cancel()
		cmd := exec.CommandContext(ctx, launcher, instance, "env", activityFixture+"=1", os.Args[0], "-test.run=^TestSessionActivityIsolatedE2E$", "-test.v")
		out, err := cmd.CombinedOutput()
		if err != nil {
			t.Fatalf("isolated session activity: %v\n%s", err, out)
		}
		t.Logf("isolated terminal:\n%s", out)
		return
	}

	rt := runtime.New()
	a := New("", rt.DataDir)
	gin.SetMode(gin.TestMode)
	router := gin.New()
	router.GET("/sessions", a.Sessions)
	router.GET("/sessions/overview", a.SessionsOverview)
	router.GET("/projects", a.ProjectsList)

	ctx := context.Background()
	host := sessionhost.NewHost(sessionhost.Config{HostID: "activity-test", LogsDir: t.TempDir(), TerminateGrace: 50 * time.Millisecond})
	t.Cleanup(func() { host.Shutdown(ctx) })
	a.NativeBackend = host
	const name = "activity-check"
	ref, err := host.Create(ctx, sessionbackend.CreateSpec{SessionID: name, Exe: "/bin/sh", Dir: t.TempDir()})
	if err != nil {
		t.Fatal(err)
	}

	summary := func() sessionbackend.SessionSummary {
		t.Helper()
		rows, err := host.List(ctx)
		if err != nil || len(rows) != 1 {
			t.Fatalf("native session list = %+v (%v)", rows, err)
		}
		return rows[0]
	}

	get := func(path string, into any) {
		t.Helper()
		rec := httptest.NewRecorder()
		router.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, path, nil))
		if rec.Code != http.StatusOK {
			t.Fatalf("%s: HTTP %d: %s", path, rec.Code, rec.Body.String())
		}
		if err := json.Unmarshal(rec.Body.Bytes(), into); err != nil {
			t.Fatalf("%s: %v", path, err)
		}
	}

	checkHTTP := func(want int64) {
		t.Helper()
		var flat, tree []sessions.RosterItem
		var overview struct {
			Data struct{ Items []observedSession }
		}
		var projectsBody struct {
			Data struct {
				Loose    []observedSession
				Projects []struct{ Top []observedSession }
			}
		}
		get("/sessions", &flat)
		get("/sessions?tree=1", &tree)
		get("/sessions/overview", &overview)
		for _, rows := range [][]sessions.RosterItem{flat, tree} {
			found := false
			for _, row := range rows {
				if row.Name == name {
					found = true
					if sessions.ParseRosterInt(row.LastActivity) != want {
						t.Fatalf("session list activity = %s, want %d", row.LastActivity, want)
					}
				}
			}
			if !found {
				t.Fatal("session omitted from a session list")
			}
		}
		gotOverview := int64(0)
		for _, row := range overview.Data.Items {
			if row.Name == name {
				gotOverview = row.LastActivity
			}
		}
		if gotOverview != want {
			t.Fatalf("overview activity = %d, want %d", gotOverview, want)
		}
		// Projects can serve the previous sample from their five-second cache.
		deadline := time.Now().Add(6 * time.Second)
		for {
			get("/projects", &projectsBody)
			top := projectsBody.Data.Loose
			for _, project := range projectsBody.Data.Projects {
				top = append(top, project.Top...)
			}
			for _, row := range top {
				if row.Name == name && row.LastActivity == want {
					return
				}
			}
			if time.Now().After(deadline) {
				t.Fatalf("project did not report activity %d: %+v", want, top)
			}
			time.Sleep(100 * time.Millisecond)
		}
	}

	before := summary().LastActivityAt.Unix()
	checkHTTP(before)
	time.Sleep(time.Until(time.Unix(before+1, 0)) + 25*time.Millisecond)
	if _, err := host.Submit(ctx, sessionbackend.Target{SessionID: name, PaneID: ref.PaneID}, sessionbackend.SubmitReq{
		RequestID: "activity-command", Payload: "printf '%s\\n' native-activity-proof", SubmitEnter: true,
	}); err != nil {
		t.Fatal(err)
	}
	deadline := time.Now().Add(5 * time.Second)
	for time.Now().Before(deadline) {
		updated := summary()
		if updated.LastActivityAt.Unix() > before {
			checkHTTP(updated.LastActivityAt.Unix())
			t.Log("Flat list, tree, overview, and projects report the native activity timestamp")
			return
		}
		time.Sleep(25 * time.Millisecond)
	}
	t.Fatal("terminal output did not update the native activity timestamp")
}
