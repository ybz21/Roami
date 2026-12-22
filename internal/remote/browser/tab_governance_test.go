package browser

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/gorilla/websocket"
	"github.com/ybz21/Roami/internal/browsertabs"
)

func TestLoadTabGovernanceConfigOverrides(t *testing.T) {
	env := map[string]string{
		"ROAMI_CHROME_TAB_PATROL_SECONDS":     "45",
		"ROAMI_CHROME_IDLE_SLEEP_SECONDS":     "900",
		"ROAMI_CHROME_IDLE_CLOSE_SECONDS":     "1200",
		"ROAMI_CHROME_MAX_IDLE_RENDERERS":     "4",
		"ROAMI_CHROME_BLANK_TAB_IDLE_SECONDS": "90",
	}
	cfg := loadTabGovernanceConfig(func(k string) string { return env[k] })
	if cfg.PatrolInterval != 45*time.Second {
		t.Fatalf("patrol interval = %v, want 45s", cfg.PatrolInterval)
	}
	if cfg.IdleSleepOverride != 900 || cfg.IdleCloseOverride != 1200 || !cfg.IdleCloseSet {
		t.Fatalf("unexpected overrides: %+v", cfg)
	}
	if cfg.MaxIdleRenderers != 4 || cfg.BlankIdleSeconds != 90 {
		t.Fatalf("unexpected limits: %+v", cfg)
	}

	humanPolicy := effectivePolicyForOrigin(browsertabs.Defaults(), "human", cfg)
	if humanPolicy.SleepAfterSeconds != 900 || humanPolicy.CloseAfterSeconds != 0 {
		t.Fatalf("human policy should honor sleep override without auto-closing: %+v", humanPolicy)
	}
	agentPolicy := effectivePolicyForOrigin(browsertabs.Defaults(), "agent", cfg)
	if agentPolicy.SleepAfterSeconds != 120 || agentPolicy.CloseAfterSeconds != 1200 {
		t.Fatalf("agent policy mismatch: %+v", agentPolicy)
	}
}

func TestPlanTabGovernanceProtectsActivePinnedMirroredAndBusyTabs(t *testing.T) {
	now := time.Unix(1_700_000_000, 0)
	staleMs := now.Add(-40 * time.Minute).UnixMilli()
	recentMs := now.Add(-30 * time.Second).UnixMilli()

	pages := []target{
		{ID: "front-order", URL: "https://example.com/active"},
		{ID: "front-tracked", URL: "https://example.com/tracked"},
		{ID: "mirrored", URL: "https://example.com/mirrored"},
		{ID: "pinned", URL: "https://example.com/pinned"},
		{ID: "busy", URL: "https://example.com/busy"},
		{ID: "human-idle", URL: "https://mail.example.com"},
		{ID: "agent-sleep", URL: "https://docs.example.com"},
		{ID: "agent-close", URL: "https://old.example.com"},
		{ID: "blank-idle", URL: "about:blank"},
		{ID: "observed-chrome", URL: "https://user-opened-in-chrome.example.com"},
		{ID: "observed-blank", URL: "about:blank"},
		{ID: "agent-recent", URL: "https://fresh.example.com"},
	}
	entries := map[string]browsertabs.Entry{
		"front-order":     {Origin: "agent", ExplicitOrigin: true, LastUsedAt: staleMs},
		"front-tracked":   {Origin: "agent", ExplicitOrigin: true, LastUsedAt: staleMs},
		"mirrored":        {Origin: "agent", ExplicitOrigin: true, LastUsedAt: staleMs},
		"pinned":          {Origin: "agent", ExplicitOrigin: true, Pinned: true, LastUsedAt: staleMs},
		"busy":            {Origin: "agent", ExplicitOrigin: true, LastUsedAt: staleMs, Busy: map[string]string{"op1": "start"}},
		"human-idle":      {Origin: "human", ExplicitOrigin: true, LastUsedAt: staleMs},
		"agent-sleep":     {Origin: "agent", ExplicitOrigin: true, LastUsedAt: now.Add(-5 * time.Minute).UnixMilli()},
		"agent-close":     {Origin: "agent", ExplicitOrigin: true, LastUsedAt: now.Add(-15 * time.Minute).UnixMilli()},
		"blank-idle":      {Origin: "agent", ExplicitOrigin: true, LastUsedAt: now.Add(-3 * time.Minute).UnixMilli()},
		"observed-chrome": {Origin: "agent", ExplicitOrigin: false, LastUsedAt: staleMs},
		"observed-blank":  {Origin: "agent", ExplicitOrigin: false, LastUsedAt: staleMs},
		"agent-recent":    {Origin: "agent", ExplicitOrigin: true, LastUsedAt: recentMs},
	}

	cfg := loadTabGovernanceConfig(func(string) string { return "" })
	actions := planTabGovernance(
		pages,
		entries,
		browsertabs.Defaults(),
		"front-tracked",
		map[string]bool{"mirrored": true},
		now,
		cfg,
	)

	got := map[string]tabGovernanceAction{}
	for _, a := range actions {
		got[a.Target.ID] = a
	}

	for _, protected := range []string{"front-order", "front-tracked", "mirrored", "pinned", "busy", "agent-recent"} {
		if _, touched := got[protected]; touched {
			t.Fatalf("protected tab %q must not be touched, got %+v", protected, got[protected])
		}
	}
	if got["human-idle"].Kind != tabActionSleep || got["human-idle"].Reason != "idle_sleep" {
		t.Fatalf("human-idle should sleep, got %+v", got["human-idle"])
	}
	if got["agent-sleep"].Kind != tabActionSleep {
		t.Fatalf("agent-sleep should sleep, got %+v", got["agent-sleep"])
	}
	if got["agent-close"].Kind != tabActionClose || got["agent-close"].Reason != "idle_close" {
		t.Fatalf("agent-close should close, got %+v", got["agent-close"])
	}
	if got["blank-idle"].Kind != tabActionClose || got["blank-idle"].Reason != "idle_blank" {
		t.Fatalf("blank-idle should close, got %+v", got["blank-idle"])
	}
	if got["observed-chrome"].Kind != tabActionSleep {
		t.Fatalf("observed-chrome (ExplicitOrigin=false) must only sleep, never close, got %+v", got["observed-chrome"])
	}
	if got["observed-blank"].Kind != tabActionSleep {
		t.Fatalf("observed-blank (ExplicitOrigin=false) must only sleep, never close, got %+v", got["observed-blank"])
	}
}

func TestPlanTabGovernanceCapsAwakeIdleRenderers(t *testing.T) {
	now := time.Unix(1_700_000_000, 0)
	pages := []target{
		{ID: "active", URL: "https://example.com/0"},
		{ID: "bg-1", URL: "https://example.com/1"},
		{ID: "bg-2", URL: "https://example.com/2"},
		{ID: "bg-3", URL: "https://example.com/3"},
		{ID: "bg-4", URL: "https://example.com/4"},
	}
	// All human tabs are under 30m sleep threshold, but 4 awake background tabs exceed MaxIdleRenderers=2.
	entries := map[string]browsertabs.Entry{
		"active": {Origin: "human", LastUsedAt: now.Add(-10 * time.Minute).UnixMilli()},
		"bg-1":   {Origin: "human", LastUsedAt: now.Add(-10 * time.Minute).UnixMilli()},
		"bg-2":   {Origin: "human", LastUsedAt: now.Add(-8 * time.Minute).UnixMilli()},
		"bg-3":   {Origin: "human", LastUsedAt: now.Add(-4 * time.Minute).UnixMilli()},
		"bg-4":   {Origin: "human", LastUsedAt: now.Add(-2 * time.Minute).UnixMilli()},
	}
	cfg := loadTabGovernanceConfig(func(k string) string {
		if k == "ROAMI_CHROME_MAX_IDLE_RENDERERS" {
			return "2"
		}
		return ""
	})
	actions := planTabGovernance(pages, entries, browsertabs.Defaults(), "active", nil, now, cfg)
	if len(actions) != 2 {
		t.Fatalf("expected 2 tabs frozen by renderer cap, got %d: %+v", len(actions), actions)
	}
	if actions[0].Target.ID != "bg-1" || actions[1].Target.ID != "bg-2" {
		t.Fatalf("expected oldest idle tabs bg-1, bg-2 to sleep first, got %+v", actions)
	}
	if actions[0].Reason != "renderer_cap" || actions[1].Reason != "renderer_cap" {
		t.Fatalf("expected renderer_cap reason, got %+v", actions)
	}
}

func TestReconcileIdleTabsWithRealCatalogAndSafetyChecks(t *testing.T) {
	root := t.TempDir()
	browserID := "browser-gov-1"

	apply := func(e browsertabs.Event) (browsertabs.Result, error) {
		e.BrowserID = browserID
		return browsertabs.Apply(root, e)
	}
	for _, spec := range []struct {
		id     string
		origin string
	}{
		{"active", "human"},
		{"human-safe", "human"},
		{"human-dirty", "human"},
		{"agent-expired", "agent"},
	} {
		if _, err := apply(browsertabs.Event{Action: "create", TargetID: spec.id, Origin: spec.origin}); err != nil {
			t.Fatal(err)
		}
	}

	pages := []target{
		{ID: "active", URL: "https://app.example.com"},
		{ID: "human-safe", URL: "https://docs.example.com"},
		{ID: "human-dirty", URL: "https://form.example.com"},
		{ID: "agent-expired", URL: "https://scrape.example.com"},
	}
	var slept, closed []string
	futureNow := time.Now().Add(45 * time.Minute)

	summary := reconcileIdleTabsWithOps(context.Background(), pages, tabGovernanceOps{
		identity: func() (string, error) { return browserID, nil },
		catalog:  func(e browsertabs.Event) (browsertabs.Result, error) { return browsertabs.Apply(root, e) },
		safe: func(_ context.Context, page target) bool {
			return page.ID != "human-dirty"
		},
		sleep: func(_ context.Context, page target) error {
			slept = append(slept, page.ID)
			return nil
		},
		closeTab: func(_ context.Context, id string) error {
			closed = append(closed, id)
			return nil
		},
		frontID:  func() string { return "active" },
		mirrored: func() map[string]bool { return nil },
		now:      func() time.Time { return futureNow },
		getenv:   func(string) string { return "" },
	})

	if summary.Slept != 1 || summary.Closed != 1 || summary.Skipped != 1 {
		t.Fatalf("unexpected summary: %+v", summary)
	}
	if len(slept) != 1 || slept[0] != "human-safe" {
		t.Fatalf("slept = %v, want [human-safe]", slept)
	}
	if len(closed) != 1 || closed[0] != "agent-expired" {
		t.Fatalf("closed = %v, want [agent-expired]", closed)
	}

	// Verify catalog updated Sleeping=true on human-safe and released all maintenance locks.
	res, err := apply(browsertabs.Event{Action: "sync", Targets: []string{"active", "human-safe", "human-dirty"}})
	if err != nil {
		t.Fatal(err)
	}
	if !res.Entries["human-safe"].Sleeping {
		t.Fatalf("human-safe should be marked sleeping in catalog")
	}
	if res.Entries["human-dirty"].Sleeping {
		t.Fatalf("human-dirty failed safety check and must not be marked sleeping")
	}
	for id, entry := range res.Entries {
		if len(entry.Busy) != 0 {
			t.Fatalf("tab %q leaked maintenance lock: %+v", id, entry.Busy)
		}
	}
}

func TestCDPPageMaintenanceSafeAndSleep(t *testing.T) {
	var mu sync.Mutex
	var methods []string
	var evalResult any = true

	upgrader := websocket.Upgrader{CheckOrigin: func(*http.Request) bool { return true }}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		ws, err := upgrader.Upgrade(w, r, nil)
		if err != nil {
			return
		}
		defer ws.Close()
		for {
			_, data, err := ws.ReadMessage()
			if err != nil {
				return
			}
			var req struct {
				ID     int            `json:"id"`
				Method string         `json:"method"`
				Params map[string]any `json:"params"`
			}
			if json.Unmarshal(data, &req) != nil {
				return
			}
			mu.Lock()
			methods = append(methods, req.Method)
			val := evalResult
			mu.Unlock()

			switch req.Method {
			case "Runtime.evaluate":
				_ = ws.WriteJSON(map[string]any{
					"id":     req.ID,
					"result": map[string]any{"result": map[string]any{"value": val}},
				})
			case "Memory.forciblyPurgeJavaScriptMemory":
				// Simulate unsupported method error to ensure sleep still proceeds to freeze.
				_ = ws.WriteJSON(map[string]any{
					"id":    req.ID,
					"error": map[string]any{"message": "not supported"},
				})
			case "Page.setWebLifecycleState":
				if req.Params["state"] != "frozen" {
					_ = ws.WriteJSON(map[string]any{"id": req.ID, "error": map[string]any{"message": "bad state"}})
					continue
				}
				_ = ws.WriteJSON(map[string]any{"id": req.ID, "result": map[string]any{}})
			}
		}
	}))
	defer srv.Close()

	wsURL := "ws" + strings.TrimPrefix(srv.URL, "http")
	page := target{ID: "t1", WebSocketDebuggerURL: wsURL}

	if !pageMaintenanceSafeCDP(context.Background(), page) {
		t.Fatal("expected pageMaintenanceSafeCDP to return true")
	}
	mu.Lock()
	evalResult = false
	mu.Unlock()
	if pageMaintenanceSafeCDP(context.Background(), page) {
		t.Fatal("expected pageMaintenanceSafeCDP to return false when page reports unsafe")
	}

	if err := sleepTabCDP(context.Background(), page); err != nil {
		t.Fatalf("sleepTabCDP failed: %v", err)
	}

	mu.Lock()
	gotMethods := append([]string(nil), methods...)
	mu.Unlock()
	joined := strings.Join(gotMethods, ",")
	if !strings.Contains(joined, "Memory.forciblyPurgeJavaScriptMemory,Page.setWebLifecycleState") {
		t.Fatalf("expected purge + freeze CDP calls, got %v", gotMethods)
	}
}

func TestTouchDoesNotClearSleepingAndEnsureAwakeWakesFrozenTab(t *testing.T) {
	root := t.TempDir()
	browserID := "browser-wake-test"

	cfgStore.mu.Lock()
	origFile := cfgStore.file
	cfgStore.file = root + "/browser-config.json"
	cfgStore.mu.Unlock()
	defer func() {
		cfgStore.mu.Lock()
		cfgStore.file = origFile
		cfgStore.mu.Unlock()
	}()

	origIdentity, origCatalog, origWake := tabIdentityFunc, tabCatalogFunc, tabWakeFunc
	defer func() {
		tabIdentityFunc, tabCatalogFunc, tabWakeFunc = origIdentity, origCatalog, origWake
	}()

	tabIdentityFunc = func() (string, error) { return browserID, nil }
	tabCatalogFunc = func(e browsertabs.Event) (browsertabs.Result, error) {
		return browsertabs.Apply(root, e)
	}
	var woken []string
	tabWakeFunc = func(id string) error {
		woken = append(woken, id)
		// Simulate wakeTab's withTab start/finish clearing Sleeping after CDP wake.
		_, err := browsertabs.Apply(root, browsertabs.Event{Action: "start", BrowserID: browserID, TargetID: id, Token: "wake-1"})
		if err != nil {
			return err
		}
		_, err = browsertabs.Apply(root, browsertabs.Event{Action: "finish", BrowserID: browserID, TargetID: id, Token: "wake-1", Known: true})
		return err
	}

	if _, err := browsertabs.Apply(root, browsertabs.Event{Action: "create", BrowserID: browserID, TargetID: "frozen-tab", Origin: "human"}); err != nil {
		t.Fatal(err)
	}
	if _, err := browsertabs.Apply(root, browsertabs.Event{Action: "maintain", BrowserID: browserID, TargetID: "frozen-tab", Origin: "human", Token: "m1"}); err != nil {
		t.Fatal(err)
	}
	if _, err := browsertabs.Apply(root, browsertabs.Event{Action: "finish", BrowserID: browserID, TargetID: "frozen-tab", Token: "m1", Known: true, Sleeping: true}); err != nil {
		t.Fatal(err)
	}

	// Plain touch must NOT clear Sleeping or wake.
	touchTabActivity("frozen-tab", true)
	res, err := browsertabs.Apply(root, browsertabs.Event{Action: "sync", BrowserID: browserID, Targets: []string{"frozen-tab"}})
	if err != nil {
		t.Fatal(err)
	}
	if !res.Entries["frozen-tab"].Sleeping || len(woken) != 0 {
		t.Fatalf("touchTabActivity must preserve Sleeping=true without waking; sleeping=%v woken=%v", res.Entries["frozen-tab"].Sleeping, woken)
	}

	// Switching to a frozen tab must wake it via CDP and clear Sleeping.
	ensureTabAwakeAndTouch("frozen-tab", false)
	res, err = browsertabs.Apply(root, browsertabs.Event{Action: "sync", BrowserID: browserID, Targets: []string{"frozen-tab"}})
	if err != nil {
		t.Fatal(err)
	}
	if res.Entries["frozen-tab"].Sleeping || len(woken) != 1 || woken[0] != "frozen-tab" {
		t.Fatalf("ensureTabAwakeAndTouch should wake frozen-tab and clear Sleeping; sleeping=%v woken=%v", res.Entries["frozen-tab"].Sleeping, woken)
	}
}

func TestRegisterScreencastTargetCleansUpLastTouchedOnRelease(t *testing.T) {
	id := "sc-cleanup-tab"
	screencastTargets.mu.Lock()
	screencastTargets.lastTouched[id] = time.Now()
	screencastTargets.mu.Unlock()

	unreg1 := registerScreencastTarget(id)
	unreg2 := registerScreencastTarget(id)
	unreg1()
	screencastTargets.mu.Lock()
	stillPresent := !screencastTargets.lastTouched[id].IsZero()
	count := screencastTargets.counts[id]
	screencastTargets.mu.Unlock()
	if !stillPresent || count != 1 {
		t.Fatalf("expected refcount=1 and lastTouched retained while mirrored; count=%d present=%v", count, stillPresent)
	}

	unreg2()
	screencastTargets.mu.Lock()
	_, hasCount := screencastTargets.counts[id]
	_, hasTouched := screencastTargets.lastTouched[id]
	screencastTargets.mu.Unlock()
	if hasCount || hasTouched {
		t.Fatalf("expected counts and lastTouched cleaned up after last release; hasCount=%v hasTouched=%v", hasCount, hasTouched)
	}
}

func TestReconcileIdleTabsSkipsWhenMaintainLockContested(t *testing.T) {
	root := t.TempDir()
	browserID := "browser-busy-test"
	if _, err := browsertabs.Apply(root, browsertabs.Event{Action: "create", BrowserID: browserID, TargetID: "active", Origin: "human"}); err != nil {
		t.Fatal(err)
	}
	if _, err := browsertabs.Apply(root, browsertabs.Event{Action: "create", BrowserID: browserID, TargetID: "contended", Origin: "agent"}); err != nil {
		t.Fatal(err)
	}

	pages := []target{
		{ID: "active", URL: "https://app.example.com"},
		{ID: "contended", URL: "https://worker.example.com"},
	}
	called := 0
	summary := reconcileIdleTabsWithOps(context.Background(), pages, tabGovernanceOps{
		identity: func() (string, error) { return browserID, nil },
		catalog: func(e browsertabs.Event) (browsertabs.Result, error) {
			if e.Action == "maintain" && e.TargetID == "contended" {
				return browsertabs.Result{}, browsertabs.ErrBusy
			}
			return browsertabs.Apply(root, e)
		},
		safe: func(context.Context, target) bool {
			called++
			return true
		},
		sleep: func(context.Context, target) error {
			called++
			return nil
		},
		closeTab: func(context.Context, string) error {
			called++
			return nil
		},
		frontID:  func() string { return "active" },
		mirrored: func() map[string]bool { return nil },
		now:      func() time.Time { return time.Now().Add(30 * time.Minute) },
		getenv:   func(string) string { return "" },
	})
	if summary.Skipped != 1 || summary.Slept != 0 || summary.Closed != 0 || called != 0 {
		t.Fatalf("expected contended tab skipped without CDP calls; summary=%+v called=%d", summary, called)
	}
}

func TestEnsureTabAwakeAndTouchRetriesAfterTransientFailure(t *testing.T) {
	root := t.TempDir()
	browserID := "browser-retry-wake"

	cfgStore.mu.Lock()
	origFile := cfgStore.file
	cfgStore.file = root + "/browser-config.json"
	cfgStore.mu.Unlock()
	defer func() {
		cfgStore.mu.Lock()
		cfgStore.file = origFile
		cfgStore.mu.Unlock()
	}()

	origIdentity, origCatalog, origWake := tabIdentityFunc, tabCatalogFunc, tabWakeFunc
	defer func() {
		tabIdentityFunc, tabCatalogFunc, tabWakeFunc = origIdentity, origCatalog, origWake
	}()

	tabIdentityFunc = func() (string, error) { return browserID, nil }
	tabCatalogFunc = func(e browsertabs.Event) (browsertabs.Result, error) {
		return browsertabs.Apply(root, e)
	}

	attempts := 0
	tabWakeFunc = func(id string) error {
		attempts++
		if attempts == 1 {
			return context.DeadlineExceeded
		}
		_, err := browsertabs.Apply(root, browsertabs.Event{Action: "start", BrowserID: browserID, TargetID: id, Token: "wake-retry"})
		if err != nil {
			return err
		}
		_, err = browsertabs.Apply(root, browsertabs.Event{Action: "finish", BrowserID: browserID, TargetID: id, Token: "wake-retry", Known: true})
		return err
	}

	if _, err := browsertabs.Apply(root, browsertabs.Event{Action: "create", BrowserID: browserID, TargetID: "t-retry", Origin: "human"}); err != nil {
		t.Fatal(err)
	}
	if _, err := browsertabs.Apply(root, browsertabs.Event{Action: "maintain", BrowserID: browserID, TargetID: "t-retry", Origin: "human", Token: "m-sleep"}); err != nil {
		t.Fatal(err)
	}
	if _, err := browsertabs.Apply(root, browsertabs.Event{Action: "finish", BrowserID: browserID, TargetID: "t-retry", Token: "m-sleep", Known: true, Sleeping: true}); err != nil {
		t.Fatal(err)
	}

	if ensureTabAwakeAndTouch("t-retry", false) {
		t.Fatal("first wake attempt failed, expected ensureTabAwakeAndTouch to return false")
	}
	res, err := browsertabs.Apply(root, browsertabs.Event{Action: "sync", BrowserID: browserID, Targets: []string{"t-retry"}})
	if err != nil || !res.Entries["t-retry"].Sleeping {
		t.Fatalf("tab should remain Sleeping=true after failed wake; err=%v sleeping=%v", err, res.Entries["t-retry"].Sleeping)
	}

	if !ensureTabAwakeAndTouch("t-retry", false) {
		t.Fatal("second wake attempt should succeed and return true")
	}
	res, err = browsertabs.Apply(root, browsertabs.Event{Action: "sync", BrowserID: browserID, Targets: []string{"t-retry"}})
	if err != nil || res.Entries["t-retry"].Sleeping || attempts != 2 {
		t.Fatalf("expected awake after retry; err=%v sleeping=%v attempts=%d", err, res.Entries["t-retry"].Sleeping, attempts)
	}
}

func TestWithTabWakeFailureReleasesBusySlotWithoutClearingSleeping(t *testing.T) {
	root := t.TempDir()
	browserID := "browser-abort-test"

	upgrader := websocket.Upgrader{CheckOrigin: func(*http.Request) bool { return true }}
	var srv *httptest.Server
	srv = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/json/version":
			wsBase := "ws" + strings.TrimPrefix(srv.URL, "http")
			_ = json.NewEncoder(w).Encode(map[string]string{
				"webSocketDebuggerUrl": wsBase + "/devtools/browser/" + browserID,
			})
		case "/json":
			wsBase := "ws" + strings.TrimPrefix(srv.URL, "http")
			_ = json.NewEncoder(w).Encode([]target{{
				ID:                   "t-fail",
				Type:                 "page",
				URL:                  "https://example.com",
				WebSocketDebuggerURL: wsBase + "/devtools/page/t-fail",
			}})
		case "/devtools/page/t-fail":
			ws, err := upgrader.Upgrade(w, r, nil)
			if err != nil {
				return
			}
			defer ws.Close()
			for {
				_, data, err := ws.ReadMessage()
				if err != nil {
					return
				}
				var req struct {
					ID     int    `json:"id"`
					Method string `json:"method"`
				}
				if json.Unmarshal(data, &req) != nil {
					return
				}
				_ = ws.WriteJSON(map[string]any{
					"id":    req.ID,
					"error": map[string]any{"message": "transient wake error"},
				})
			}
		}
	}))
	defer srv.Close()

	origCDP := cdpAddress()
	setCDPAddress(srv.URL)
	defer setCDPAddress(origCDP)

	cfgStore.mu.Lock()
	origFile := cfgStore.file
	cfgStore.file = root + "/browser-config.json"
	cfgStore.mu.Unlock()
	defer func() {
		cfgStore.mu.Lock()
		cfgStore.file = origFile
		cfgStore.mu.Unlock()
	}()

	if _, err := browsertabs.Apply(root, browsertabs.Event{Action: "create", BrowserID: browserID, TargetID: "t-fail", Origin: "human"}); err != nil {
		t.Fatal(err)
	}
	if _, err := browsertabs.Apply(root, browsertabs.Event{Action: "maintain", BrowserID: browserID, TargetID: "t-fail", Origin: "human", Token: "m1"}); err != nil {
		t.Fatal(err)
	}
	if _, err := browsertabs.Apply(root, browsertabs.Event{Action: "finish", BrowserID: browserID, TargetID: "t-fail", Token: "m1", Known: true, Sleeping: true}); err != nil {
		t.Fatal(err)
	}

	if err := wakeTab("t-fail"); err == nil {
		t.Fatal("expected wakeTab to return CDP error")
	}

	res, err := browsertabs.Apply(root, browsertabs.Event{Action: "sync", BrowserID: browserID, Targets: []string{"t-fail"}})
	if err != nil {
		t.Fatal(err)
	}
	entry := res.Entries["t-fail"]
	if len(entry.Busy) != 0 {
		t.Fatalf("failed wakeTab leaked Busy lock: %+v", entry.Busy)
	}
	if !entry.Sleeping {
		t.Fatalf("failed wakeTab must not clear Sleeping")
	}
}

func TestWakeTabSendsSingleActiveCallWhenConfigured(t *testing.T) {
	root := t.TempDir()
	browserID := "browser-single-wake"

	var mu sync.Mutex
	activeCalls := 0
	upgrader := websocket.Upgrader{CheckOrigin: func(*http.Request) bool { return true }}
	var srv *httptest.Server
	srv = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/json/version":
			wsBase := "ws" + strings.TrimPrefix(srv.URL, "http")
			_ = json.NewEncoder(w).Encode(map[string]string{
				"webSocketDebuggerUrl": wsBase + "/devtools/browser/" + browserID,
			})
		case "/json":
			wsBase := "ws" + strings.TrimPrefix(srv.URL, "http")
			_ = json.NewEncoder(w).Encode([]target{{
				ID:                   "t-single",
				Type:                 "page",
				URL:                  "https://example.com",
				WebSocketDebuggerURL: wsBase + "/devtools/page/t-single",
			}})
		case "/devtools/page/t-single":
			ws, err := upgrader.Upgrade(w, r, nil)
			if err != nil {
				return
			}
			defer ws.Close()
			for {
				_, data, err := ws.ReadMessage()
				if err != nil {
					return
				}
				var req struct {
					ID     int    `json:"id"`
					Method string `json:"method"`
				}
				if json.Unmarshal(data, &req) != nil {
					return
				}
				if req.Method == "Page.setWebLifecycleState" {
					mu.Lock()
					activeCalls++
					n := activeCalls
					mu.Unlock()
					if n > 1 {
						_ = ws.WriteJSON(map[string]any{"id": req.ID, "error": map[string]any{"message": "unexpected duplicate active"}})
						continue
					}
				}
				_ = ws.WriteJSON(map[string]any{"id": req.ID, "result": map[string]any{}})
			}
		}
	}))
	defer srv.Close()

	origCDP := cdpAddress()
	setCDPAddress(srv.URL)
	defer setCDPAddress(origCDP)

	cfgStore.mu.Lock()
	origFile := cfgStore.file
	cfgStore.file = root + "/browser-config.json"
	cfgStore.mu.Unlock()
	defer func() {
		cfgStore.mu.Lock()
		cfgStore.file = origFile
		cfgStore.mu.Unlock()
	}()

	if _, err := browsertabs.Apply(root, browsertabs.Event{Action: "create", BrowserID: browserID, TargetID: "t-single", Origin: "human"}); err != nil {
		t.Fatal(err)
	}
	if _, err := browsertabs.Apply(root, browsertabs.Event{Action: "maintain", BrowserID: browserID, TargetID: "t-single", Origin: "human", Token: "m1"}); err != nil {
		t.Fatal(err)
	}
	if _, err := browsertabs.Apply(root, browsertabs.Event{Action: "finish", BrowserID: browserID, TargetID: "t-single", Token: "m1", Known: true, Sleeping: true}); err != nil {
		t.Fatal(err)
	}

	if err := wakeTab("t-single"); err != nil {
		t.Fatalf("wakeTab failed: %v", err)
	}
	mu.Lock()
	gotCalls := activeCalls
	mu.Unlock()
	if gotCalls != 1 {
		t.Fatalf("expected exactly 1 Page.setWebLifecycleState call, got %d", gotCalls)
	}
	res, err := browsertabs.Apply(root, browsertabs.Event{Action: "sync", BrowserID: browserID, Targets: []string{"t-single"}})
	if err != nil {
		t.Fatal(err)
	}
	if len(res.Entries["t-single"].Busy) != 0 || res.Entries["t-single"].Sleeping {
		t.Fatalf("expected clean awake state after wakeTab, got %+v", res.Entries["t-single"])
	}
}

func TestRecoveryRestorePreservesExplicitOrigin(t *testing.T) {
	root := t.TempDir()
	browserID := "browser-old"
	var mu sync.Mutex
	pages := []target{
		{ID: "obs-1", Type: "page", URL: "https://observed.example.com"},
		{ID: "exp-1", Type: "page", URL: "https://agent.example.com"},
	}
	nextID := 0
	var srv *httptest.Server
	srv = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		defer mu.Unlock()
		switch {
		case r.URL.Path == "/json/version":
			wsBase := "ws" + strings.TrimPrefix(srv.URL, "http")
			_ = json.NewEncoder(w).Encode(map[string]string{
				"webSocketDebuggerUrl": wsBase + "/devtools/browser/" + browserID,
			})
		case r.URL.Path == "/json":
			_ = json.NewEncoder(w).Encode(pages)
		case r.URL.Path == "/json/new":
			nextID++
			id := "restored-" + string(rune('0'+nextID))
			u := r.URL.RawQuery
			tNew := target{ID: id, Type: "page", URL: u}
			pages = append(pages, tNew)
			_ = json.NewEncoder(w).Encode(tNew)
		case strings.HasPrefix(r.URL.Path, "/json/activate/"):
			w.WriteHeader(http.StatusOK)
		}
	}))
	defer srv.Close()

	origCDP := cdpAddress()
	setCDPAddress(srv.URL)
	defer setCDPAddress(origCDP)

	cfgStore.mu.Lock()
	origFile := cfgStore.file
	cfgStore.file = root + "/browser-config.json"
	cfgStore.mu.Unlock()
	defer func() {
		cfgStore.mu.Lock()
		cfgStore.file = origFile
		cfgStore.mu.Unlock()
	}()

	// obs-1 is only observed via sync (ExplicitOrigin=false); exp-1 is explicitly created as agent (ExplicitOrigin=true).
	if _, err := browsertabs.Apply(root, browsertabs.Event{Action: "sync", BrowserID: browserID, Targets: []string{"obs-1"}}); err != nil {
		t.Fatal(err)
	}
	if _, err := browsertabs.Apply(root, browsertabs.Event{Action: "create", BrowserID: browserID, TargetID: "exp-1", Origin: "agent"}); err != nil {
		t.Fatal(err)
	}

	rememberRecoveryURLs(pageURLs(pages))
	saved := savedRecoveryTabs()
	if len(saved) != 2 || saved[0].ExplicitOrigin || !saved[1].ExplicitOrigin {
		t.Fatalf("saved recovery tabs lost ExplicitOrigin provenance: %+v", saved)
	}

	// Simulate Chrome restart with new browser identity and restore tabs.
	mu.Lock()
	browserID = "browser-new"
	pages = nil
	mu.Unlock()

	if _, err := restoreTabsContext(context.Background(), nil, saved); err != nil {
		t.Fatal(err)
	}
	res, err := browsertabs.Apply(root, browsertabs.Event{Action: "sync", BrowserID: "browser-new", Targets: []string{"restored-1", "restored-2"}})
	if err != nil {
		t.Fatal(err)
	}
	if res.Entries["restored-1"].ExplicitOrigin {
		t.Fatalf("observed tab must remain ExplicitOrigin=false after restore: %+v", res.Entries["restored-1"])
	}
	if !res.Entries["restored-2"].ExplicitOrigin {
		t.Fatalf("explicit agent tab must remain ExplicitOrigin=true after restore: %+v", res.Entries["restored-2"])
	}

	// Verify governance never auto-closes restored observed tab, while closing restored explicit agent tab.
	futureNow := time.Now().Add(30 * time.Minute)
	restoredPages := []target{
		{ID: "front", URL: "https://front.example.com"},
		{ID: "restored-1", URL: "https://observed.example.com"},
		{ID: "restored-2", URL: "https://agent.example.com"},
	}
	actions := planTabGovernance(restoredPages, res.Entries, browsertabs.Defaults(), "front", nil, futureNow, loadTabGovernanceConfig(func(string) string { return "" }))
	got := map[string]tabGovernanceAction{}
	for _, a := range actions {
		got[a.Target.ID] = a
	}
	if got["restored-1"].Kind != tabActionSleep {
		t.Fatalf("restored observed tab must only sleep, never close: %+v", got["restored-1"])
	}
	if got["restored-2"].Kind != tabActionClose {
		t.Fatalf("restored explicit agent tab should close past threshold: %+v", got["restored-2"])
	}
}
