package api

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
	"github.com/ybz21/Roami/backend/ttmux"
	"github.com/ybz21/Roami/internal/sessionbackend"
	"github.com/ybz21/Roami/internal/sessionhost"
	"github.com/ybz21/Roami/internal/tmuxruntime"
)

func TestSessionActivitySkipsQuietBackgroundAndKeepsKnownValueOnFailedCapture(t *testing.T) {
	row := sessListItem{Name: "task", TmuxID: "$1", Created: "100"}
	panes := []sessionPane{{id: "%1", activity: 110}, {id: "%2", activity: 115}}
	screens := map[string]string{"%1": "  ready\n", "%2": "background"}
	var captured []string
	capture := func(id string) (string, bool) {
		captured = append(captured, id)
		screen, ok := screens[id]
		return screen, ok
	}
	activity := (sessionActivity{}).observe(row, panes, 120, capture)
	if activity.at != 100 {
		t.Fatalf("initial activity = %d, want 100", activity.at)
	}
	captured = nil
	panes[0].activity = 120
	screens["%1"] = "\nready      \n\n"
	activity = activity.observe(row, panes, 130, capture)
	if activity.at != 100 || strings.Join(captured, ",") != "%1" {
		t.Fatalf("same-second redraw: activity = %d, captured %v", activity.at, captured)
	}
	panes[0].activity = 140
	delete(screens, "%1")
	activity = activity.observe(row, panes, 141, capture)
	if activity.at != 100 {
		t.Fatalf("failed capture changed activity to %d", activity.at)
	}
	screens["%1"] = "new response"
	activity = activity.observe(row, panes, 142, capture)
	if activity.at != 140 {
		t.Fatalf("capture after recovery: activity = %d, want 140", activity.at)
	}
	row.Created = "200"
	panes = []sessionPane{{id: "%1", activity: 210}}
	activity = activity.observe(row, panes, 220, capture)
	if activity.identity != "$1:200" || activity.at != 200 {
		t.Fatalf("recreated session reused prior observation: %+v", activity)
	}
}

func TestSessionActivityIgnoresAgentChromeAndKeepsShellOutput(t *testing.T) {
	before := "The response is ready.\n✻ Working for 1s\n⠋ Working"
	after := "The response is ready.\n✻ Working for 2s\n⠙ Working"
	if paneActivityHash(before, true) != paneActivityHash(after, true) {
		t.Fatal("changing Agent chrome changed the activity fingerprint")
	}
	if paneActivityHash(before, false) == paneActivityHash(after, false) {
		t.Fatal("shell output resembling Agent chrome was ignored")
	}
	if paneActivityHash(before, true) == paneActivityHash("A new response.\n✻ Working for 2s", true) {
		t.Fatal("new response did not change the activity fingerprint")
	}
}

func TestSessionActivityUsesTranscriptAcrossAgentRedraw(t *testing.T) {
	row := sessListItem{Name: "task", TmuxID: "$1", Created: "100"}
	pane := sessionPane{id: "%1", agent: agentProc{Kind: "codex"}, confirmedAt: 95, activity: 190, height: 24}
	capture := func(string) (string, bool) {
		t.Fatal("Agent activity attempted to use a screen capture")
		return "", false
	}
	prior := (sessionActivity{}).observe(row, []sessionPane{pane}, 200, capture)
	pane.activity, pane.height = 200, 32
	redraw := prior.observe(row, []sessionPane{pane}, 201, capture)
	if prior.at != 95 || redraw.at != 95 {
		t.Fatalf("redraw advanced transcript activity: initial=%d, redraw=%d", prior.at, redraw.at)
	}
	pane.confirmedAt = 205
	if observed := redraw.observe(row, []sessionPane{pane}, 210, capture); observed.at != 205 {
		t.Fatalf("new transcript output activity = %d, want 205", observed.at)
	}
}

func TestSessionActivityKeepsShellTimeOnGeometryChange(t *testing.T) {
	row := sessListItem{Name: "shell", TmuxID: "$1", Created: "100"}
	pane := sessionPane{id: "%1", activity: 115, width: 100, height: 24}
	capture := func(string) (string, bool) { return "recent output", true }
	activity := (sessionActivity{}).observe(row, []sessionPane{pane}, 120, capture)
	pane.activity, pane.height = 125, 32
	capture = func(string) (string, bool) { return "old scrollback\\nrecent output", true }
	activity = activity.observe(row, []sessionPane{pane}, 130, capture)
	if activity.at != 100 {
		t.Fatalf("resize advanced shell activity to %d", activity.at)
	}
	pane.activity = 140
	capture = func(string) (string, bool) { return "old scrollback\\nrecent output\\nnew output", true }
	activity = activity.observe(row, []sessionPane{pane}, 145, capture)
	if activity.at != 140 {
		t.Fatalf("new shell output activity = %d, want 140", activity.at)
	}
}

func TestSessionActivityProjectionPreservesTreeFields(t *testing.T) {
	var live liveTable
	live.set("child", liveSnap{Activity: sessionActivity{identity: "$2:100", at: 125}})
	const body = `[{"name":"parent","last_activity":99,"children":[
		{"name":"child","tmux_id":"$2","created":"100","last_activity":"200","mem":{"paused":true}},
		{"name":"child","tmux_id":"$2","created":"101","last_activity":210},
		{"name":"child","tmux_id":"$2","created":"100","last_activity":220,"state":"dormant"}
	]}]`
	var rows []struct {
		LastActivity int `json:"last_activity"`
		Children     []map[string]json.RawMessage
	}
	if err := json.Unmarshal(live.projectSessionActivity([]byte(body)), &rows); err != nil {
		t.Fatal(err)
	}
	children := rows[0].Children
	if len(children) != 3 || string(children[0]["last_activity"]) != `"125"` ||
		string(children[0]["mem"]) != `{"paused":true}` ||
		string(children[1]["last_activity"]) != "101" || string(children[2]["last_activity"]) != "220" {
		t.Fatalf("wrong projected tree: %s", live.projectSessionActivity([]byte(body)))
	}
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
	tt := ttmux.New("roami")
	a := New(tt, "", rt.DataDir, "")
	gin.SetMode(gin.TestMode)
	router := gin.New()
	router.GET("/sessions", a.Sessions)
	router.GET("/sessions/overview", a.SessionsOverview)
	router.GET("/projects", a.ProjectsList)

	ctx := context.Background()
	host := sessionhost.NewHost(sessionhost.Config{HostID: "activity-test", LogsDir: t.TempDir()})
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
		var flat, tree []sessListItem
		var overview struct {
			Data struct{ Items []overviewItem }
		}
		var projects struct {
			Data struct {
				Loose    []projectSession
				Projects []projectSummary
			}
		}
		get("/sessions", &flat)
		get("/sessions?tree=1", &tree)
		get("/sessions/overview", &overview)
		for _, rows := range [][]sessListItem{flat, tree} {
			found := false
			for _, row := range rows {
				if row.Name == name {
					found = true
					if rawInt(row.LastActivity) != want {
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
			get("/projects", &projects)
			top := projects.Data.Loose
			for _, project := range projects.Data.Projects {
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
