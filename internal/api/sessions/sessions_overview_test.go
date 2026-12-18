package sessions

import (
	"context"
	"encoding/json"
	"net/http/httptest"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/gin-gonic/gin"
	"github.com/ybz21/Roami/internal/api/internal/apitest"
	"github.com/ybz21/Roami/internal/application"
	"github.com/ybz21/Roami/internal/project"
	sessionbackend "github.com/ybz21/Roami/internal/session/backend"
	sessionhost "github.com/ybz21/Roami/internal/session/host"
	"github.com/ybz21/Roami/internal/worktree"
)

func TestOverviewRetainsAncestryActivityAndDirectoryWithoutWorktree(t *testing.T) {
	root := t.TempDir()
	meta := apitest.OpenDB(t, root)
	a := &Handler{State: &State{}, Live: &LiveState{}, Ledger: application.NewSessionLedger(meta), Projects: project.NewStore(root, meta)}
	router := gin.New()
	bin := filepath.Join(t.TempDir(), "overview-cli")
	script := "#!/bin/sh\n[ \"$*\" = 'ls --json' ] || exit 1\ncat <<'JSON'\n" +
		`[{"name":"child","label":"Review","parent":"parent","last_activity":200,"dir":"/notes","state":"dormant"},{"name":"parent","last_activity":100}]` + "\nJSON\n"
	if err := os.WriteFile(bin, []byte(script), 0700); err != nil {
		t.Fatal(err)
	}
	a.CLI = apitest.Command{Bin: bin}
	a.WT = worktree.New(t.TempDir(), meta)
	router.GET("/sessions/overview", a.SessionsOverview)
	response := httptest.NewRecorder()
	router.ServeHTTP(response, httptest.NewRequest("GET", "/sessions/overview", nil))
	var result struct {
		Data struct {
			Items []overviewItem `json:"items"`
		} `json:"data"`
	}
	if err := json.Unmarshal(response.Body.Bytes(), &result); err != nil {
		t.Fatal(err)
	}
	if response.Code != 200 || len(result.Data.Items) != 2 {
		t.Fatalf("overview: %d %s", response.Code, response.Body)
	}
	child := result.Data.Items[0]
	if child.Parent != "parent" || child.LastActivity != 200 || child.Cwd != "/notes" || child.Worktree != "" {
		t.Fatalf("lost independent session fields: %+v", child)
	}
}

func TestLiveSessionRunningMatchesAgentPresence(t *testing.T) {
	for _, kind := range []string{"claude", "codex", "pi", "opencode", "antigravity", "mcode"} {
		if (liveSnap{Agent: kind, Busy: false}).running() {
			t.Fatalf("%s process at prompt must not count as running", kind)
		}
		if !(liveSnap{Agent: kind, Busy: true}).running() {
			t.Fatalf("%s responding must count as running", kind)
		}
		if (liveSnap{Agent: kind, Busy: true, Waiting: true}).running() {
			t.Fatalf("%s waiting for input must be counted separately", kind)
		}
	}
	if (liveSnap{Busy: true}).running() {
		t.Fatal("session without an agent process cannot count as running")
	}
}

func TestProjectRunningUsesSameLiveStateAsOverview(t *testing.T) {
	a := &Handler{Live: &LiveState{}}
	a.Live.set("opencode-pane", liveSnap{Agent: "opencode", Busy: true, At: time.Now()})
	if !a.SessionRunning("opencode-pane", "opencode", "New session", false) {
		t.Fatal("active OpenCode service session must count while TUI shows New session")
	}
	if a.SessionRunning("opencode-pane", "opencode", "New session", true) {
		t.Fatal("waiting session must not also count as running")
	}
}

func TestMergeNativeSessionRowsOverridesStaleDormantRowsAndChildren(t *testing.T) {
	raw := []byte(`[
		{
			"name": "parent-live",
			"label": "旧标题",
			"state": "dormant",
			"resumable": true,
			"dir": "/repo",
			"children": [
				{"name": "child-live", "label": "子会话", "state": "dormant", "resumable": true, "dir": "/repo/child"}
			]
		}
	]`)
	now := time.Unix(1797553000, 0)
	merged := MergeNativeSessionRows(raw, []sessionbackend.SessionSummary{
		{ID: "parent-live", Label: "父会话", Backend: sessionbackend.BackendNative, HostInstanceID: "host-1", Status: sessionbackend.StatusAlive, CreatedAt: now, LastActivityAt: now, Dir: "/repo"},
		{ID: "child-live", Backend: sessionbackend.BackendNative, HostInstanceID: "host-1", Status: sessionbackend.StatusAlive, CreatedAt: now, LastActivityAt: now},
	})
	var items []struct {
		Name      string `json:"name"`
		Label     string `json:"label"`
		State     string `json:"state"`
		Resumable bool   `json:"resumable"`
		Children  []struct {
			Name      string `json:"name"`
			Label     string `json:"label"`
			State     string `json:"state"`
			Dir       string `json:"dir"`
			Resumable bool   `json:"resumable"`
		} `json:"children"`
	}
	if err := json.Unmarshal(merged, &items); err != nil {
		t.Fatalf("unmarshal merged: %v", err)
	}
	if len(items) != 1 || items[0].State != "live" || items[0].Resumable || items[0].Label != "父会话" {
		t.Fatalf("parent row not promoted to live: %+v", items)
	}
	if len(items[0].Children) != 1 {
		t.Fatalf("expected 1 child, got %+v", items[0].Children)
	}
	child := items[0].Children[0]
	if child.State != "live" || child.Resumable || child.Label != "子会话" || child.Dir != "/repo/child" {
		t.Fatalf("child row not promoted cleanly: %+v", child)
	}
}

func TestParseRosterIntHandlesUnixAndRFC3339(t *testing.T) {
	if got := ParseRosterInt(json.RawMessage(`1797526714`)); got != 1797526714 {
		t.Fatalf("unix int = %d", got)
	}
	if got := ParseRosterInt(json.RawMessage(`"1797526714"`)); got != 1797526714 {
		t.Fatalf("quoted unix int = %d", got)
	}
	want, err := time.Parse(time.RFC3339, "2026-12-18T00:00:28+08:00")
	if err != nil {
		t.Fatal(err)
	}
	if got := ParseRosterInt(json.RawMessage(`"2026-12-18T00:00:28+08:00"`)); got != want.Unix() {
		t.Fatalf("rfc3339 = %d, want %d", got, want.Unix())
	}
}

func TestOverviewLiveWorkingAntigravityOverridesStaleDormantAndParsesDormantTime(t *testing.T) {
	root := t.TempDir()
	workDir := t.TempDir()
	meta := apitest.OpenDB(t, root)
	host := sessionhost.NewHost(sessionhost.Config{HostID: "host-ov-1"})
	defer host.Shutdown(context.Background())

	ref, err := host.Create(context.Background(), sessionbackend.CreateSpec{
		SessionID: "2026-1217-1535-jdti",
		Label:     "swarm-review-续",
		Dir:       workDir,
		Exe:       "/bin/sh",
		Args:      []string{"-c", "sleep 30"},
	})
	if err != nil {
		t.Fatal(err)
	}

	a := &Handler{
		State:         &State{},
		Live:          &LiveState{},
		NativeBackend: host,
		Ledger:        application.NewSessionLedger(meta),
		Projects:      project.NewStore(root, meta),
	}
	a.Live.set(ref.SessionID, liveSnap{
		Agent: "antigravity",
		Busy:  screenBusy("⣿ Working...\n────\n> \n────\nesc to cancel    auto · Gemini 4 Neon · high\n"),
		At:    time.Now(),
	})

	bin := filepath.Join(t.TempDir(), "overview-cli")
	script := "#!/bin/sh\n[ \"$*\" = 'ls --json' ] || exit 1\ncat <<'JSON'\n" +
		`[{"name":"2026-1217-1535-jdti","label":"swarm-review-续","last_activity":"2026-12-18T00:00:28+08:00","dir":"` + workDir + `","state":"dormant","agent":"antigravity","resumable":true},` +
		`{"name":"2026-1217-2028-0059","label":"Roami-sh","last_activity":"2026-12-18T00:00:28+08:00","dir":"` + workDir + `","state":"dormant","agent":"antigravity","resumable":true}]` + "\nJSON\n"
	if err := os.WriteFile(bin, []byte(script), 0700); err != nil {
		t.Fatal(err)
	}
	a.CLI = apitest.Command{Bin: bin}
	a.WT = worktree.New(t.TempDir(), meta)

	router := gin.New()
	router.GET("/sessions/overview", a.SessionsOverview)
	response := httptest.NewRecorder()
	router.ServeHTTP(response, httptest.NewRequest("GET", "/sessions/overview", nil))

	var result struct {
		Data struct {
			Items []overviewItem `json:"items"`
		} `json:"data"`
	}
	if err := json.Unmarshal(response.Body.Bytes(), &result); err != nil {
		t.Fatal(err)
	}
	if response.Code != 200 || len(result.Data.Items) != 2 {
		t.Fatalf("overview: %d %s", response.Code, response.Body)
	}
	byName := map[string]overviewItem{}
	for _, it := range result.Data.Items {
		byName[it.Name] = it
	}
	live := byName[ref.SessionID]
	if live.Dormant || !live.Running || live.Waiting || live.Agent != "antigravity" || live.LastActivity <= 0 {
		t.Fatalf("live antigravity item = %+v, want dormant=false running=true agent=antigravity lastActivity>0", live)
	}
	dormant := byName["2026-1217-2028-0059"]
	wantDormantTime, _ := time.Parse(time.RFC3339, "2026-12-18T00:00:28+08:00")
	if !dormant.Dormant || dormant.Running || dormant.LastActivity != wantDormantTime.Unix() {
		t.Fatalf("dormant item = %+v, want dormant=true running=false lastActivity=%d", dormant, wantDormantTime.Unix())
	}
}
