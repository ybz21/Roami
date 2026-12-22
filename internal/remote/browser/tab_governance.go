package browser

import (
	"context"
	"encoding/json"
	"os"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/gorilla/websocket"
	"github.com/ybz21/Roami/internal/browsertabs"
)

type tabActionKind string

const (
	tabActionSleep tabActionKind = "sleep"
	tabActionClose tabActionKind = "close"

	defaultTabPatrolSeconds      = 60
	defaultMaxIdleRenderers      = 6
	defaultBlankTabIdleSeconds   = 120
	minRendererCapIdleSeconds    = 60
	screencastTouchThrottle      = 30 * time.Second
	tabGovernanceOperationBudget = 4 * time.Second
)

type tabGovernanceConfig struct {
	PatrolInterval    time.Duration
	IdleSleepOverride int // >0 overrides human sleep threshold and caps agent sleep threshold
	IdleCloseOverride int // >=0 when IdleCloseSet is true, overrides agent close threshold
	IdleCloseSet      bool
	MaxIdleRenderers  int // >0 caps awake idle background renderers
	BlankIdleSeconds  int // >0 closes idle background about:blank tabs
}

type tabGovernanceAction struct {
	Target target
	Entry  browsertabs.Entry
	Kind   tabActionKind
	Reason string
}

type tabGovernanceOps struct {
	identity func() (string, error)
	catalog  func(browsertabs.Event) (browsertabs.Result, error)
	safe     func(context.Context, target) bool
	sleep    func(context.Context, target) error
	closeTab func(context.Context, string) error
	frontID  func() string
	mirrored func() map[string]bool
	now      func() time.Time
	getenv   func(string) string
}

var screencastTargets = struct {
	mu          sync.Mutex
	counts      map[string]int
	lastTouched map[string]time.Time
}{
	counts:      map[string]int{},
	lastTouched: map[string]time.Time{},
}

var (
	tabWakeFunc     = wakeTab
	tabIdentityFunc = currentBrowserIdentity
	tabCatalogFunc  = tabCatalog
)

func registerScreencastTarget(id string) func() {
	if id == "" {
		return func() {}
	}
	screencastTargets.mu.Lock()
	screencastTargets.counts[id]++
	screencastTargets.mu.Unlock()
	ensureTabAwakeAndTouch(id, true)
	return func() {
		screencastTargets.mu.Lock()
		if n := screencastTargets.counts[id] - 1; n <= 0 {
			delete(screencastTargets.counts, id)
			delete(screencastTargets.lastTouched, id)
		} else {
			screencastTargets.counts[id] = n
		}
		screencastTargets.mu.Unlock()
	}
}

func snapshotScreencastTargets() map[string]bool {
	screencastTargets.mu.Lock()
	defer screencastTargets.mu.Unlock()
	out := make(map[string]bool, len(screencastTargets.counts))
	for id, n := range screencastTargets.counts {
		if n > 0 {
			out[id] = true
		}
	}
	return out
}

func pruneLastTouchedLocked(now time.Time) {
	if len(screencastTargets.lastTouched) <= 64 {
		return
	}
	cutoff := now.Add(-2 * screencastTouchThrottle)
	for id, ts := range screencastTargets.lastTouched {
		if screencastTargets.counts[id] == 0 && ts.Before(cutoff) {
			delete(screencastTargets.lastTouched, id)
		}
	}
}

// touchTabActivity refreshes LastUsedAt in browsertabs without clearing Sleeping.
// Throttled by default so frequent pointer/key events never hammer disk.
func touchTabActivity(id string, force bool) {
	if id == "" {
		return
	}
	cfgStore.mu.Lock()
	configured := cfgStore.file != ""
	cfgStore.mu.Unlock()
	if !configured {
		return
	}
	now := time.Now()
	screencastTargets.mu.Lock()
	if !force && now.Sub(screencastTargets.lastTouched[id]) < screencastTouchThrottle {
		screencastTargets.mu.Unlock()
		return
	}
	screencastTargets.lastTouched[id] = now
	pruneLastTouchedLocked(now)
	screencastTargets.mu.Unlock()

	identity, err := tabIdentityFunc()
	if err != nil {
		return
	}
	_, _ = tabCatalogFunc(browsertabs.Event{Action: "touch", BrowserID: identity, TargetID: id})
}

// ensureTabAwakeAndTouch wakes a sleeping tab via CDP and refreshes LastUsedAt.
// Returns true when the tab is confirmed awake, or false when wake failed and should be retried.
func ensureTabAwakeAndTouch(id string, force bool) bool {
	if id == "" {
		return true
	}
	cfgStore.mu.Lock()
	configured := cfgStore.file != ""
	cfgStore.mu.Unlock()
	if !configured {
		return true
	}
	identity, err := tabIdentityFunc()
	if err != nil {
		return false
	}
	res, err := tabCatalogFunc(browsertabs.Event{Action: "touch", BrowserID: identity, TargetID: id})
	if err != nil {
		return false
	}
	awake := true
	if res.Entries[id].Sleeping {
		if err := tabWakeFunc(id); err != nil {
			awake = false
		}
	}
	now := time.Now()
	screencastTargets.mu.Lock()
	if force || now.Sub(screencastTargets.lastTouched[id]) >= screencastTouchThrottle {
		screencastTargets.lastTouched[id] = now
		pruneLastTouchedLocked(now)
	}
	screencastTargets.mu.Unlock()
	return awake
}

func hasTargetID(pages []target, id string) bool {
	if id == "" {
		return false
	}
	for _, p := range pages {
		if p.ID == id {
			return true
		}
	}
	return false
}

func parseEnvInt(getenv func(string) string, key string, fallback int, minVal int) (int, bool) {
	raw := strings.TrimSpace(getenv(key))
	if raw == "" {
		return fallback, false
	}
	v, err := strconv.Atoi(raw)
	if err != nil || v < minVal {
		return fallback, false
	}
	return v, true
}

func loadTabGovernanceConfig(getenv func(string) string) tabGovernanceConfig {
	if getenv == nil {
		getenv = os.Getenv
	}
	patrolSec, _ := parseEnvInt(getenv, "ROAMI_CHROME_TAB_PATROL_SECONDS", defaultTabPatrolSeconds, 0)
	sleepOverride, _ := parseEnvInt(getenv, "ROAMI_CHROME_IDLE_SLEEP_SECONDS", 0, 1)
	closeOverride, closeSet := parseEnvInt(getenv, "ROAMI_CHROME_IDLE_CLOSE_SECONDS", 0, 0)
	maxRenderers, _ := parseEnvInt(getenv, "ROAMI_CHROME_MAX_IDLE_RENDERERS", defaultMaxIdleRenderers, 0)
	blankIdleSec, _ := parseEnvInt(getenv, "ROAMI_CHROME_BLANK_TAB_IDLE_SECONDS", defaultBlankTabIdleSeconds, 0)
	return tabGovernanceConfig{
		PatrolInterval:    time.Duration(patrolSec) * time.Second,
		IdleSleepOverride: sleepOverride,
		IdleCloseOverride: closeOverride,
		IdleCloseSet:      closeSet,
		MaxIdleRenderers:  maxRenderers,
		BlankIdleSeconds:  blankIdleSec,
	}
}

func isBlankTabURL(raw string) bool {
	u := strings.ToLower(strings.TrimSpace(raw))
	return u == "" || u == "about:blank"
}

func effectivePolicyForOrigin(policies browsertabs.Policies, origin string, cfg tabGovernanceConfig) browsertabs.Policy {
	p := policies.For(origin)
	if cfg.IdleSleepOverride > 0 {
		if origin == "human" {
			p.SleepAfterSeconds = cfg.IdleSleepOverride
		} else if p.SleepAfterSeconds == 0 || cfg.IdleSleepOverride < p.SleepAfterSeconds {
			p.SleepAfterSeconds = cfg.IdleSleepOverride
		}
	}
	if cfg.IdleCloseSet && origin != "human" {
		p.CloseAfterSeconds = cfg.IdleCloseOverride
	}
	return p
}

// planTabGovernance decides which idle background tabs should be closed or frozen
// without touching the active tab, mirrored tabs, pinned tabs, or busy tabs.
func planTabGovernance(
	pages []target,
	entries map[string]browsertabs.Entry,
	policies browsertabs.Policies,
	frontTargetID string,
	mirrored map[string]bool,
	now time.Time,
	cfg tabGovernanceConfig,
) []tabGovernanceAction {
	if len(pages) <= 1 {
		return nil
	}
	protected := map[string]bool{pages[0].ID: true}
	if frontTargetID != "" {
		protected[frontTargetID] = true
	}
	for id, active := range mirrored {
		if active {
			protected[id] = true
		}
	}

	type candidate struct {
		page    target
		entry   browsertabs.Entry
		policy  browsertabs.Policy
		idleSec int64
	}
	nowMs := now.UnixMilli()
	var eligible []candidate
	awakeBackground := 0

	for _, page := range pages {
		if protected[page.ID] {
			continue
		}
		entry, ok := entries[page.ID]
		if !ok {
			continue
		}
		if !entry.Sleeping {
			awakeBackground++
		}
		if entry.Pinned || len(entry.Busy) > 0 || entry.LastUsedAt <= 0 {
			continue
		}
		idleSec := (nowMs - entry.LastUsedAt) / 1000
		if idleSec < 0 {
			idleSec = 0
		}
		eligible = append(eligible, candidate{
			page:    page,
			entry:   entry,
			policy:  effectivePolicyForOrigin(policies, entry.Origin, cfg),
			idleSec: idleSec,
		})
	}

	// Process oldest-idle tabs first so reclamation is deterministic and fair.
	sort.SliceStable(eligible, func(i, j int) bool {
		return eligible[i].entry.LastUsedAt < eligible[j].entry.LastUsedAt
	})

	var actions []tabGovernanceAction
	planned := map[string]bool{}
	remainingTabs := len(pages)

	// Pass 1: close only explicitly-owned idle tabs (never auto-close merely observed/unknown tabs).
	for _, c := range eligible {
		if remainingTabs <= 1 {
			break
		}
		if !c.entry.ExplicitOrigin {
			continue
		}
		if c.policy.CloseAfterSeconds > 0 && c.idleSec >= int64(c.policy.CloseAfterSeconds) {
			actions = append(actions, tabGovernanceAction{
				Target: c.page,
				Entry:  c.entry,
				Kind:   tabActionClose,
				Reason: "idle_close",
			})
			planned[c.page.ID] = true
			remainingTabs--
			if !c.entry.Sleeping {
				awakeBackground--
			}
			continue
		}
		if isBlankTabURL(c.page.URL) && cfg.BlankIdleSeconds > 0 && c.idleSec >= int64(cfg.BlankIdleSeconds) {
			actions = append(actions, tabGovernanceAction{
				Target: c.page,
				Entry:  c.entry,
				Kind:   tabActionClose,
				Reason: "idle_blank",
			})
			planned[c.page.ID] = true
			remainingTabs--
			if !c.entry.Sleeping {
				awakeBackground--
			}
		}
	}

	// Pass 2: freeze idle background tabs past sleepAfterSeconds.
	for _, c := range eligible {
		if planned[c.page.ID] || c.entry.Sleeping {
			continue
		}
		if c.policy.SleepAfterSeconds > 0 && c.idleSec >= int64(c.policy.SleepAfterSeconds) {
			actions = append(actions, tabGovernanceAction{
				Target: c.page,
				Entry:  c.entry,
				Kind:   tabActionSleep,
				Reason: "idle_sleep",
			})
			planned[c.page.ID] = true
			awakeBackground--
		}
	}

	// Pass 3: cap awake idle background renderers by freezing the oldest idle tabs.
	if cfg.MaxIdleRenderers > 0 && awakeBackground > cfg.MaxIdleRenderers {
		for _, c := range eligible {
			if awakeBackground <= cfg.MaxIdleRenderers {
				break
			}
			if planned[c.page.ID] || c.entry.Sleeping || c.idleSec < minRendererCapIdleSeconds {
				continue
			}
			actions = append(actions, tabGovernanceAction{
				Target: c.page,
				Entry:  c.entry,
				Kind:   tabActionSleep,
				Reason: "renderer_cap",
			})
			planned[c.page.ID] = true
			awakeBackground--
		}
	}

	return actions
}

const maintenanceSafeExpr = `(() => {
	if (document.visibilityState === 'visible' || document.hasFocus()) return false;
	if ([...document.querySelectorAll('audio,video')].some(e => !e.paused && !e.ended)) return false;
	if (navigator.mediaSession && navigator.mediaSession.playbackState === 'playing') return false;
	const dirty = [...document.querySelectorAll('input,textarea,select,[contenteditable]')].some(e => {
		if (e.isContentEditable) return !!(e.textContent || '').trim();
		if (e instanceof HTMLSelectElement) {
			const opts = [...e.options];
			return opts.some(o => o.defaultSelected) ? opts.some(o => o.selected !== o.defaultSelected) : e.selectedIndex !== 0;
		}
		if (e instanceof HTMLInputElement && (e.type === 'checkbox' || e.type === 'radio')) return e.checked !== e.defaultChecked;
		if (e instanceof HTMLInputElement && e.type === 'file') return !!(e.files && e.files.length);
		return e.value !== e.defaultValue;
	});
	return !dirty;
})()`

func cdpCallOnTarget(ctx context.Context, page target, fn func(*cdp) error) error {
	if page.WebSocketDebuggerURL == "" {
		return browsertabs.ErrInvalid
	}
	dialCtx, cancel := context.WithTimeout(ctx, tabGovernanceOperationBudget)
	defer cancel()
	dialer := websocket.Dialer{HandshakeTimeout: 2 * time.Second}
	ws, _, err := dialer.DialContext(dialCtx, page.WebSocketDebuggerURL, nil)
	if err != nil {
		return err
	}
	defer ws.Close()
	if deadline, ok := dialCtx.Deadline(); ok {
		_ = ws.SetWriteDeadline(deadline)
		_ = ws.SetReadDeadline(deadline)
	}
	return fn(&cdp{ws: ws})
}

func pageMaintenanceSafeCDP(ctx context.Context, page target) bool {
	safe := false
	err := cdpCallOnTarget(ctx, page, func(c *cdp) error {
		raw, err := c.call("Runtime.evaluate", map[string]any{
			"expression":    maintenanceSafeExpr,
			"returnByValue": true,
		})
		if err != nil {
			return err
		}
		var out struct {
			Result struct {
				Value bool `json:"value"`
			} `json:"result"`
			ExceptionDetails json.RawMessage `json:"exceptionDetails"`
		}
		if json.Unmarshal(raw, &out) != nil || len(out.ExceptionDetails) > 0 {
			return nil
		}
		safe = out.Result.Value
		return nil
	})
	return err == nil && safe
}

func sleepTabCDP(ctx context.Context, page target) error {
	return cdpCallOnTarget(ctx, page, func(c *cdp) error {
		// Best-effort JS heap purge before freezing the renderer.
		_, _ = c.call("Memory.forciblyPurgeJavaScriptMemory", nil)
		_, err := c.call("Page.setWebLifecycleState", map[string]any{"state": "frozen"})
		return err
	})
}

func defaultTabGovernanceOps() tabGovernanceOps {
	return tabGovernanceOps{
		identity: currentBrowserIdentity,
		catalog:  tabCatalog,
		safe:     pageMaintenanceSafeCDP,
		sleep:    sleepTabCDP,
		closeTab: closeTabContext,
		frontID: func() string {
			id, _, _ := frontSnapshot()
			return id
		},
		mirrored: snapshotScreencastTargets,
		now:      time.Now,
		getenv:   os.Getenv,
	}
}

type tabGovernanceSummary struct {
	Slept   int
	Closed  int
	Skipped int
}

func reconcileIdleTabsContext(ctx context.Context, pages []target) tabGovernanceSummary {
	return reconcileIdleTabsWithOps(ctx, pages, defaultTabGovernanceOps())
}

func reconcileIdleTabsWithOps(ctx context.Context, pages []target, ops tabGovernanceOps) tabGovernanceSummary {
	var summary tabGovernanceSummary
	if len(pages) <= 1 || ctx.Err() != nil {
		return summary
	}
	cfg := loadTabGovernanceConfig(ops.getenv)
	if cfg.PatrolInterval == 0 {
		return summary
	}
	identity, err := ops.identity()
	if err != nil {
		return summary
	}
	ids := make([]string, 0, len(pages))
	for _, p := range pages {
		ids = append(ids, p.ID)
	}
	catalog, err := ops.catalog(browsertabs.Event{Action: "sync", BrowserID: identity, Targets: ids})
	if err != nil {
		return summary
	}

	actions := planTabGovernance(pages, catalog.Entries, catalog.Policies, ops.frontID(), ops.mirrored(), ops.now(), cfg)
	for _, act := range actions {
		if ctx.Err() != nil {
			break
		}
		token := "patrol-" + strconv.FormatInt(ops.now().UnixNano(), 10)
		lastUsed := act.Entry.LastUsedAt
		_, err := ops.catalog(browsertabs.Event{
			Action:     "maintain",
			BrowserID:  identity,
			TargetID:   act.Target.ID,
			Origin:     act.Entry.Origin,
			Token:      token,
			LastUsedAt: &lastUsed,
		})
		if err != nil {
			summary.Skipped++
			continue
		}

		slept := false
		func() {
			defer func() {
				_, _ = ops.catalog(browsertabs.Event{
					Action:    "finish",
					BrowserID: identity,
					TargetID:  act.Target.ID,
					Token:     token,
					Known:     true,
					Sleeping:  slept,
				})
			}()

			// Re-verify tab did not become active or mirrored while acquiring maintenance lock.
			if ops.frontID() == act.Target.ID || ops.mirrored()[act.Target.ID] {
				summary.Skipped++
				return
			}
			if !ops.safe(ctx, act.Target) {
				summary.Skipped++
				return
			}
			switch act.Kind {
			case tabActionSleep:
				if err := ops.sleep(ctx, act.Target); err != nil {
					summary.Skipped++
					return
				}
				slept = true
				summary.Slept++
			case tabActionClose:
				if err := ops.closeTab(ctx, act.Target.ID); err != nil {
					summary.Skipped++
					return
				}
				summary.Closed++
			}
		}()
	}
	return summary
}
