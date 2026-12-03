package agentexecution

import (
	"os"
	"path/filepath"
	"strconv"
	"testing"
	"time"

	"github.com/ybz21/Roami/internal/agent/execution/journal"
	execprocess "github.com/ybz21/Roami/internal/agent/execution/process"
	"github.com/ybz21/Roami/internal/agent/execution/record"
	agentlifecycle "github.com/ybz21/Roami/internal/agent/lifecycle"
	sessionbackend "github.com/ybz21/Roami/internal/session/backend"
)

func TestSessionProviderReadsExactLiveBindingWithoutCreatingState(t *testing.T) {
	dir := t.TempDir()
	pid := os.Getpid()
	token := execprocess.Token(pid)
	if token == "" {
		t.Skip("requires Linux process identity")
	}
	created := time.Now()
	process := "linux:" + strconv.Itoa(pid) + ":" + token
	binding := SessionBinding{
		Name: "native-fixture", ID: "native-fixture", NativeProcess: process,
		Created: strconv.FormatInt(created.UnixNano(), 10), Server: "test-host", Pane: "p-1", PID: pid,
		Directory: dir, HostProof: agentlifecycle.HostProof(), DirectoryProof: agentlifecycle.DirectoryProof(dir),
	}
	observed := sessionbackend.SessionState{
		SessionID: binding.ID, CreatedAt: created, Cwd: dir, HostInstanceID: binding.Server,
		ActivePaneID: binding.Pane, Status: sessionbackend.StatusAlive,
		PaneProcesses: []sessionbackend.PaneProcess{{PaneID: binding.Pane, PID: pid, ProcessID: process}},
	}
	path := filepath.Join(dir, "agents", "session-lifecycle", binding.ResourceID(), "state.json")
	if id, managed, err := agentlifecycle.SessionProvider(dir, observed, "codex"); err != nil || managed || id != "" {
		t.Fatalf("unmanaged: %q %v %v", id, managed, err)
	}
	if id, managed, err := agentlifecycle.SessionTranscriptProvider(dir, observed, "codex"); err != nil || managed || id != "" {
		t.Fatalf("unmanaged transcript: %q %v %v", id, managed, err)
	}
	if _, err := os.Stat(filepath.Dir(path)); !os.IsNotExist(err) {
		t.Fatalf("read created lifecycle directory: %v", err)
	}
	if err := os.MkdirAll(filepath.Dir(path), 0700); err != nil {
		t.Fatal(err)
	}
	binding.Processes = map[int]string{binding.PID: execprocess.Token(binding.PID)}
	binding.ProviderID = "11111111-1111-4111-8111-111111111111"
	state := record.Lifecycle{Binding: binding, Executor: "codex", State: "idle"}
	if err := journal.Write(path, state); err != nil {
		t.Fatal(err)
	}
	before, _ := os.ReadFile(path)
	if id, managed, err := agentlifecycle.SessionProvider(dir, observed, "codex"); err != nil || !managed || id != binding.ProviderID {
		t.Fatalf("bound: %q %v %v", id, managed, err)
	}
	after, _ := os.ReadFile(path)
	if string(before) != string(after) {
		t.Fatal("reader changed lifecycle")
	}
	for _, mismatch := range []string{"executor", "pid", "directory", "host", "process", "missing proof", "unknown"} {
		t.Run(mismatch, func(t *testing.T) {
			changed := state
			switch mismatch {
			case "executor":
				changed.Executor = "claude"
			case "pid":
				changed.Binding.PID++
			case "directory":
				changed.Binding.Directory = t.TempDir()
			case "host":
				changed.Binding.HostProof = "foreign"
			case "process":
				changed.Binding.Processes = map[int]string{binding.PID: "recycled"}
			case "missing proof":
				changed.Binding.HostProof = ""
			case "unknown":
				changed.State = "unknown"
			}
			if err := journal.Write(path, changed); err != nil {
				t.Fatal(err)
			}
			if id, managed, err := agentlifecycle.SessionProvider(dir, observed, "codex"); err == nil || !managed || id != "" {
				t.Fatalf("mismatch accepted: %q %v %v", id, managed, err)
			}
			before, err := os.ReadFile(path)
			if err != nil {
				t.Fatal(err)
			}
			id, managed, err := agentlifecycle.SessionTranscriptProvider(dir, observed, "codex")
			if mismatch == "unknown" {
				if err != nil || !managed || id != binding.ProviderID {
					t.Fatalf("uncertain execution hid verified history: %q %v %v", id, managed, err)
				}
			} else if err == nil || !managed || id != "" {
				t.Fatalf("transcript identity mismatch accepted: %q %v %v", id, managed, err)
			}
			after, err := os.ReadFile(path)
			if err != nil || string(before) != string(after) {
				t.Fatalf("transcript reader changed lifecycle: %v", err)
			}
		})
	}
}
