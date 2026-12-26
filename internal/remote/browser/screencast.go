// screencast.go：浏览器镜像核心会话、传输 sink 抽象、帧调度与自适应码率。
//
// 传输优化（针对 frp / 低带宽场景）：
//   - 二进制帧：JPEG 字节直接走 sink binary，格式 = [w:u16 LE][h:u16 LE][seq:u16 LE][jpeg...]
//   - 自适应码率（?auto=1）：以「发出→收到 ack」耗时 (deliveryMs) 为信号动态升降档。
//   - 传输层抽象为 frameSink：wsSink（screencast_ws.go）与 dcSink（screencast_dc.go）共享同一核心。
package browser

import (
	"context"
	"encoding/base64"
	"encoding/binary"
	"net/http"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/gorilla/websocket"
)

var upgrader = websocket.Upgrader{
	ReadBufferSize:  4096,
	WriteBufferSize: 1 << 16,
	CheckOrigin: func(r *http.Request) bool {
		origin := r.Header.Get("Origin")
		if origin == "" {
			return true
		}
		i := strings.Index(origin, "://")
		return i >= 0 && origin[i+3:] == r.Host
	},
}

// frameSink 抽象底层帧传输与背压（WS 信用窗口 / WebRTC DataChannel 水位丢帧）。
type frameSink interface {
	writeBinary(b []byte) error
	writeText(v any) error
	onCtrl(fn func([]byte))
	close()
	closed() bool
	wait()
	awaitSlot() (seq uint16, ok bool)
	onAck(n uint16) (deliveryMs float64, matched bool)
}

// lvl 是一档画质/分辨率/抽帧组合；自适应模式在 ladder 上按链路时延升降档。
type lvl struct {
	q, w, h, nth int
	name         string
}

var ladder = []lvl{
	{q: 28, w: 960, h: 600, nth: 2, name: "省流"},
	{q: 40, w: 1280, h: 800, nth: 2, name: "流畅"},
	{q: 52, w: 1280, h: 800, nth: 1, name: "标清"},
	{q: 64, w: 1600, h: 1000, nth: 1, name: "清晰"},
	{q: 76, w: 1920, h: 1200, nth: 1, name: "高清"},
	// 顶档放宽到 4K 采集上限，配合前端 ≥2x 超采样保文字清晰。
	{q: 90, w: 3840, h: 2160, nth: 1, name: "超清"},
}

const autoStart = 2

var (
	forceFrameDebounce = 150 * time.Millisecond
	forceFrameCooldown = 500 * time.Millisecond
	forceFrameQuiet    = 250 * time.Millisecond
	adaptiveInterval   = 1500 * time.Millisecond
)

// scOptions 是一次镜像会话的入参（WS query 与 DataChannel label 共用）。
type scOptions struct {
	expectedBrowser string
	target          string
	control         bool
	auto            bool
	q               int
	mobile          bool
	mw, mh          int
	dpr             float64
	ua              string
}

type pendingFrame struct {
	b64  string
	w, h int
}

// screencastSession 持有单条镜像连接在 CDP、帧管线、输入与视口覆盖间的共享状态。
type screencastSession struct {
	sink        frameSink
	conn        *cdp
	mainFrameID string
	defaultUA   string
	control     bool
	opts        scOptions

	ctx       context.Context
	cancel    context.CancelFunc
	done      chan struct{}
	closeOnce sync.Once
	wg        sync.WaitGroup

	refreshReq chan struct{}

	mu      sync.Mutex
	cond    *sync.Cond
	pending *pendingFrame // latest-only 单槽，新帧覆盖旧帧
	ewma    float64
	auto    bool
	level   int
	cur     lvl
	closed  bool

	frameW          int
	frameH          int
	expW, expH      int    // 期望视口 CSS 宽高（0 表示无覆盖，不触发视口自愈）
	reassert        func() // 重发当前会话的 device metrics 覆盖
	lastReassert    int64
	lastStreamMs    int64
	initialFrontGen uint64

	copyReqID          int
	probeID            int
	probeAt            time.Time
	navigationAt       time.Time
	navigationTimedOut bool

	emulateMu  sync.Mutex
	overrideOn bool
	prevMobile bool
	prevUA     string

	inputMu      sync.Mutex
	lastCurHide  int64
	lastClickAt  int64
	lastClickX   float64
	lastClickY   float64
	lastClickBtn string
	clickStreak  int
}

func newScreencastSession(sink frameSink, conn *cdp, mainFrameID, defaultUA string, opts scOptions) *screencastSession {
	ctx, cancel := context.WithCancel(context.Background())
	// Snapshot front generation before Page.startScreencast so markFront calls that land
	// before watchFrontTabsLoop enters its select loop are never missed.
	_, initialFrontGen, _ := frontSnapshot()
	s := &screencastSession{
		sink:            sink,
		conn:            conn,
		mainFrameID:     mainFrameID,
		defaultUA:       defaultUA,
		control:         opts.control,
		opts:            opts,
		ctx:             ctx,
		cancel:          cancel,
		done:            make(chan struct{}),
		refreshReq:      make(chan struct{}, 1),
		auto:            opts.auto,
		level:           autoStart,
		frameW:          1280,
		frameH:          800,
		initialFrontGen: initialFrontGen,
	}
	s.cond = sync.NewCond(&s.mu)
	s.cur = s.initialLevel()
	return s
}

func (s *screencastSession) initialLevel() lvl {
	if s.opts.auto {
		return ladder[autoStart]
	}
	q := clampQuality(s.opts.q)
	if s.opts.q == 0 {
		q = 80
	}
	return lvl{q: q, w: 3840, h: 2160, nth: 1, name: "手动"}
}

func clampQuality(q int) int {
	if q < 10 {
		return 10
	}
	if q > 100 {
		return 100
	}
	return q
}

// runScreencast 是镜像 CDP 桥核心：阻塞直到 sink 关闭或 CDP 断开。
func runScreencast(sink frameSink, opts scOptions) {
	wsURL, err := targetForScreencast(opts)
	if err != nil {
		_ = sink.writeText(map[string]any{"type": "error", "msg": err.Error()})
		return
	}
	mainFrameID := wsURL[strings.LastIndex(wsURL, "/")+1:]
	ensureTabAwakeAndTouch(mainFrameID, true)
	back, _, err := websocket.DefaultDialer.Dial(wsURL, nil)
	if err != nil {
		_ = sink.writeText(map[string]any{"type": "error", "msg": "连接 Chrome 失败: " + err.Error()})
		return
	}

	conn := &cdp{ws: back}
	unregisterTarget := registerScreencastTarget(mainFrameID)
	defer unregisterTarget()
	s := newScreencastSession(sink, conn, mainFrameID, browserUA(), opts)

	s.initPage()
	s.initEmulation()
	s.applyLevel(s.cur)
	s.sendInitialLevel()

	s.startLoops()
	sink.onCtrl(s.handleCtrl)

	sink.wait()
	// 断开前先撤销本会话的视口覆盖，避免状态泄漏给后续镜像或 chrome-cli。
	s.cleanupEmulation()
	s.shutdown()
	_ = back.Close()
	s.wg.Wait()
}

func (s *screencastSession) startLoops() {
	s.goLoop(s.forceFrameLoop)
	s.goLoop(s.watchFrontTabsLoop)
	s.goLoop(s.readCDPLoop)
	s.goLoop(s.probeLoop)
	s.goLoop(s.sendFramesLoop)
	s.goLoop(s.adaptiveLoop)
}

func (s *screencastSession) goLoop(fn func()) {
	s.wg.Add(1)
	go func() {
		defer s.wg.Done()
		fn()
	}()
}

func (s *screencastSession) shutdown() {
	s.closeOnce.Do(func() {
		s.cancel()
		close(s.done)
		s.mu.Lock()
		s.closed = true
		s.cond.Broadcast()
		s.mu.Unlock()
		s.sink.close()
	})
}

func (s *screencastSession) sendInitialLevel() {
	s.mu.Lock()
	l := s.cur
	if s.auto {
		l = ladder[s.level]
	}
	s.mu.Unlock()
	_ = s.sink.writeText(map[string]any{"type": "level", "q": l.q, "name": l.name})
}

func (s *screencastSession) applyLevel(l lvl) {
	s.conn.send("Page.startScreencast", map[string]any{
		"format": "jpeg", "quality": l.q,
		"maxWidth": l.w, "maxHeight": l.h, "everyNthFrame": l.nth,
	})
}

// forceFrame 通过重发 Page.startScreencast 触发一次同管线补帧；绝不用 Page.captureScreenshot，
// 后者 fromSurface 截屏会临时改写模拟视口表面尺寸导致页面重排与画面跳动。
func (s *screencastSession) forceFrame() {
	s.mu.Lock()
	if s.closed {
		s.mu.Unlock()
		return
	}
	l := s.cur
	if s.auto && s.level >= 0 && s.level < len(ladder) {
		l = ladder[s.level]
	}
	s.mu.Unlock()
	s.applyLevel(l)
}

// scheduleForceFrame 触发一次 trailing debounce 补帧请求；连续输入合并为单次。
func (s *screencastSession) scheduleForceFrame() {
	select {
	case s.refreshReq <- struct{}{}:
	default:
	}
}

func (s *screencastSession) forceFrameLoop() {
	debounce := forceFrameDebounce
	cooldown := forceFrameCooldown
	quietMs := forceFrameQuiet.Milliseconds()

	var (
		timer      *time.Timer
		timerC     <-chan time.Time
		lastForced time.Time
	)
	stopTimer := func() {
		if timer == nil {
			return
		}
		if !timer.Stop() {
			select {
			case <-timer.C:
			default:
			}
		}
		timer = nil
		timerC = nil
	}
	defer stopTimer()

	for {
		select {
		case <-s.done:
			return
		case <-s.refreshReq:
			stopTimer()
			timer = time.NewTimer(debounce)
			timerC = timer.C
		case <-timerC:
			timer = nil
			timerC = nil
			if !lastForced.IsZero() && time.Since(lastForced) < cooldown {
				continue
			}
			s.mu.Lock()
			streamQuiet := !s.closed && nowMs()-s.lastStreamMs >= quietMs
			s.mu.Unlock()
			if streamQuiet {
				lastForced = time.Now()
				s.forceFrame()
			}
		}
	}
}

func (s *screencastSession) sendFramesLoop() {
	for {
		s.mu.Lock()
		for s.pending == nil && !s.closed {
			s.cond.Wait()
		}
		if s.closed {
			s.mu.Unlock()
			return
		}
		s.mu.Unlock()

		seq, ok := s.sink.awaitSlot()
		if s.sink.closed() {
			return
		}
		s.mu.Lock()
		p := s.pending
		s.pending = nil
		s.mu.Unlock()
		if !ok || p == nil {
			continue
		}

		// 解码延迟到真正发送时，被覆盖或背压丢弃的帧不做无效 base64 解码。
		raw, derr := base64.StdEncoding.DecodeString(p.b64)
		if derr != nil {
			continue
		}
		if s.sink.writeBinary(buildFrame(raw, p.w, p.h, seq)) != nil {
			s.shutdown()
			return
		}
	}
}

func (s *screencastSession) adaptiveLoop() {
	tick := time.NewTicker(adaptiveInterval)
	defer tick.Stop()
	up := 0
	for {
		select {
		case <-s.done:
			return
		case <-tick.C:
		}
		s.mu.Lock()
		if s.closed {
			s.mu.Unlock()
			return
		}
		if !s.auto {
			up = 0
			s.mu.Unlock()
			continue
		}
		e := s.ewma
		lv := s.level
		s.mu.Unlock()
		if e == 0 {
			continue
		}
		next := lv
		switch {
		case e > 350 && lv > 0:
			next = lv - 1
			up = 0
		case e < 130 && lv < len(ladder)-1:
			up++
			if up >= 2 {
				next = lv + 1
				up = 0
			}
		default:
			up = 0
		}
		if next != lv {
			s.mu.Lock()
			changed := s.auto && !s.closed
			if changed {
				s.level = next
				s.ewma = 0
			}
			s.mu.Unlock()
			if changed {
				s.applyLevel(ladder[next])
				_ = s.sink.writeText(map[string]any{"type": "level", "q": ladder[next].q, "name": ladder[next].name})
			}
		}
	}
}

// buildFrame 打包一帧为二进制：[w][h][seq] 各 2 字节小端 + JPEG 原始字节。
func buildFrame(jpeg []byte, w, h int, seq uint16) []byte {
	b := make([]byte, 6+len(jpeg))
	binary.LittleEndian.PutUint16(b[0:], uint16(w))
	binary.LittleEndian.PutUint16(b[2:], uint16(h))
	binary.LittleEndian.PutUint16(b[4:], seq)
	copy(b[6:], jpeg)
	return b
}

func nowMs() int64 { return time.Now().UnixMilli() }

func absInt(n int) int {
	if n < 0 {
		return -n
	}
	return n
}

func absFloat(n float64) float64 {
	if n < 0 {
		return -n
	}
	return n
}

func atoiDefault(s string, d int) int {
	if n, err := strconv.Atoi(s); err == nil {
		return n
	}
	return d
}

func atofDefault(s string, d float64) float64 {
	if f, err := strconv.ParseFloat(s, 64); err == nil {
		return f
	}
	return d
}

func orDefaultInt(v, d int) int {
	if v == 0 {
		return d
	}
	return v
}

func orDefaultFloat(v, d float64) float64 {
	if v == 0 {
		return d
	}
	return v
}
