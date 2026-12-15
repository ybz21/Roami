package conversations

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/gin-gonic/gin"
	agentlifecycle "github.com/ybz21/Roami/internal/agent/lifecycle"
	"github.com/ybz21/Roami/internal/api/internal/apitest"
	sessionbackend "github.com/ybz21/Roami/internal/session/backend"
	sessionhost "github.com/ybz21/Roami/internal/session/host"
)

func TestPiTranscriptActivityPredicateAndMessageFiltering(t *testing.T) {
	if !UsesTranscriptActivity("pi") {
		t.Fatal("UsesTranscriptActivity(pi) = false, want true")
	}
	now := time.Date(2026, 12, 9, 12, 0, 0, 0, time.UTC)
	replyAt := now.Add(-time.Minute).Unix()
	ts := now.Add(-time.Minute).Format(time.RFC3339Nano)
	futureTS := now.Add(time.Hour).Format(time.RFC3339Nano)

	tests := []struct {
		name string
		line string
		want int64
	}{
		{"visible user string", `{"type":"message","id":"u1","timestamp":"` + ts + `","message":{"role":"user","content":"Hello Pi"}}`, replyAt},
		{"visible assistant text", `{"type":"message","id":"a1","timestamp":"` + ts + `","message":{"role":"assistant","content":[{"type":"text","text":"Reply"}]}}`, replyAt},
		{"session header ignored", `{"type":"session","id":"s1","timestamp":"` + ts + `","cwd":"/tmp"}`, 0},
		{"model change ignored", `{"type":"model_change","id":"m1","timestamp":"` + ts + `","modelId":"gpt-5"}`, 0},
		{"settlement custom entry ignored", `{"type":"custom","customType":"roami.settlement","id":"c1","timestamp":"` + ts + `","data":{"outcome":"succeeded"}}`, 0},
		{"usage metadata ignored", `{"type":"usage","id":"u2","timestamp":"` + ts + `","kind":"cache_warm"}`, 0},
		{"toolResult ignored", `{"type":"message","id":"r1","timestamp":"` + ts + `","message":{"role":"toolResult","toolCallId":"call-1","content":[{"type":"text","text":"out"}]}}`, 0},
		{"thinking-only assistant ignored", `{"type":"message","id":"a2","timestamp":"` + ts + `","message":{"role":"assistant","content":[{"type":"thinking","thinking":"hmm"}]}}`, 0},
		{"toolCall-only assistant ignored", `{"type":"message","id":"a3","timestamp":"` + ts + `","message":{"role":"assistant","content":[{"type":"toolCall","id":"c1","name":"read"}]}}`, 0},
		{"whitespace-only assistant ignored", `{"type":"message","id":"a4","timestamp":"` + ts + `","message":{"role":"assistant","content":[{"type":"text","text":"   \n\t"}]}}`, 0},
		{"future message ignored", `{"type":"message","id":"a5","timestamp":"` + futureTS + `","message":{"role":"assistant","content":[{"type":"text","text":"future"}]}}`, 0},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if got := transcriptMessageTime("pi", tt.line, now); got != tt.want {
				t.Fatalf("transcriptMessageTime(pi) = %d, want %d", got, tt.want)
			}
		})
	}
}

func TestPiTranscriptActivityAdvancesOnVisibleMessagesAndIgnoresMetadata(t *testing.T) {
	path := filepath.Join(t.TempDir(), "2026-12-09_pi-act-1.jsonl")
	appendLine := func(s string) {
		t.Helper()
		f, err := os.OpenFile(path, os.O_CREATE|os.O_APPEND|os.O_WRONLY, 0600)
		if err != nil {
			t.Fatal(err)
		}
		defer f.Close()
		if _, err := f.WriteString(s); err != nil {
			t.Fatal(err)
		}
	}
	first := time.Now().Add(-3 * time.Minute).UTC().Truncate(time.Second)
	second := first.Add(time.Minute)
	appendLine(`{"type":"session","id":"pi-act-1","timestamp":"` + first.Format(time.RFC3339) + `","cwd":"/tmp"}` + "\n")
	appendLine(`{"type":"message","id":"a1","timestamp":"` + first.Format(time.RFC3339) + `","message":{"role":"assistant","content":[{"type":"text","text":"First reply"}]}}` + "\n")

	rec := activityTranscript{file: path}
	rec.read("pi")
	if rec.at != first.Unix() {
		t.Fatalf("initial pi activity = %d, want %d", rec.at, first.Unix())
	}
	// Appending custom settlement / metadata / empty message must NOT advance timestamp.
	appendLine(`{"type":"custom","customType":"roami.settlement","id":"s1","timestamp":"` + second.Format(time.RFC3339) + `","data":{"outcome":"succeeded"}}` + "\n")
	appendLine(`{"type":"message","id":"empty","timestamp":"` + second.Format(time.RFC3339) + `","message":{"role":"assistant","content":[{"type":"text","text":"   "}]}}` + "\n")
	rec.read("pi")
	if rec.at != first.Unix() {
		t.Fatalf("metadata/empty message advanced pi activity to %d", rec.at)
	}
	// Appending a visible reply advances timestamp.
	appendLine(`{"type":"message","id":"a2","timestamp":"` + second.Format(time.RFC3339) + `","message":{"role":"assistant","content":[{"type":"text","text":"Second reply"}]}}` + "\n")
	rec.read("pi")
	if rec.at != second.Unix() {
		t.Fatalf("visible reply did not advance pi activity: got %d want %d", rec.at, second.Unix())
	}
}

func TestPiNativeActivityUsesPiSessionsRootAndNeverFallsBackToClaude(t *testing.T) {
	piHome := t.TempDir()
	claudeHome := t.TempDir()
	t.Setenv("PI_CODING_AGENT_DIR", piHome)
	t.Setenv("CLAUDE_CONFIG_DIR", claudeHome)

	workdir := t.TempDir()
	encoded := "--" + strings.NewReplacer("/", "-", "\\", "-", ":", "-").Replace(strings.TrimLeft(workdir, "/\\")) + "--"
	piDir := filepath.Join(piHome, "sessions", encoded)
	if err := os.MkdirAll(piDir, 0700); err != nil {
		t.Fatal(err)
	}
	// Put a decoy Claude file in claudeHome to prove Pi never enters claudeTranscriptSource.
	claudeDir := filepath.Join(claudeHome, "projects", encoded)
	if err := os.MkdirAll(claudeDir, 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(claudeDir, "11111111-1111-4111-8111-111111111111.jsonl"), []byte(`{"cwd":"`+workdir+`"}`+"\n"), 0600); err != nil {
		t.Fatal(err)
	}

	piFile := filepath.Join(piDir, "2026-12-09_pi-unmanaged-1.jsonl")
	now := time.Now().UTC()
	header, _ := json.Marshal(piEntry{Type: "session", ID: "pi-unmanaged-1", Cwd: workdir, Timestamp: now.Format(time.RFC3339Nano)})
	if err := os.WriteFile(piFile, append(header, '\n'), 0600); err != nil {
		t.Fatal(err)
	}

	// Empty PID -> processStart is zero; pickPiTranscript matches recent file under piSessionsRoot(), not Claude.
	got := nativeActivityTranscriptFile(AgentProcess{Kind: "pi", Dir: workdir, Pid: 0}, true)
	if got != piFile {
		t.Fatalf("nativeActivityTranscriptFile(pi) = %q, want %q", got, piFile)
	}
	// If Pi has no matching transcript, must return "" rather than Claude decoy.
	if err := os.Remove(piFile); err != nil {
		t.Fatal(err)
	}
	if got := nativeActivityTranscriptFile(AgentProcess{Kind: "pi", Dir: workdir, Pid: 0}, true); got != "" {
		t.Fatalf("missing pi transcript fell back to %q", got)
	}
}

func TestManagedPiTranscriptUsesBoundProviderHomeAcrossProfileChanges(t *testing.T) {
	root := t.TempDir()
	apitest.IsolateStorage(t, root)
	boundHome, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	otherEnvHome := t.TempDir()
	userHome := t.TempDir()
	t.Setenv("HOME", userHome)
	// Simulate recovered/custom profile: current env points to otherEnvHome, NOT boundHome.
	t.Setenv("PI_CODING_AGENT_DIR", otherEnvHome)

	const name = "2026-1209-1900-pi01"
	const provider = "pi-bound-profile-1"
	host := sessionhost.NewHost(sessionhost.Config{HostID: "fixture-server", LogsDir: t.TempDir(), TerminateGrace: 50 * time.Millisecond})
	ctx := context.Background()
	t.Cleanup(func() { host.Shutdown(ctx) })
	if _, err := host.Create(ctx, sessionbackend.CreateSpec{SessionID: name, Exe: "/bin/sh", Dir: root}); err != nil {
		t.Fatal(err)
	}
	observed, err := host.Observe(ctx, name)
	if err != nil {
		t.Fatal(err)
	}
	pane, ok := observed.ProcessForPane(observed.ActivePaneID)
	if !ok || pane.ProcessID == "" {
		t.Fatalf("native fixture pane process: %+v", observed)
	}
	directory, err := filepath.EvalSymlinks(root)
	if err != nil {
		t.Fatal(err)
	}
	pid := pane.PID
	token := strings.TrimPrefix(pane.ProcessID, "linux:"+strconv.Itoa(pid)+":")
	created := strconv.FormatInt(observed.CreatedAt.UnixNano(), 10)
	key := agentlifecycle.SessionResourceID(name, pane.ProcessID, created, observed.HostInstanceID, pane.PaneID)
	stateFile := filepath.Join(root, "agents", "session-lifecycle", key, "state.json")

	writeState := func(providerHome, homeProof string) {
		t.Helper()
		state, err := json.Marshal(map[string]any{
			"executor": "pi",
			"state":    "idle",
			"binding": map[string]any{
				"name":                   name,
				"nativeProcessIdentity":  pane.ProcessID,
				"created":                created,
				"server":                 observed.HostInstanceID,
				"pane":                   pane.PaneID,
				"pid":                    pid,
				"directory":              directory,
				"providerConversationId": provider,
				"hostProof":              agentlifecycle.HostProof(),
				"directoryProof":         agentlifecycle.DirectoryProof(directory),
				"providerHome":           providerHome,
				"providerHomeProof":      homeProof,
				"processes":              map[string]string{strconv.Itoa(pid): token},
			},
		})
		if err != nil {
			t.Fatal(err)
		}
		if err := os.MkdirAll(filepath.Dir(stateFile), 0700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(stateFile, state, 0600); err != nil {
			t.Fatal(err)
		}
	}

	writeSession := func(baseHome, text string) string {
		t.Helper()
		dir := filepath.Join(baseHome, "sessions", "--fixture--")
		if err := os.MkdirAll(dir, 0700); err != nil {
			t.Fatal(err)
		}
		file := filepath.Join(dir, "2026-12-09T10-00-00-000Z_"+provider+".jsonl")
		lines := []string{
			`{"type":"session","version":3,"id":"` + provider + `","cwd":"` + directory + `"}`,
			`{"type":"message","id":"m1","parentId":null,"timestamp":"2026-12-09T10:00:01Z","message":{"role":"assistant","content":[{"type":"text","text":"` + text + `"}]}}`,
		}
		if err := os.WriteFile(file, []byte(strings.Join(lines, "\n")+"\n"), 0600); err != nil {
			t.Fatal(err)
		}
		return file
	}

	boundFile := writeSession(boundHome, "From bound ProviderHome")
	_ = writeSession(otherEnvHome, "Wrong env profile")
	_ = writeSession(filepath.Join(userHome, ".pi", "agent"), "Wrong default home")

	writeState(boundHome, agentlifecycle.DirectoryProof(boundHome))

	r := gin.New()
	r.GET("/sessions/:name/pi-transcript", (&Handler{Sessions: testSessions{backend: host}}).PiTranscript)
	w := httptest.NewRecorder()
	r.ServeHTTP(w, httptest.NewRequest(http.MethodGet, "/sessions/"+name+"/pi-transcript", nil))
	if w.Code != http.StatusOK || !strings.Contains(w.Body.String(), "From bound ProviderHome") || strings.Contains(w.Body.String(), "Wrong") {
		t.Fatalf("managed Pi transcript ignored bound ProviderHome: %d %s", w.Code, w.Body.String())
	}
	if file, managed := TerminalTranscriptBinding(observed, "pi"); !managed || file != boundFile {
		t.Fatalf("TerminalTranscriptBinding(pi) = %q managed=%v, want %q", file, managed, boundFile)
	}

	// Tampered ProviderHomeProof must fail closed rather than falling back to env or default home.
	writeState(boundHome, "tampered-proof")
	if file, managed := TerminalTranscriptBinding(observed, "pi"); !managed || file != "" {
		t.Fatalf("tampered ProviderHomeProof returned %q managed=%v", file, managed)
	}

	// Empty ProviderHome on a managed Pi binding must fail closed and never fall back to PI_CODING_AGENT_DIR
	// even when a colliding same-ID transcript exists in otherEnvHome.
	writeState("", "")
	if file, managed := TerminalTranscriptBinding(observed, "pi"); !managed || file != "" {
		t.Fatalf("empty ProviderHome fell back to env/default home: %q managed=%v", file, managed)
	}
	wEmpty := httptest.NewRecorder()
	r.ServeHTTP(wEmpty, httptest.NewRequest(http.MethodGet, "/sessions/"+name+"/pi-transcript", nil))
	if wEmpty.Code != http.StatusOK || strings.Contains(wEmpty.Body.String(), "Wrong") || strings.Contains(wEmpty.Body.String(), "From bound ProviderHome") {
		t.Fatalf("managed Pi with empty ProviderHome leaked colliding transcript: %d %s", wEmpty.Code, wEmpty.Body.String())
	}
}
