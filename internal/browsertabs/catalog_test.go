package browsertabs

import (
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"sync"
	"testing"
)

func TestCapacityDefaultsMigrationAndValidation(t *testing.T) {
	var policies Policies
	if err := json.Unmarshal([]byte(`{"agent":{"sleepAfterSeconds":0},"human":{"closeAfterSeconds":60}}`), &policies); err != nil {
		t.Fatal(err)
	}
	if policies.Agent.MaxTabs != 20 || policies.Agent.SleepAfterSeconds != 0 || policies.Human.MaxTabs != 0 {
		t.Fatal("older settings lost defaults or explicit zero", policies)
	}
	root := t.TempDir()
	for _, limit := range []int{0, 8, 50, 1000, -1, 1001} {
		policies.Agent.MaxTabs = limit
		policies.Human.CloseAfterSeconds = 0
		valid := limit >= 0 && limit <= 1000
		if policies.Valid() != valid {
			t.Fatalf("capacity %d validation", limit)
		}
		data, _ := json.Marshal(map[string]Policies{"tabPolicies": policies})
		if err := os.WriteFile(filepath.Join(root, "browser-config.json"), data, 0600); err != nil {
			t.Fatal(err)
		}
		got := ReadPolicies(root)
		if valid && got.Agent.MaxTabs != limit || !valid && got.Agent.MaxTabs != 20 {
			t.Fatal("catalog read disagrees with saved configuration", got)
		}
	}
}

func TestOriginPersistenceProtectionAndStaleMaintenance(t *testing.T) {
	root := t.TempDir()
	apply := func(e Event) Result {
		t.Helper()
		e.BrowserID = "browser"
		r, err := Apply(root, e)
		if err != nil {
			t.Fatal(err)
		}
		return r
	}
	r := apply(Event{Action: "sync", Targets: []string{"old", "human"}})
	if r.Entries["old"].Origin != "agent" || r.Entries["old"].ExplicitOrigin || r.Policies.Human.CloseAfterSeconds != 0 {
		t.Fatal(r)
	}
	apply(Event{Action: "create", TargetID: "human", Origin: "human"})
	r = apply(Event{Action: "sync", Targets: []string{"old", "human"}})
	if r.Entries["human"].Origin != "human" || r.Entries["human"].CreatedBy != "human" || !r.Entries["human"].ExplicitOrigin {
		t.Fatal("lost human origin")
	}
	apply(Event{Action: "update", TargetID: "old", Origin: "human"})
	r = apply(Event{Action: "update", TargetID: "old", Origin: "agent"})
	if r.Entries["old"].CreatedBy != "agent" {
		t.Fatal("moving group rewrote original creator")
	}
	pinned := true
	apply(Event{Action: "update", TargetID: "old", Pinned: &pinned})
	if _, err := Apply(root, Event{Action: "maintain", BrowserID: "browser", TargetID: "old", Origin: "agent", Token: "close"}); err != ErrBusy {
		t.Fatal("pinned page was reserved", err)
	}
	pinned = false
	apply(Event{Action: "update", TargetID: "old", Pinned: &pinned})
	stamp := int64(1)
	if _, err := Apply(root, Event{Action: "maintain", BrowserID: "browser", TargetID: "old", Origin: "agent", Token: "close", LastUsedAt: &stamp}); err != ErrBusy {
		t.Fatal("stale idle snapshot accepted", err)
	}
	apply(Event{Action: "maintain", TargetID: "old", Origin: "agent", Token: "sleep"})
	if _, err := Apply(root, Event{Action: "update", BrowserID: "browser", TargetID: "old", Origin: "human"}); err != ErrBusy {
		t.Fatal("group change raced maintenance", err)
	}
	r = apply(Event{Action: "finish", TargetID: "old", Token: "sleep", Known: true, Sleeping: true})
	if !r.Entries["old"].Sleeping || len(r.Entries["old"].Busy) != 0 {
		t.Fatal(r)
	}
	r = apply(Event{Action: "touch", TargetID: "old"})
	if !r.Entries["old"].Sleeping {
		t.Fatal("touch must not clear Sleeping without an actual CDP wake")
	}
	apply(Event{Action: "start", TargetID: "old", Token: "action"})
	apply(Event{Action: "finish", TargetID: "old", Token: "action", Known: false})
	if _, err := Apply(root, Event{Action: "maintain", BrowserID: "browser", TargetID: "old", Origin: "agent", Token: "close"}); err != ErrBusy {
		t.Fatal("unknown action lost protection", err)
	}
	stat, _ := os.Stat(filepath.Join(root, "browser-tabs.json"))
	if stat.Mode().Perm() != 0600 {
		t.Fatal(stat.Mode())
	}
}

func TestConcurrentCatalogWritersPreserveEveryTab(t *testing.T) {
	root := t.TempDir()
	var group sync.WaitGroup
	for _, id := range []string{"one", "two", "three", "four"} {
		group.Add(1)
		go func(id string) {
			defer group.Done()
			if _, err := Apply(root, Event{Action: "create", BrowserID: "b", TargetID: id, Origin: "human"}); err != nil {
				t.Error(err)
			}
		}(id)
	}
	group.Wait()
	r, err := Apply(root, Event{Action: "sync", BrowserID: "b", Targets: []string{"one", "two", "three", "four"}})
	if err != nil || len(r.Entries) != 4 {
		t.Fatal(r, err)
	}
}

func TestControlBoundaryBlocksMutatingActionsAndAllowsReadOnly(t *testing.T) {
	root := t.TempDir()
	apply := func(e Event) Result {
		t.Helper()
		e.BrowserID = "browser"
		r, err := Apply(root, e)
		if err != nil {
			t.Fatalf("%s failed: %v", e.Action, err)
		}
		return r
	}

	apply(Event{Action: "create", TargetID: "tab1", Origin: "agent"})
	r := apply(Event{Action: "handoff", TargetID: "tab1", ControlReason: "captcha_challenge"})
	if r.Entries["tab1"].ControlState != "user_in_control" || r.Entries["tab1"].ControlReason != "captcha_challenge" {
		t.Fatalf("unexpected handoff state: %+v", r.Entries["tab1"])
	}

	// Mutating actions are blocked with CHROME_USER_IN_CONTROL:<reason>.
	if _, err := Apply(root, Event{Action: "start", BrowserID: "browser", TargetID: "tab1", Token: "tok1", Mutating: true}); err == nil || !errors.Is(err, ErrUserInControl) || err.Error() != "CHROME_USER_IN_CONTROL:captcha_challenge" {
		t.Fatalf("expected CHROME_USER_IN_CONTROL:captcha_challenge, got %v", err)
	}

	// Read-only actions (Mutating=false) remain allowed.
	apply(Event{Action: "start", TargetID: "tab1", Token: "read1", Mutating: false})
	apply(Event{Action: "finish", TargetID: "tab1", Token: "read1", Known: true})

	// Invalid control state or reason is rejected.
	if _, err := Apply(root, Event{Action: "handoff", BrowserID: "browser", TargetID: "tab1", ControlReason: "bogus"}); !errors.Is(err, ErrInvalid) {
		t.Fatalf("expected ErrInvalid for bad reason, got %v", err)
	}
	if _, err := Apply(root, Event{Action: "update", BrowserID: "browser", TargetID: "tab1", ControlState: "bogus"}); !errors.Is(err, ErrInvalid) {
		t.Fatalf("expected ErrInvalid for bad state, got %v", err)
	}

	// Takeover restores agent control and unblocks mutating actions.
	r = apply(Event{Action: "takeover", TargetID: "tab1"})
	if r.Entries["tab1"].ControlState != "agent" || r.Entries["tab1"].ControlReason != "" {
		t.Fatalf("unexpected takeover state: %+v", r.Entries["tab1"])
	}
	apply(Event{Action: "start", TargetID: "tab1", Token: "tok2", Mutating: true})
	apply(Event{Action: "finish", TargetID: "tab1", Token: "tok2", Known: true})

	// Update action can also toggle controlState (used by REST PATCH /api/browser/tabs/:id).
	r = apply(Event{Action: "update", TargetID: "tab1", ControlState: "user_in_control", ControlReason: "login_required"})
	if r.Entries["tab1"].ControlState != "user_in_control" || r.Entries["tab1"].ControlReason != "login_required" {
		t.Fatalf("unexpected update control state: %+v", r.Entries["tab1"])
	}
	r = apply(Event{Action: "update", TargetID: "tab1", ControlState: "agent"})
	if r.Entries["tab1"].ControlState != "agent" || r.Entries["tab1"].ControlReason != "" {
		t.Fatalf("expected controlReason cleared on agent restore: %+v", r.Entries["tab1"])
	}
}
