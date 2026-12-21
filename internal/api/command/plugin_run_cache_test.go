package command

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/gin-gonic/gin"
)

type stubPluginRunner struct {
	runJSON func(args ...string) (string, string, error)
}

func (s *stubPluginRunner) Run(args ...string) (string, error) {
	return "", errors.New("unexpected Run call")
}

func (s *stubPluginRunner) RunCtx(ctx context.Context, args ...string) (string, error) {
	return "", errors.New("unexpected RunCtx call")
}

func (s *stubPluginRunner) RunJSON(args ...string) (string, string, error) {
	return s.runJSON(args...)
}

func newPluginRunTestRouter(t *testing.T, runner Runner) *gin.Engine {
	t.Helper()
	defaultPluginRunCache.reset()
	origNow := defaultPluginRunCache.now
	t.Cleanup(func() {
		defaultPluginRunCache.now = origNow
		defaultPluginRunCache.reset()
	})

	gin.SetMode(gin.TestMode)
	r := gin.New()
	r.POST("/plugins/:id/run", (&Handler{CLI: runner}).PluginRun)
	return r
}

func postPluginRun(r *gin.Engine, pluginID, body string) *httptest.ResponseRecorder {
	req := httptest.NewRequest(http.MethodPost, "/plugins/"+pluginID+"/run", strings.NewReader(body))
	req.Header.Set("Content-Type", "application/json")
	w := httptest.NewRecorder()
	r.ServeHTTP(w, req)
	return w
}

func TestPluginRunEmptyArgsCoalescesInFlight(t *testing.T) {
	var calls atomic.Int32
	started := make(chan struct{})
	release := make(chan struct{})

	runner := &stubPluginRunner{
		runJSON: func(args ...string) (string, string, error) {
			n := calls.Add(1)
			if n == 1 {
				close(started)
				<-release
			}
			return fmt.Sprintf(`{"call":%d}`, n), "", nil
		},
	}
	r := newPluginRunTestRouter(t, runner)

	const concurrency = 8
	var wg sync.WaitGroup
	results := make([]*httptest.ResponseRecorder, concurrency)

	// Start the first request and wait until it enters RunJSON so all peers
	// join the same in-flight singleflight slot.
	wg.Add(1)
	go func() {
		defer wg.Done()
		results[0] = postPluginRun(r, "roam.host-monitor", `{"command":"host-monitor.stats","args":{},"cacheable":true}`)
	}()
	<-started

	for i := 1; i < concurrency; i++ {
		wg.Add(1)
		go func(idx int) {
			defer wg.Done()
			results[idx] = postPluginRun(r, "roam.host-monitor", `{"command":"host-monitor.stats","args":{},"cacheable":true}`)
		}(i)
	}

	// Give sibling goroutines a brief moment to enter singleflight.Do before releasing.
	time.Sleep(20 * time.Millisecond)
	close(release)
	wg.Wait()

	if got := calls.Load(); got != 1 {
		t.Fatalf("RunJSON calls = %d, want 1", got)
	}
	for i, w := range results {
		if w.Code != http.StatusOK {
			t.Fatalf("req[%d] status = %d, want 200 (body=%s)", i, w.Code, w.Body.String())
		}
		if w.Body.String() != `{"call":1}` {
			t.Fatalf("req[%d] body = %s, want {\"call\":1}", i, w.Body.String())
		}
	}
}

func TestPluginRunEmptyArgsCacheTTL(t *testing.T) {
	var calls atomic.Int32
	runner := &stubPluginRunner{
		runJSON: func(args ...string) (string, string, error) {
			n := calls.Add(1)
			return fmt.Sprintf(`{"seq":%d}`, n), "", nil
		},
	}
	r := newPluginRunTestRouter(t, runner)

	now := time.Date(2026, 12, 21, 14, 0, 0, 0, time.UTC)
	defaultPluginRunCache.now = func() time.Time { return now }

	// First call populates the cache.
	w := postPluginRun(r, "roam.host-monitor", `{"command":"host-monitor.stats","args":{},"cacheable":true}`)
	if w.Code != http.StatusOK || w.Body.String() != `{"seq":1}` {
		t.Fatalf("first call = %d %s", w.Code, w.Body.String())
	}

	// Within TTL (2499ms), omitted args or empty args with cacheable=true reuses cached snapshot.
	now = now.Add(pluginRunCacheTTL - time.Millisecond)
	w = postPluginRun(r, "roam.host-monitor", `{"command":"host-monitor.stats","cacheable":true}`)
	if w.Code != http.StatusOK || w.Body.String() != `{"seq":1}` {
		t.Fatalf("cached call = %d %s", w.Code, w.Body.String())
	}
	if got := calls.Load(); got != 1 {
		t.Fatalf("calls within TTL = %d, want 1", got)
	}

	// Different command has its own cache key.
	w = postPluginRun(r, "roam.host-monitor", `{"command":"host-monitor.disk","args":{},"cacheable":true}`)
	if w.Code != http.StatusOK || w.Body.String() != `{"seq":2}` {
		t.Fatalf("other command call = %d %s", w.Code, w.Body.String())
	}

	// Once TTL expires (>= 2500ms), the entry refreshes.
	now = now.Add(time.Millisecond)
	w = postPluginRun(r, "roam.host-monitor", `{"command":"host-monitor.stats","args":{},"cacheable":true}`)
	if w.Code != http.StatusOK || w.Body.String() != `{"seq":3}` {
		t.Fatalf("refreshed call = %d %s", w.Code, w.Body.String())
	}
	if got := calls.Load(); got != 3 {
		t.Fatalf("calls after TTL expiry = %d, want 3", got)
	}
}

func TestPluginRunNonEmptyArgsBypassCache(t *testing.T) {
	var calls atomic.Int32
	runner := &stubPluginRunner{
		runJSON: func(args ...string) (string, string, error) {
			n := calls.Add(1)
			return fmt.Sprintf(`{"seq":%d}`, n), "", nil
		},
	}
	r := newPluginRunTestRouter(t, runner)

	// Populate empty-args cache first.
	w := postPluginRun(r, "roam.host-monitor", `{"command":"host-monitor.stats","args":{},"cacheable":true}`)
	if w.Code != http.StatusOK || w.Body.String() != `{"seq":1}` {
		t.Fatalf("empty-args call = %d %s", w.Code, w.Body.String())
	}

	// Default (cacheable=false) empty-args commands must NOT hit cache (side-effecting actions).
	wUncached := postPluginRun(r, "roam.host-monitor", `{"command":"host-monitor.stats","args":{}}`)
	if wUncached.Code != http.StatusOK || wUncached.Body.String() != `{"seq":2}` {
		t.Fatalf("default uncached call = %d %s", wUncached.Code, wUncached.Body.String())
	}

	// Non-empty args must bypass the cache on every call even if cacheable=true.
	w1 := postPluginRun(r, "roam.host-monitor", `{"command":"host-monitor.stats","args":{"window":"5m"},"cacheable":true}`)
	w2 := postPluginRun(r, "roam.host-monitor", `{"command":"host-monitor.stats","args":{"window":"5m"},"cacheable":true}`)
	if w1.Code != http.StatusOK || w1.Body.String() != `{"seq":3}` {
		t.Fatalf("first non-empty args call = %d %s", w1.Code, w1.Body.String())
	}
	if w2.Code != http.StatusOK || w2.Body.String() != `{"seq":4}` {
		t.Fatalf("second non-empty args call = %d %s", w2.Code, w2.Body.String())
	}
	if got := calls.Load(); got != 4 {
		t.Fatalf("total calls = %d, want 4", got)
	}
}

func TestPluginRunErrorsBypassCache(t *testing.T) {
	var calls atomic.Int32
	runner := &stubPluginRunner{
		runJSON: func(args ...string) (string, string, error) {
			switch calls.Add(1) {
			case 1:
				return "", "transient failure", errors.New("exit 1")
			case 2:
				return "not-json", "corrupt stdout", nil
			default:
				return `{"ok":true}`, "", nil
			}
		},
	}
	r := newPluginRunTestRouter(t, runner)

	// 1) Command error is returned and NOT cached.
	w := postPluginRun(r, "roam.host-monitor", `{"command":"host-monitor.stats","args":{},"cacheable":true}`)
	if w.Code != http.StatusInternalServerError || !strings.Contains(w.Body.String(), "COMMAND_FAILED") {
		t.Fatalf("first error call = %d %s", w.Code, w.Body.String())
	}

	// 2) Invalid JSON error is returned and NOT cached.
	w = postPluginRun(r, "roam.host-monitor", `{"command":"host-monitor.stats","args":{},"cacheable":true}`)
	if w.Code != http.StatusInternalServerError || !strings.Contains(w.Body.String(), "BAD_JSON") {
		t.Fatalf("second error call = %d %s", w.Code, w.Body.String())
	}

	// 3) Next call retries and succeeds, populating the cache.
	w = postPluginRun(r, "roam.host-monitor", `{"command":"host-monitor.stats","args":{},"cacheable":true}`)
	if w.Code != http.StatusOK || w.Body.String() != `{"ok":true}` {
		t.Fatalf("recovery call = %d %s", w.Code, w.Body.String())
	}

	// 4) Subsequent call hits the cache from step 3.
	w = postPluginRun(r, "roam.host-monitor", `{"command":"host-monitor.stats","args":{},"cacheable":true}`)
	if w.Code != http.StatusOK || w.Body.String() != `{"ok":true}` {
		t.Fatalf("post-recovery cached call = %d %s", w.Code, w.Body.String())
	}
	if got := calls.Load(); got != 3 {
		t.Fatalf("total calls = %d, want 3", got)
	}
}
