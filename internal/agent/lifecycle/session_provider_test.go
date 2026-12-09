//go:build linux

package agentlifecycle

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strconv"
	"testing"
	"time"

	sessionbackend "github.com/ybz21/Roami/internal/session/backend"
)

func TestSessionTranscriptProviderDistinguishesUnboundRecoveryFromIdentityMismatch(t *testing.T) {
	root := t.TempDir()
	dir, err := filepath.EvalSymlinks(root)
	if err != nil {
		t.Fatal(err)
	}
	const pane, host, session = "p-1", "host-1", "exec-recovered"
	const pid, token = 420, "9876543"
	process := "linux:" + strconv.Itoa(pid) + ":" + token
	created := time.Now()
	observed := sessionbackend.SessionState{
		SessionID: session, HostInstanceID: host, CreatedAt: created, Cwd: dir,
		Status: sessionbackend.StatusAlive, ActivePaneID: pane,
		PaneProcesses: []sessionbackend.PaneProcess{{PaneID: pane, PID: pid, ProcessID: process}},
	}
	binding := providerBinding{
		Name: session, NativeProcess: process, Created: strconv.FormatInt(created.UnixNano(), 10), Server: host, Pane: pane,
		PID: pid, Directory: dir, HostProof: HostProof(), DirectoryProof: DirectoryProof(dir), Processes: map[int]string{pid: token},
	}
	path := filepath.Join(root, "agents", "session-lifecycle", SessionResourceID(session, process, binding.Created, host, pane), "state.json")
	if err := os.MkdirAll(filepath.Dir(path), 0700); err != nil {
		t.Fatal(err)
	}
	write := func(b providerBinding) {
		t.Helper()
		raw, err := json.Marshal(map[string]any{"executor": "claude", "state": "unknown", "binding": b})
		if err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, raw, 0600); err != nil {
			t.Fatal(err)
		}
	}
	if got, managed, err := SessionTranscriptProvider(root, observed, "claude"); got != "" || managed || err != nil {
		t.Fatalf("missing record: %q %v %v", got, managed, err)
	}
	write(binding)
	if got, managed, err := SessionTranscriptProvider(root, observed, "claude"); got != "" || !managed || err != nil {
		t.Fatalf("recovery awaiting provider binding: %q %v %v", got, managed, err)
	}
	if _, _, err := SessionProvider(root, observed, "claude"); err == nil {
		t.Fatal("unbound recovery became ready for execution")
	}
	binding.ProviderID = "11111111-1111-4111-8111-111111111111"
	write(binding)
	if got, managed, err := SessionTranscriptProvider(root, observed, "claude"); got != binding.ProviderID || !managed || err != nil {
		t.Fatalf("history should be readable after binding: %q %v %v", got, managed, err)
	}
	providerHome, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	binding.ProviderHome = providerHome
	binding.ProviderHomeProof = DirectoryProof(providerHome)
	write(binding)
	if tb, managed, err := SessionTranscriptBinding(root, observed, "claude"); err != nil || !managed || tb.ProviderID != binding.ProviderID || tb.ProviderHome != providerHome {
		t.Fatalf("verified providerHome binding = %+v %v %v", tb, managed, err)
	}
	binding.ProviderHomeProof = "tampered-proof"
	write(binding)
	if tb, managed, err := SessionTranscriptBinding(root, observed, "claude"); err == nil || !managed || tb.ProviderID != "" {
		t.Fatalf("tampered providerHomeProof was accepted: %+v %v %v", tb, managed, err)
	}
	binding.ProviderHome, binding.ProviderHomeProof = "", ""
	binding.Processes = map[int]string{pid: "reused-pid"}
	write(binding)
	if got, managed, err := SessionTranscriptProvider(root, observed, "claude"); got != "" || !managed || err == nil {
		t.Fatalf("stale process was accepted: %q %v %v", got, managed, err)
	}

	// Managed Pi must require a non-empty, proof-verified ProviderHome and never accept empty ProviderHome.
	writePi := func(b providerBinding) {
		t.Helper()
		raw, err := json.Marshal(map[string]any{"executor": "pi", "state": "idle", "binding": b})
		if err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, raw, 0600); err != nil {
			t.Fatal(err)
		}
	}
	binding.Processes = map[int]string{pid: token}
	binding.ProviderID = "pi-session-1"
	binding.ProviderHome, binding.ProviderHomeProof = "", ""
	writePi(binding)
	if tb, managed, err := SessionTranscriptBinding(root, observed, "pi"); err == nil || !managed || tb.ProviderID != "" {
		t.Fatalf("managed pi with empty ProviderHome was accepted: %+v %v %v", tb, managed, err)
	}
	binding.ProviderHome = providerHome
	binding.ProviderHomeProof = DirectoryProof(providerHome)
	writePi(binding)
	if tb, managed, err := SessionTranscriptBinding(root, observed, "pi"); err != nil || !managed || tb.ProviderID != binding.ProviderID || tb.ProviderHome != providerHome {
		t.Fatalf("managed pi with verified ProviderHome failed: %+v %v %v", tb, managed, err)
	}
}
