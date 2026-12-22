// screencast_input.go：入站控制消息分发及鼠标/键盘/滚轮/选区/剪贴板翻译。
package browser

import (
	"encoding/json"
	"fmt"
	"sync"
)

// browserClip 是全局共享的浏览器内部剪贴板，在前端无本机剪贴板权限时兜底粘贴。
var browserClip struct {
	mu   sync.Mutex
	text string
}

type ctrlEvent struct {
	Type      string  `json:"type"`
	Sub       string  `json:"sub"`
	X         float64 `json:"x"`
	Y         float64 `json:"y"`
	Button    string  `json:"button"`
	Buttons   int     `json:"buttons"`
	X1        float64 `json:"x1"`
	Y1        float64 `json:"y1"`
	X2        float64 `json:"x2"`
	Y2        float64 `json:"y2"`
	DeltaX    float64 `json:"deltaX"`
	DeltaY    float64 `json:"deltaY"`
	Key       string  `json:"key"`
	Text      string  `json:"text"`
	Modifiers int     `json:"modifiers"`
	URL       string  `json:"url"`
	T         float64 `json:"t"`
	N         uint16  `json:"n"`
	Mobile    bool    `json:"mobile"`
	MW        int     `json:"mw"`
	MH        int     `json:"mh"`
	DPR       float64 `json:"dpr"`
	UA        string  `json:"ua"`
	Auto      bool    `json:"auto"`
	Q         int     `json:"q"`
}

// keyInfo 把非可打印的常用 DOM KeyboardEvent.key 映射到 CDP (code, vk, text)。
func keyInfo(key string) (code string, vk int, text string) {
	switch key {
	case "Enter":
		return "Enter", 13, "\r"
	case "Tab":
		return "Tab", 9, "\t"
	case "Backspace":
		return "Backspace", 8, ""
	case "Delete":
		return "Delete", 46, ""
	case "Escape":
		return "Escape", 27, ""
	case "ArrowLeft":
		return "ArrowLeft", 37, ""
	case "ArrowUp":
		return "ArrowUp", 38, ""
	case "ArrowRight":
		return "ArrowRight", 39, ""
	case "ArrowDown":
		return "ArrowDown", 40, ""
	case "Home":
		return "Home", 36, ""
	case "End":
		return "End", 35, ""
	case "PageUp":
		return "PageUp", 33, ""
	case "PageDown":
		return "PageDown", 34, ""
	}
	return "", 0, ""
}

func (s *screencastSession) handleCtrl(data []byte) {
	var ev ctrlEvent
	if json.Unmarshal(data, &ev) != nil {
		return
	}
	switch ev.Type {
	case "ping":
		_ = s.sink.writeText(map[string]any{"type": "pong", "t": ev.T})
		return
	case "ack":
		if d, matched := s.sink.onAck(ev.N); matched {
			s.mu.Lock()
			if s.ewma == 0 {
				s.ewma = d
			} else {
				s.ewma = s.ewma*0.7 + d*0.3
			}
			s.mu.Unlock()
		}
		return
	case "nav":
		if ev.URL != "" {
			touchTabActivity(s.mainFrameID, false)
			s.conn.send("Page.navigate", map[string]any{"url": ev.URL})
			s.scheduleForceFrame()
		}
		return
	case "refresh":
		s.scheduleForceFrame()
		return
	case "emulate":
		s.handleEmulate(&ev)
		return
	case "quality":
		s.handleQuality(&ev)
		return
	}
	if !s.control {
		return
	}
	switch ev.Type {
	case "paste":
		touchTabActivity(s.mainFrameID, false)
		s.handlePaste(&ev)
	case "copy":
		touchTabActivity(s.mainFrameID, false)
		s.handleCopy()
	case "mouse":
		touchTabActivity(s.mainFrameID, false)
		s.handleMouse(&ev)
	case "select":
		touchTabActivity(s.mainFrameID, false)
		s.handleSelect(&ev)
	case "wheel":
		touchTabActivity(s.mainFrameID, false)
		s.handleWheel(&ev)
	case "key":
		touchTabActivity(s.mainFrameID, false)
		s.handleKey(&ev)
	}
}

// handleQuality 在同一连接现场切画质，避免重连重置 device metrics 引起视口跳动。
func (s *screencastSession) handleQuality(ev *ctrlEvent) {
	var l lvl
	if ev.Auto {
		s.mu.Lock()
		s.auto = true
		s.ewma = 0
		l = ladder[s.level]
		s.mu.Unlock()
	} else {
		q := clampQuality(ev.Q)
		s.mu.Lock()
		s.auto = false
		s.cur = lvl{q: q, w: 3840, h: 2160, nth: 1, name: "手动"}
		l = s.cur
		s.mu.Unlock()
	}
	s.applyLevel(l)
	_ = s.sink.writeText(map[string]any{"type": "level", "q": l.q, "name": l.name})
}

func (s *screencastSession) handlePaste(ev *ctrlEvent) {
	text := ev.Text
	if text == "" {
		browserClip.mu.Lock()
		text = browserClip.text
		browserClip.mu.Unlock()
	}
	if text != "" {
		s.conn.send("Input.insertText", map[string]any{"text": text})
		s.scheduleForceFrame()
	}
}

func (s *screencastSession) handleCopy() {
	// 依次取 window 选区、当前焦点输入控件选区、兜底扫描所有 input/textarea（失焦后仍保留 selectionStart/End）。
	id := s.conn.sendID("Runtime.evaluate", map[string]any{
		"expression": `(function(){var s=window.getSelection().toString();if(s)return s;` +
			`function pick(a){return a&&(a.tagName==='INPUT'||a.tagName==='TEXTAREA')&&a.selectionStart!=null&&a.selectionEnd>a.selectionStart?a.value.substring(a.selectionStart,a.selectionEnd):'';}` +
			`var r=pick(document.activeElement);if(r)return r;` +
			`var els=document.querySelectorAll('input,textarea');` +
			`for(var i=0;i<els.length;i++){r=pick(els[i]);if(r)return r;}return '';})()`,
		"returnByValue": true,
	})
	s.mu.Lock()
	s.copyReqID = id
	s.mu.Unlock()
}

func (s *screencastSession) handleMouse(ev *ctrlEvent) {
	t := map[string]string{"down": "mousePressed", "up": "mouseReleased", "move": "mouseMoved"}[ev.Sub]
	if t == "" {
		return
	}
	s.hideCursorForUser()
	p := map[string]any{"type": t, "x": ev.X, "y": ev.Y, "modifiers": ev.Modifiers}
	if ev.Sub != "move" {
		btn := ev.Button
		if btn == "" {
			btn = "left"
		}
		p["button"] = btn
		// CDP 不自动合成 clickCount，按 500ms / 24px 窗口自行累计以触发 dblclick/三击。
		s.inputMu.Lock()
		if ev.Sub == "down" {
			now := nowMs()
			if s.clickStreak > 0 && btn == s.lastClickBtn && now-s.lastClickAt <= 500 &&
				absFloat(ev.X-s.lastClickX) <= 24 && absFloat(ev.Y-s.lastClickY) <= 24 {
				s.clickStreak++
			} else {
				s.clickStreak = 1
			}
			s.lastClickAt, s.lastClickX, s.lastClickY, s.lastClickBtn = now, ev.X, ev.Y, btn
			p["buttons"] = 1
		} else {
			p["buttons"] = 0
		}
		p["clickCount"] = s.clickStreak
		s.inputMu.Unlock()
	} else {
		p["buttons"] = ev.Buttons
	}
	s.conn.send("Input.dispatchMouseEvent", p)
	if ev.Sub != "move" {
		s.scheduleForceFrame()
	}
}

func (s *screencastSession) handleSelect(ev *ctrlEvent) {
	// headless 下合成鼠标拖选无效，改用 caretRangeFromPoint 按起止坐标建立选区 Range。
	s.conn.send("Runtime.evaluate", map[string]any{
		"expression": fmt.Sprintf(`(function(x1,y1,x2,y2){var s=window.getSelection();s.removeAllRanges();`+
			`var a=document.caretRangeFromPoint(x1,y1),b=document.caretRangeFromPoint(x2,y2);if(!a||!b)return;`+
			`var r=document.createRange();r.setStart(a.startContainer,a.startOffset);r.setEnd(b.startContainer,b.startOffset);`+
			`if(r.collapsed){r.setStart(b.startContainer,b.startOffset);r.setEnd(a.startContainer,a.startOffset);}`+
			`s.addRange(r);})(%g,%g,%g,%g)`, ev.X1, ev.Y1, ev.X2, ev.Y2),
	})
	s.scheduleForceFrame()
}

func (s *screencastSession) handleWheel(ev *ctrlEvent) {
	s.conn.send("Input.dispatchMouseEvent", map[string]any{
		"type": "mouseWheel", "x": ev.X, "y": ev.Y,
		"deltaX": ev.DeltaX, "deltaY": ev.DeltaY, "modifiers": ev.Modifiers,
	})
	s.scheduleForceFrame()
}

func (s *screencastSession) handleKey(ev *ctrlEvent) {
	if ev.Sub == "char" {
		if ev.Text != "" {
			s.conn.send("Input.insertText", map[string]any{"text": ev.Text})
			s.scheduleForceFrame()
		}
		return
	}
	typ := "keyDown"
	if ev.Sub == "up" {
		typ = "keyUp"
	}
	code, vk, text := keyInfo(ev.Key)
	p := map[string]any{
		"type": typ, "key": ev.Key, "code": code,
		"windowsVirtualKeyCode": vk, "nativeVirtualKeyCode": vk,
		"modifiers": ev.Modifiers,
	}
	if text != "" {
		p["text"] = text
	}
	s.conn.send("Input.dispatchKeyEvent", p)
	if ev.Sub == "up" {
		s.scheduleForceFrame()
	}
}
