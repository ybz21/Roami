package sessions

import (
	"encoding/json"
	"strings"
	"testing"

	"github.com/ybz21/Roami/internal/api/conversations"
)

func TestSessionActivitySkipsQuietBackgroundAndKeepsKnownValueOnFailedCapture(t *testing.T) {
	row := RosterItem{Name: "task", HostInstanceID: "host-1", Created: "100"}
	panes := []conversations.Pane{{ID: "%1", Activity: 110}, {ID: "%2", Activity: 115}}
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
	panes[0].Activity = 120
	screens["%1"] = "\nready      \n\n"
	activity = activity.observe(row, panes, 130, capture)
	if activity.at != 100 || strings.Join(captured, ",") != "%1" {
		t.Fatalf("same-second redraw: activity = %d, captured %v", activity.at, captured)
	}
	panes[0].Activity = 140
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
	panes = []conversations.Pane{{ID: "%1", Activity: 210}}
	activity = activity.observe(row, panes, 220, capture)
	if activity.identity != conversations.NativeIdentity("host-1", "task")+":200" || activity.at != 200 {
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
	row := RosterItem{Name: "task", HostInstanceID: "host-1", Created: "100"}
	pane := conversations.Pane{ID: "%1", Agent: conversations.AgentProcess{Kind: "codex"}, ConfirmedAt: 95, Activity: 190, Height: 24}
	capture := func(string) (string, bool) {
		t.Fatal("Agent activity attempted to use a screen capture")
		return "", false
	}
	prior := (sessionActivity{}).observe(row, []conversations.Pane{pane}, 200, capture)
	pane.Activity, pane.Height = 200, 32
	redraw := prior.observe(row, []conversations.Pane{pane}, 201, capture)
	if prior.at != 95 || redraw.at != 95 {
		t.Fatalf("redraw advanced transcript activity: initial=%d, redraw=%d", prior.at, redraw.at)
	}
	pane.ConfirmedAt = 205
	if observed := redraw.observe(row, []conversations.Pane{pane}, 210, capture); observed.at != 205 {
		t.Fatalf("new transcript output activity = %d, want 205", observed.at)
	}
}

func TestSessionActivityKeepsShellTimeOnGeometryChange(t *testing.T) {
	row := RosterItem{Name: "shell", HostInstanceID: "host-1", Created: "100"}
	pane := conversations.Pane{ID: "%1", Activity: 115, Width: 100, Height: 24}
	capture := func(string) (string, bool) { return "recent output", true }
	activity := (sessionActivity{}).observe(row, []conversations.Pane{pane}, 120, capture)
	pane.Activity, pane.Height = 125, 32
	capture = func(string) (string, bool) { return "old scrollback\\nrecent output", true }
	activity = activity.observe(row, []conversations.Pane{pane}, 130, capture)
	if activity.at != 100 {
		t.Fatalf("resize advanced shell activity to %d", activity.at)
	}
	pane.Activity = 140
	capture = func(string) (string, bool) { return "old scrollback\\nrecent output\\nnew output", true }
	activity = activity.observe(row, []conversations.Pane{pane}, 145, capture)
	if activity.at != 140 {
		t.Fatalf("new shell output activity = %d, want 140", activity.at)
	}
}

func TestSessionActivityProjectionPreservesTreeFields(t *testing.T) {
	var live LiveState
	live.set("child", liveSnap{Activity: sessionActivity{identity: conversations.NativeIdentity("host-2", "child") + ":100", at: 125}})
	const body = `[{"name":"parent","last_activity":99,"children":[
		{"name":"child","hostInstanceId":"host-2","created":"100","last_activity":"200","mem":{"paused":true}},
		{"name":"child","hostInstanceId":"host-2","created":"101","last_activity":210},
		{"name":"child","hostInstanceId":"host-2","created":"100","last_activity":220,"state":"dormant"}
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
		string(children[1]["last_activity"]) != "210" || string(children[2]["last_activity"]) != "220" {
		t.Fatalf("wrong projected tree: %s", live.projectSessionActivity([]byte(body)))
	}
}

func TestNativeSessionActivityIgnoresRedrawsAndProjectsRoster(t *testing.T) {
	row := RosterItem{
		Name:           "2026-1209-1032-dk6c",
		HostInstanceID: "host-1",
		Created:        "100",
		LastActivity:   json.RawMessage(`"999"`),
	}
	if got := row.identity(); got == "" {
		t.Fatal("native RosterItem produced empty identity")
	}
	if got := row.activityBaseline(); got != 100 {
		t.Fatalf("native activityBaseline = %d, want created 100 (not raw last_activity 999)", got)
	}

	pane := conversations.Pane{ID: "p-1", Activity: 999, Width: 120, Height: 40, Agent: conversations.AgentProcess{Kind: "antigravity"}}
	screen := "Result ready\n⠋ Running command...\n▸ alt+m to send immediately"
	capture := func(string) (string, bool) { return screen, true }

	activity := (sessionActivity{}).observe(row, []conversations.Pane{pane}, 1000, capture)
	if activity.at != 100 {
		t.Fatalf("initial native activity = %d, want 100", activity.at)
	}

	// Identical content with spinner/hint tick must not bump activity to "just now".
	pane.Activity = 1005
	screen = "Result ready\n⠙ Running command...\n▸ alt+m to send immediately"
	activity = activity.observe(row, []conversations.Pane{pane}, 1006, capture)
	if activity.at != 100 {
		t.Fatalf("agy chrome redraw advanced activity to %d, want 100", activity.at)
	}

	// Real screen content change advances activity.
	pane.Activity = 1020
	screen = "Result ready\nAll checks passed\n▸ alt+m to send immediately"
	activity = activity.observe(row, []conversations.Pane{pane}, 1021, capture)
	if activity.at != 1020 {
		t.Fatalf("real output did not advance activity: got %d, want 1020", activity.at)
	}

	// Bound Antigravity transcript timestamp overrides screen polling.
	pane.ConfirmedAt = 1050
	pane.Activity = 1090
	activity = activity.observe(row, []conversations.Pane{pane}, 1095, func(string) (string, bool) {
		t.Fatal("bound antigravity pane should use transcript timestamp without screen capture")
		return "", false
	})
	if activity.at != 1050 {
		t.Fatalf("bound antigravity activity = %d, want 1050", activity.at)
	}

	var live LiveState
	live.set(row.Name, liveSnap{Activity: activity})
	const body = `[{"name":"2026-1209-1032-dk6c","hostInstanceId":"host-1","created":"100","last_activity":"1090"}]`
	var projected []map[string]json.RawMessage
	if err := json.Unmarshal(live.projectSessionActivity([]byte(body)), &projected); err != nil {
		t.Fatal(err)
	}
	if len(projected) != 1 || string(projected[0]["last_activity"]) != `"1050"` {
		t.Fatalf("projected native roster = %s, want last_activity \"1050\"", live.projectSessionActivity([]byte(body)))
	}
}
