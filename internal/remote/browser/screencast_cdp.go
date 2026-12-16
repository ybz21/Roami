// screencast_cdp.go：单页 CDP 连接、入站事件/帧消费、渲染器探活与虚拟光标注入。
package browser

import (
	"encoding/json"
	"sync"
	"time"

	"github.com/gorilla/websocket"
)

var (
	rendererProbeInterval     = 3 * time.Second
	rendererProbeTimeout      = 9 * time.Second
	rendererNavigationTimeout = 30 * time.Second
)

// cursorScript 注入被镜像页以展示 agent/远端点击轨迹；__bladeCur 防重复注入，
// __bladeCurHide 供人工接管期间短暂抑制，避免与系统光标重影。
const cursorScript = `(() => {
  if (window.__bladeCur) return; window.__bladeCur = 1;
  const cur = document.createElement('div');
  cur.style.cssText = 'position:fixed;left:0;top:0;z-index:2147483647;width:14px;height:14px;' +
    'margin:-7px 0 0 -7px;border-radius:50%;background:radial-gradient(circle,#4d9bff 0%,#1f6feb 60%,rgba(31,111,235,0) 100%);' +
    'box-shadow:0 0 10px 3px rgba(31,111,235,.6);pointer-events:none;opacity:0;transition:opacity .3s;will-change:transform';
  const style = document.createElement('style');
  style.textContent = '@keyframes __bladeRip{from{transform:scale(.35);opacity:.95}to{transform:scale(2.4);opacity:0}}';
  const mount = () => {
    (document.head || document.documentElement).appendChild(style);
    (document.body || document.documentElement).appendChild(cur);
  };
  if (document.body) mount(); else addEventListener('DOMContentLoaded', mount);
  let hideTimer;
  let suppressUntil = 0;
  window.__bladeCurHide = (ms) => { suppressUntil = Date.now() + (ms || 1200); cur.style.opacity = '0'; };
  const show = (x, y) => {
    if (Date.now() < suppressUntil) return;
    cur.style.transform = 'translate(' + x + 'px,' + y + 'px)';
    cur.style.opacity = '1';
    clearTimeout(hideTimer);
    hideTimer = setTimeout(() => { cur.style.opacity = '0'; }, 2000);
  };
  addEventListener('mousemove', (e) => show(e.clientX, e.clientY), { capture: true, passive: true });
  addEventListener('mousedown', (e) => {
    if (Date.now() < suppressUntil) return;
    show(e.clientX, e.clientY);
    const rip = document.createElement('div');
    rip.style.cssText = 'position:fixed;z-index:2147483646;left:' + (e.clientX - 12) + 'px;top:' + (e.clientY - 12) +
      'px;width:24px;height:24px;border-radius:50%;border:3px solid #1f6feb;pointer-events:none;' +
      'animation:__bladeRip .5s ease-out forwards';
    (document.body || document.documentElement).appendChild(rip);
    setTimeout(() => rip.remove(), 600);
  }, { capture: true, passive: true });
})()`

// cdp 是到单个 page 目标的 CDP 连接；WriteJSON 非并发安全，故加锁串行写。
type cdp struct {
	ws *websocket.Conn
	mu sync.Mutex
	id int
}

func (c *cdp) send(method string, params map[string]any) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.id++
	_ = c.ws.WriteJSON(map[string]any{"id": c.id, "method": method, "params": params})
}

// sendID 同 send，但返回本次请求的 CDP id，用于在读循环里匹配回包。
func (c *cdp) sendID(method string, params map[string]any) int {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.id++
	id := c.id
	_ = c.ws.WriteJSON(map[string]any{"id": id, "method": method, "params": params})
	return id
}

type cdpMessage struct {
	ID     int    `json:"id"`
	Method string `json:"method"`
	Params struct {
		Data      string `json:"data"`
		SessionID int    `json:"sessionId"`
		FrameID   string `json:"frameId"`
		Frame     struct {
			ID       string `json:"id"`
			ParentID string `json:"parentId"`
		} `json:"frame"`
		Metadata struct {
			DeviceWidth  float64 `json:"deviceWidth"`
			DeviceHeight float64 `json:"deviceHeight"`
		} `json:"metadata"`
	} `json:"params"`
	Result struct {
		Result struct {
			Value string `json:"value"`
		} `json:"result"`
	} `json:"result"`
}

func (s *screencastSession) initPage() {
	s.conn.send("Page.enable", nil)
	s.conn.send("Page.addScriptToEvaluateOnNewDocument", map[string]any{"source": cursorScript})
	s.conn.send("Runtime.evaluate", map[string]any{"expression": cursorScript})
}

func (s *screencastSession) hideCursorForUser() {
	now := nowMs()
	s.inputMu.Lock()
	if now-s.lastCurHide < 500 {
		s.inputMu.Unlock()
		return
	}
	s.lastCurHide = now
	s.inputMu.Unlock()
	s.conn.send("Runtime.evaluate", map[string]any{"expression": "window.__bladeCurHide&&window.__bladeCurHide(1500)"})
}

func (s *screencastSession) readCDPLoop() {
	defer s.shutdown()
	for {
		_, data, err := s.conn.ws.ReadMessage()
		if err != nil {
			return
		}
		var msg cdpMessage
		if json.Unmarshal(data, &msg) != nil {
			continue
		}
		if msg.Method == "Page.screencastFrame" {
			s.handleScreencastFrame(&msg)
			continue
		}
		s.handleNonFrameMessage(&msg)
	}
}

func (s *screencastSession) handleNonFrameMessage(msg *cdpMessage) {
	// Page.enable replays an in-flight navigation even when the new JS context is not ready.
	navigationChanged := false
	s.mu.Lock()
	if msg.Method == "Page.frameStartedNavigating" && msg.Params.FrameID == s.mainFrameID {
		s.navigationAt = time.Now()
		s.navigationTimedOut = false
		navigationChanged = true
	}
	committed := msg.Method == "Page.frameNavigated" && msg.Params.Frame.ID == s.mainFrameID && msg.Params.Frame.ParentID == ""
	stopped := msg.Method == "Page.frameStoppedLoading" && msg.Params.FrameID == s.mainFrameID
	if (committed || stopped) && !s.navigationAt.IsZero() {
		s.navigationAt = time.Time{}
		s.navigationTimedOut = false
		s.probeID = 0 // Probe the new context; old responses may still arrive.
		navigationChanged = true
	}
	loading := !s.navigationAt.IsZero()
	s.mu.Unlock()
	if navigationChanged {
		_ = s.sink.writeText(map[string]any{"type": "navigation", "loading": loading})
	}

	if msg.Method == "Page.windowOpen" {
		_ = s.sink.writeText(map[string]any{"type": "newtab"})
		return
	}
	if msg.ID == 0 {
		return
	}

	s.mu.Lock()
	if msg.ID == s.probeID {
		s.probeID = 0
	}
	hit := s.copyReqID != 0 && msg.ID == s.copyReqID
	if hit {
		s.copyReqID = 0
	}
	s.mu.Unlock()
	if hit {
		txt := msg.Result.Result.Value
		browserClip.mu.Lock()
		browserClip.text = txt
		browserClip.mu.Unlock()
		_ = s.sink.writeText(map[string]any{"type": "copied", "text": txt})
	}
}

func (s *screencastSession) handleScreencastFrame(msg *cdpMessage) {
	s.conn.send("Page.screencastFrameAck", map[string]any{"sessionId": msg.Params.SessionID})
	var heal func()
	s.mu.Lock()
	w, h := int(msg.Params.Metadata.DeviceWidth), int(msg.Params.Metadata.DeviceHeight)
	if w > 0 && h > 0 {
		s.frameW, s.frameH = w, h
	} else {
		w, h = s.frameW, s.frameH
	}
	// 视口自愈：外部会话（如 chrome-cli）踩掉 device metrics 覆盖时，丢弃异常帧并防抖抢回。
	mismatched := s.expW > 0 && w > 0 && (absInt(w-s.expW) > 2 || absInt(h-s.expH) > 2)
	if mismatched && nowMs()-s.lastReassert > 600 && s.reassert != nil {
		s.lastReassert = nowMs()
		heal = s.reassert
	}
	if !mismatched {
		s.lastStreamMs = nowMs()
		s.pending = &pendingFrame{b64: msg.Params.Data, w: w, h: h}
		s.cond.Signal()
	}
	s.mu.Unlock()
	if heal != nil {
		heal()
	}
}

func (s *screencastSession) probeLoop() {
	probeInterval, probeTimeout, navigationTimeout := rendererProbeInterval, rendererProbeTimeout, rendererNavigationTimeout
	tick := time.NewTicker(probeInterval)
	defer tick.Stop()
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
		failure := ""
		if !s.navigationAt.IsZero() {
			if !s.navigationTimedOut && time.Since(s.navigationAt) >= navigationTimeout {
				failure = "BROWSER_NAVIGATION_TIMEOUT"
				s.navigationTimedOut = true
			}
		} else if s.probeID != 0 && time.Since(s.probeAt) >= probeTimeout {
			failure = "BROWSER_PAGE_UNRESPONSIVE"
		}
		if s.probeID == 0 {
			s.probeID = s.conn.sendID("Runtime.evaluate", map[string]any{"expression": "document.readyState", "returnByValue": true})
			s.probeAt = time.Now()
		}
		s.mu.Unlock()
		if failure != "" {
			_ = s.sink.writeText(map[string]any{"type": "error", "msg": failure})
			if failure == "BROWSER_NAVIGATION_TIMEOUT" {
				continue // Keep navigation controls and the eventual error page available.
			}
			s.shutdown()
			return
		}
	}
}
