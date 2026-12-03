package agentexecution

import (
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/ybz21/Roami/internal/agent/execution/journal"
	"github.com/ybz21/Roami/internal/fsguard"
	runtime "github.com/ybz21/Roami/internal/terminal/tmux"
)

func TestOwnedSessionIDsReadsLegacyReceiptAndBinding(t *testing.T) {
	service := Service{Runtime: runtime.Runtime{DataDir: t.TempDir()}}
	for key, receipt := range map[string]Receipt{
		"legacy": {Session: "legacy-session", State: "launched"},
		"bound":  {Binding: &SessionBinding{ID: "bound-id", Name: "bound-name"}, State: "running"},
		"native": {State: "native_running"},
	} {
		dir, err := service.directory(key)
		if err != nil {
			t.Fatal(err)
		}
		if err := os.MkdirAll(dir, 0700); err != nil {
			t.Fatal(err)
		}
		if err := journal.Write(filepath.Join(dir, "receipt.json"), receipt); err != nil {
			t.Fatal(err)
		}
	}

	selection, err := service.directory("model-selection:fixture")
	if err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(selection, 0700); err != nil {
		t.Fatal(err)
	}
	if err := journal.Write(filepath.Join(selection, "receipt.json"), ClaudeModelSelection{SessionID: "selected-session"}); err != nil {
		t.Fatal(err)
	}

	ids, err := service.OwnedSessionIDs()
	if err != nil || len(ids) != 4 || !ids["legacy-session"] || !ids["bound-id"] || !ids["bound-name"] || !ids["selected-session"] {
		t.Fatalf("receipt ownership: %v, %v", ids, err)
	}
}

func TestOwnedSessionIDsAcceptsOnlyUninitializedLocalLayout(t *testing.T) {
	data, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	service := Service{Runtime: runtime.Runtime{HomeDir: data, DataDir: data}}
	if ids, err := service.OwnedSessionIDs(); err != nil || len(ids) != 0 {
		t.Fatalf("empty local instance: %v, %v", ids, err)
	}
	agents := filepath.Join(data, "agents")
	professional := filepath.Join(agents, "professional")
	if err := os.MkdirAll(professional, 0700); err != nil {
		t.Fatal(err)
	}
	info, err := os.Stat(data)
	if err != nil {
		t.Fatal(err)
	}
	ids, err := service.OwnedSessionIDs()
	_, _, identifiable := fsguard.FileIdentity(info)
	if len(ids) != 0 || (err == nil) != identifiable {
		t.Fatalf("local model configuration: %v, %v", ids, err)
	}
	custom := Service{Runtime: runtime.Runtime{HomeDir: t.TempDir(), DataDir: data}}
	if _, err := custom.OwnedSessionIDs(); err == nil {
		t.Fatal("custom data root without an execution directory was treated as uninitialized")
	}
	if err := os.Mkdir(filepath.Join(agents, "unrecognized"), 0700); err != nil {
		t.Fatal(err)
	}
	if _, err := service.OwnedSessionIDs(); err == nil {
		t.Fatal("unrecognized agent storage was treated as uninitialized")
	}
}

func TestOwnedSessionIDsFailsClosedForUnreadableOwnership(t *testing.T) {
	service := Service{Runtime: runtime.Runtime{DataDir: t.TempDir()}}
	dir, err := service.directory("unfinished")
	if err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(dir, 0700); err != nil {
		t.Fatal(err)
	}
	if _, err := service.OwnedSessionIDs(); err != nil {
		t.Fatalf("preflight directory has no durable execution: %v", err)
	}
	if err := journal.Write(filepath.Join(dir, "spec.json"), Spec{Key: "unfinished"}); err != nil {
		t.Fatal(err)
	}
	if _, err := service.OwnedSessionIDs(); err == nil {
		t.Fatal("journal without a receipt was treated as unowned")
	}
	if err := journal.Write(filepath.Join(dir, "receipt.json"), Receipt{State: "starting"}); err != nil {
		t.Fatal(err)
	}
	if _, err := service.OwnedSessionIDs(); err == nil {
		t.Fatal("uncertain launch was treated as unowned")
	}
	if err := os.Rename(service.executionsRoot(), filepath.Join(service.Runtime.DataDir, "offline")); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(filepath.Join(service.Runtime.DataDir, "missing"), service.executionsRoot()); err != nil {
		t.Fatal(err)
	}
	if _, err := service.OwnedSessionIDs(); err == nil {
		t.Fatal("unavailable execution root was treated as empty")
	}
}

func TestOwnedSessionIDsRejectsOfflineLinkedAgents(t *testing.T) {
	service := Service{Runtime: runtime.Runtime{DataDir: t.TempDir()}}
	offlineMount := t.TempDir()
	if err := os.Symlink(offlineMount, filepath.Join(service.Runtime.DataDir, "agents")); err != nil {
		t.Fatal(err)
	}
	if _, err := service.OwnedSessionIDs(); err == nil {
		t.Fatal("missing executions on a linked mount was treated as empty")
	}
}

func TestExecutionReceiptPublicationSharesMaintenanceLock(t *testing.T) {
	service := Service{Runtime: runtime.Runtime{DataDir: t.TempDir()}}
	dir, err := service.directory("publisher")
	if err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(dir, 0700); err != nil {
		t.Fatal(err)
	}
	release, err := service.LockReceiptPublication()
	if err != nil {
		t.Fatal(err)
	}
	defer release()
	started := make(chan struct{})
	done := make(chan error, 1)
	go func() {
		close(started)
		done <- service.writeExecutionReceipt(dir, Receipt{Session: "managed", State: "launched"})
	}()
	<-started
	select {
	case err := <-done:
		t.Fatalf("publication completed under the maintenance lock: %v", err)
	case <-time.After(50 * time.Millisecond):
	}
	if _, err := os.Stat(filepath.Join(dir, "receipt.json")); !os.IsNotExist(err) {
		t.Fatalf("receipt published before the maintenance lock was released: %v", err)
	}
	release()
	select {
	case err := <-done:
		if err != nil {
			t.Fatal(err)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("publisher did not finish after the maintenance lock was released")
	}
	if ids, err := service.OwnedSessionIDs(); err != nil || !ids["managed"] {
		t.Fatalf("published ownership: %v, %v", ids, err)
	}
}
