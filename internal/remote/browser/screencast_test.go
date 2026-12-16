package browser

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/gorilla/websocket"
)

type stubSink struct {
	mu      sync.Mutex
	ctrl    func([]byte)
	texts   chan map[string]any
	frames  chan []byte
	done    chan struct{}
	once    sync.Once
	ctrlSet chan struct{}
}

func newStubSink() *stubSink {
	return &stubSink{
		texts:   make(chan map[string]any, 32),
		frames:  make(chan []byte, 16),
		done:    make(chan struct{}),
		ctrlSet: make(chan struct{}),
	}
}

func (s *stubSink) writeBinary(b []byte) error {
	cp := append([]byte(nil), b...)
	select {
	case s.frames <- cp:
	default:
	}
	return nil
}

func (s *stubSink) writeText(v any) error {
	raw, err := json.Marshal(v)
	if err != nil {
		return err
	}
	var msg map[string]any
	if err := json.Unmarshal(raw, &msg); err == nil {
		select {
		case s.texts <- msg:
		default:
		}
	}
	return nil
}

func (s *stubSink) onCtrl(fn func([]byte)) {
	s.mu.Lock()
	s.ctrl = fn
	s.mu.Unlock()
	select {
	case <-s.ctrlSet:
	default:
		close(s.ctrlSet)
	}
}

func (s *stubSink) sendCtrl(t *testing.T, payload any) {
	t.Helper()
	<-s.ctrlSet
	raw, err := json.Marshal(payload)
	if err != nil {
		t.Fatal(err)
	}
	s.mu.Lock()
	fn := s.ctrl
	s.mu.Unlock()
	fn(raw)
}

func (s *stubSink) close()                       { s.once.Do(func() { close(s.done) }) }
func (s *stubSink) wait()                        { <-s.done }
func (s *stubSink) awaitSlot() (uint16, bool)    { return 1, !s.closed() }
func (s *stubSink) onAck(uint16) (float64, bool) { return 20, true }
func (s *stubSink) closed() bool {
	select {
	case <-s.done:
		return true
	default:
		return false
	}
}

type cdpCommand struct {
	ID     int            `json:"id"`
	Method string         `json:"method"`
	Params map[string]any `json:"params"`
}

func startFakeCDP(t *testing.T, pagesJSON func() string) (*httptest.Server, chan cdpCommand) {
	t.Helper()
	cmds := make(chan cdpCommand, 128)
	var endpoint string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/json/version":
			_, _ = w.Write([]byte(`{"User-Agent":"Mozilla/5.0 HeadlessChrome/120.0"}`))
		case "/json":
			if pagesJSON != nil {
				_, _ = w.Write([]byte(pagesJSON()))
				return
			}
			fmt.Fprintf(w, `[{"id":"tab1","type":"page","title":"One","url":"https://one.test","webSocketDebuggerUrl":%q}]`, endpoint)
		case "/devtools/page/tab1":
			conn, err := (&websocket.Upgrader{}).Upgrade(w, r, nil)
			if err != nil {
				return
			}
			defer conn.Close()
			for {
				var cmd cdpCommand
				if conn.ReadJSON(&cmd) != nil {
					return
				}
				select {
				case cmds <- cmd:
				default:
				}
				reply := map[string]any{"id": cmd.ID, "result": map[string]any{}}
				if cmd.Method == "Runtime.evaluate" {
					if expr, _ := cmd.Params["expression"].(string); strings.Contains(expr, "getSelection") {
						reply["result"] = map[string]any{"result": map[string]any{"value": "copied-selection"}}
					}
				}
				_ = conn.WriteJSON(reply)
			}
		}
	}))
	endpoint = strings.Replace(srv.URL, "http://", "ws://", 1) + "/devtools/page/tab1"
	prev := cdpAddress()
	setCDPAddress(srv.URL)
	t.Cleanup(func() {
		setCDPAddress(prev)
		srv.Close()
	})
	return srv, cmds
}

func waitForCDPCommand(t *testing.T, cmds <-chan cdpCommand, method string, timeout time.Duration) cdpCommand {
	t.Helper()
	timer := time.NewTimer(timeout)
	defer timer.Stop()
	for {
		select {
		case cmd := <-cmds:
			if cmd.Method == method {
				return cmd
			}
		case <-timer.C:
			t.Fatalf("timed out waiting for CDP command %q", method)
		}
	}
}

func TestWaitConditionCancelsPromptly(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	go func() {
		timer := time.NewTimer(25 * time.Millisecond)
		defer timer.Stop()
		<-timer.C
		cancel()
	}()
	start := time.Now()
	ok, err := waitCondition(ctx, 5*time.Second, time.Second, nil, func(context.Context) bool { return false })
	elapsed := time.Since(start)
	if ok || !errors.Is(err, context.Canceled) {
		t.Fatalf("got ok=%v err=%v, want ok=false context.Canceled", ok, err)
	}
	if elapsed > 300*time.Millisecond {
		t.Fatalf("waitCondition took %v to cancel, expected prompt wakeup", elapsed)
	}
}

func TestWaitConditionWakesOnNotify(t *testing.T) {
	notify := make(chan struct{})
	var ready atomic.Bool
	go func() {
		timer := time.NewTimer(20 * time.Millisecond)
		defer timer.Stop()
		<-timer.C
		ready.Store(true)
		close(notify)
	}()
	start := time.Now()
	ok, err := waitCondition(context.Background(), 5*time.Second, time.Second, notify, func(context.Context) bool {
		return ready.Load()
	})
	elapsed := time.Since(start)
	if !ok || err != nil {
		t.Fatalf("got ok=%v err=%v, want ok=true nil", ok, err)
	}
	if elapsed > 300*time.Millisecond {
		t.Fatalf("waitCondition took %v after notify, expected immediate wakeup", elapsed)
	}
}

func TestCloseTabContextCancelsPromptly(t *testing.T) {
	var gone atomic.Bool
	fakeChrome(t, "sticky", &gone)
	ctx, cancel := context.WithTimeout(context.Background(), 35*time.Millisecond)
	defer cancel()
	start := time.Now()
	err := closeTabContext(ctx, "sticky")
	elapsed := time.Since(start)
	if !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("got err=%v, want context.DeadlineExceeded", err)
	}
	if elapsed > 300*time.Millisecond {
		t.Fatalf("closeTabContext took %v, expected prompt cancellation", elapsed)
	}
}

func TestEnsureChromeContextCancelsDuringCooldown(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		http.Error(w, "not ready", http.StatusServiceUnavailable)
	}))
	defer srv.Close()

	prevAddr := cdpAddress()
	setCDPAddress(srv.URL)
	t.Cleanup(func() { setCDPAddress(prevAddr) })

	launchMu.Lock()
	prevLaunch := lastLaunch
	lastLaunch = time.Now()
	launchMu.Unlock()
	t.Cleanup(func() {
		launchMu.Lock()
		lastLaunch = prevLaunch
		launchMu.Unlock()
	})

	ctx, cancel := context.WithTimeout(context.Background(), 35*time.Millisecond)
	defer cancel()
	start := time.Now()
	err := ensureChromeContext(ctx)
	elapsed := time.Since(start)
	if !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("got err=%v, want context.DeadlineExceeded", err)
	}
	if elapsed > 300*time.Millisecond {
		t.Fatalf("ensureChromeContext took %v, expected prompt cancellation", elapsed)
	}
}

func TestStopLocalChromeContextHonorsCanceledContext(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if err := stopLocalChromeContext(ctx); !errors.Is(err, context.Canceled) {
		t.Fatalf("got err=%v, want context.Canceled", err)
	}
}

func TestScreencastForceFrameDebouncesAndCancelsOnShutdown(t *testing.T) {
	prevDebounce, prevCooldown, prevQuiet := forceFrameDebounce, forceFrameCooldown, forceFrameQuiet
	forceFrameDebounce, forceFrameCooldown, forceFrameQuiet = 40*time.Millisecond, 200*time.Millisecond, 10*time.Millisecond
	t.Cleanup(func() {
		forceFrameDebounce, forceFrameCooldown, forceFrameQuiet = prevDebounce, prevCooldown, prevQuiet
	})

	_, cmds := startFakeCDP(t, nil)
	sink := newStubSink()
	done := make(chan struct{})
	go func() {
		runScreencast(sink, scOptions{target: "tab1"})
		close(done)
	}()

	// Initial Page.startScreencast on connect.
	waitForCDPCommand(t, cmds, "Page.startScreencast", time.Second)

	// Burst of refresh requests must coalesce into a single trailing Page.startScreencast.
	for i := 0; i < 4; i++ {
		sink.sendCtrl(t, map[string]any{"type": "refresh"})
	}
	waitForCDPCommand(t, cmds, "Page.startScreencast", time.Second)

	// Shutdown while a debounce timer is armed must exit promptly without hanging.
	forceFrameDebounce = 2 * time.Second
	sink.sendCtrl(t, map[string]any{"type": "refresh"})
	start := time.Now()
	sink.close()
	select {
	case <-done:
	case <-time.After(time.Second):
		t.Fatal("runScreencast did not exit promptly on shutdown")
	}
	if time.Since(start) > 500*time.Millisecond {
		t.Fatalf("shutdown blocked on armed debounce timer: %v", time.Since(start))
	}
}

func TestScreencastInputTranslationAndEmulationLifecycle(t *testing.T) {
	_, cmds := startFakeCDP(t, nil)
	sink := newStubSink()
	done := make(chan struct{})
	go func() {
		runScreencast(sink, scOptions{target: "tab1", control: true})
		close(done)
	}()

	waitForCDPCommand(t, cmds, "Page.startScreencast", time.Second)

	// Mouse double-click streak increments clickCount from 1 to 2.
	sink.sendCtrl(t, map[string]any{"type": "mouse", "sub": "down", "x": 100, "y": 200})
	firstClick := waitForCDPCommand(t, cmds, "Input.dispatchMouseEvent", time.Second)
	if firstClick.Params["clickCount"] != float64(1) {
		t.Fatalf("first clickCount=%v, want 1", firstClick.Params["clickCount"])
	}
	sink.sendCtrl(t, map[string]any{"type": "mouse", "sub": "down", "x": 102, "y": 201})
	secondClick := waitForCDPCommand(t, cmds, "Input.dispatchMouseEvent", time.Second)
	if secondClick.Params["clickCount"] != float64(2) {
		t.Fatalf("second clickCount=%v, want 2", secondClick.Params["clickCount"])
	}

	// Special key translates via keyInfo; printable text uses Input.insertText.
	sink.sendCtrl(t, map[string]any{"type": "key", "sub": "down", "key": "Enter"})
	keyCmd := waitForCDPCommand(t, cmds, "Input.dispatchKeyEvent", time.Second)
	if keyCmd.Params["windowsVirtualKeyCode"] != float64(13) || keyCmd.Params["text"] != "\r" {
		t.Fatalf("unexpected key params: %+v", keyCmd.Params)
	}
	sink.sendCtrl(t, map[string]any{"type": "key", "sub": "char", "text": "hello"})
	insertCmd := waitForCDPCommand(t, cmds, "Input.insertText", time.Second)
	if insertCmd.Params["text"] != "hello" {
		t.Fatalf("unexpected insertText params: %+v", insertCmd.Params)
	}

	// Copy populates internal clipboard, and empty-text paste falls back to it.
	sink.sendCtrl(t, map[string]any{"type": "copy"})
	deadline := time.NewTimer(time.Second)
	defer deadline.Stop()
	copied := false
	for !copied {
		select {
		case msg := <-sink.texts:
			if msg["type"] == "copied" && msg["text"] == "copied-selection" {
				copied = true
			}
		case <-deadline.C:
			t.Fatal("did not receive copied text from CDP reply")
		}
	}
	sink.sendCtrl(t, map[string]any{"type": "paste"})
	pasteCmd := waitForCDPCommand(t, cmds, "Input.insertText", time.Second)
	if pasteCmd.Params["text"] != "copied-selection" {
		t.Fatalf("paste fallback got %v, want copied-selection", pasteCmd.Params["text"])
	}

	// Emulate switches to mobile metrics and cleans up override on disconnect.
	sink.sendCtrl(t, map[string]any{"type": "emulate", "mobile": true, "mw": 390, "mh": 844, "dpr": 3})
	waitForCDPCommand(t, cmds, "Emulation.setDeviceMetricsOverride", time.Second)
	waitForCDPCommand(t, cmds, "Page.reload", time.Second)

	sink.close()
	<-done
	waitForCDPCommand(t, cmds, "Emulation.clearDeviceMetricsOverride", time.Second)
}

func TestScreencastWatchFrontTabsWakesImmediatelyOnMarkFront(t *testing.T) {
	prevWatch := frontWatchInterval
	frontWatchInterval = 10 * time.Second
	t.Cleanup(func() { frontWatchInterval = prevWatch })

	var srv *httptest.Server
	srv, cmds := startFakeCDP(t, func() string {
		ws := strings.Replace(srv.URL, "http://", "ws://", 1) + "/devtools/page/tab1"
		return fmt.Sprintf(`[{"id":"tab1","type":"page","title":"One","url":"https://one.test","webSocketDebuggerUrl":%q},{"id":"tab2","type":"page","title":"Two","url":"https://two.test","webSocketDebuggerUrl":%q}]`, ws, ws)
	})

	sink := newStubSink()
	done := make(chan struct{})
	go func() {
		runScreencast(sink, scOptions{target: "tab1"})
		close(done)
	}()
	defer func() {
		sink.close()
		<-done
	}()

	waitForCDPCommand(t, cmds, "Page.startScreencast", time.Second)
	// Ensure markFront triggers a real generation bump regardless of prior test state.
	markFront("tab1")
	start := time.Now()
	markFront("tab2")

	timer := time.NewTimer(time.Second)
	defer timer.Stop()
	for {
		select {
		case msg := <-sink.texts:
			if msg["type"] == "active" && msg["id"] == "tab2" {
				if elapsed := time.Since(start); elapsed > 500*time.Millisecond {
					t.Fatalf("front tab sync took %v, expected immediate wakeup", elapsed)
				}
				return
			}
		case <-timer.C:
			t.Fatal("timed out waiting for event-driven active tab update")
		}
	}
}
