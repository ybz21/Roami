// screencast_tabs.go：前台标签跟随同步与同会话设备/视口模拟生命周期。
package browser

import "time"

var frontWatchInterval = 1 * time.Second

// watchFrontTabsLoop 将当前活跃标签同步给前端：经后端激活的标签通过 frontNotify 即时唤醒，
// 同时保留定时 /json 顺序检查兜底绕过后端直连 CDP（如 chrome-cli）的切页行为。
func (s *screencastSession) watchFrontTabsLoop() {
	lastGen := uint64(0)
	lastOrderFirst := ""
	needsWakeID := ""
	synced := false
	tick := time.NewTicker(frontWatchInterval)
	defer tick.Stop()
	for {
		_, gen, frontChanged := frontSnapshot()
		if !synced || gen == lastGen {
			select {
			case <-s.done:
				return
			case <-frontChanged:
			case <-tick.C:
			}
		} else {
			select {
			case <-s.done:
				return
			default:
			}
		}
		pages := listPagesContext(s.ctx)
		if len(pages) == 0 {
			_, lastGen, _ = frontSnapshot()
			continue
		}
		if lastOrderFirst == "" {
			lastOrderFirst = pages[0].ID
			if !ensureTabAwakeAndTouch(pages[0].ID, false) {
				needsWakeID = pages[0].ID
			}
		} else if pages[0].ID != lastOrderFirst {
			prev := lastOrderFirst
			lastOrderFirst = pages[0].ID
			markFront(pages[0].ID)
			if hasTargetID(pages, prev) {
				touchTabActivity(prev, false)
			}
			if ensureTabAwakeAndTouch(pages[0].ID, false) {
				needsWakeID = ""
			} else {
				needsWakeID = pages[0].ID
			}
		} else if needsWakeID != "" && needsWakeID == pages[0].ID {
			if ensureTabAwakeAndTouch(pages[0].ID, false) {
				needsWakeID = ""
			}
		}
		id, curGen, _ := frontSnapshot()
		if synced && curGen == lastGen {
			continue
		}
		lastGen = curGen
		var active *target
		for i := range pages {
			if pages[i].ID == id {
				active = &pages[i]
				break
			}
		}
		if active == nil {
			active = &pages[0]
		}
		synced = true
		list := make([]map[string]any, 0, len(pages))
		for _, p := range pages {
			list = append(list, map[string]any{"id": p.ID, "title": p.Title, "url": p.URL})
		}
		if s.sink.writeText(map[string]any{"type": "active", "id": active.ID, "url": active.URL, "tabs": list}) != nil {
			return
		}
	}
}

func (s *screencastSession) setFrameSize(w, h int) {
	if w <= 0 || h <= 0 {
		return
	}
	s.mu.Lock()
	s.frameW, s.frameH = w, h
	s.mu.Unlock()
}

// applyMobile 与 applyDesktop 在同一 CDP 会话内现场切换视口覆盖，避免重连导致旧会话 defer 清理与新连接竞态。
func (s *screencastSession) applyMobile(mw, mh int, dpr float64, ua string) {
	s.setFrameSize(mw, mh)
	metrics := map[string]any{
		"width": mw, "height": mh, "deviceScaleFactor": dpr, "mobile": true,
		"screenWidth": mw, "screenHeight": mh,
	}
	s.mu.Lock()
	s.expW, s.expH = mw, mh
	s.reassert = func() { s.conn.send("Emulation.setDeviceMetricsOverride", metrics) }
	s.mu.Unlock()
	s.conn.send("Emulation.setDeviceMetricsOverride", metrics)
	s.conn.send("Emulation.setTouchEmulationEnabled", map[string]any{"enabled": true, "maxTouchPoints": 5})
	s.conn.send("Emulation.setEmitTouchEventsForMouse", map[string]any{"enabled": true, "configuration": "mobile"})
	if ua != "" {
		s.conn.send("Emulation.setUserAgentOverride", map[string]any{"userAgent": ua})
	}
}

func (s *screencastSession) applyDesktop(w, h int, dpr float64) {
	if w <= 0 || h <= 0 {
		s.mu.Lock()
		s.expW, s.expH, s.reassert = 0, 0, nil
		s.mu.Unlock()
		s.conn.send("Emulation.clearDeviceMetricsOverride", nil)
	} else {
		s.setFrameSize(w, h)
		metrics := map[string]any{
			"width": w, "height": h, "deviceScaleFactor": dpr, "mobile": false,
			"screenWidth": w, "screenHeight": h,
		}
		s.mu.Lock()
		s.expW, s.expH = w, h
		s.reassert = func() { s.conn.send("Emulation.setDeviceMetricsOverride", metrics) }
		s.mu.Unlock()
		s.conn.send("Emulation.setDeviceMetricsOverride", metrics)
	}
	s.conn.send("Emulation.setTouchEmulationEnabled", map[string]any{"enabled": false})
	s.conn.send("Emulation.setEmitTouchEventsForMouse", map[string]any{"enabled": false})
	if s.defaultUA != "" {
		// CDP 无 clearUserAgentOverride，切回桌面需显式复位为浏览器原生 UA。
		s.conn.send("Emulation.setUserAgentOverride", map[string]any{"userAgent": s.defaultUA})
	}
}

func (s *screencastSession) clearEmulation() {
	s.mu.Lock()
	s.expW, s.expH, s.reassert = 0, 0, nil
	s.mu.Unlock()
	s.conn.send("Emulation.clearDeviceMetricsOverride", nil)
	s.conn.send("Emulation.setTouchEmulationEnabled", map[string]any{"enabled": false})
	s.conn.send("Emulation.setEmitTouchEventsForMouse", map[string]any{"enabled": false})
	if s.defaultUA != "" {
		s.conn.send("Emulation.setUserAgentOverride", map[string]any{"userAgent": s.defaultUA})
	}
}

func (s *screencastSession) initEmulation() {
	if !s.opts.mobile {
		return
	}
	s.applyMobile(orDefaultInt(s.opts.mw, 390), orDefaultInt(s.opts.mh, 844), orDefaultFloat(s.opts.dpr, 3), s.opts.ua)
	s.emulateMu.Lock()
	s.overrideOn = true
	s.prevMobile = true
	s.prevUA = s.opts.ua
	s.emulateMu.Unlock()
}

func (s *screencastSession) cleanupEmulation() {
	s.emulateMu.Lock()
	on := s.overrideOn
	s.overrideOn = false
	s.emulateMu.Unlock()
	if on {
		s.clearEmulation()
	}
}

func (s *screencastSession) handleEmulate(ev *ctrlEvent) {
	s.emulateMu.Lock()
	needReload := ev.Mobile != s.prevMobile || ev.UA != s.prevUA
	s.prevMobile = ev.Mobile
	s.prevUA = ev.UA
	if ev.Mobile {
		s.overrideOn = true
	} else {
		s.overrideOn = ev.MW > 0 && ev.MH > 0
	}
	s.emulateMu.Unlock()

	if ev.Mobile {
		mw, mh, dpr := orDefaultInt(ev.MW, 390), orDefaultInt(ev.MH, 844), orDefaultFloat(ev.DPR, 3)
		s.applyMobile(mw, mh, dpr, ev.UA)
	} else {
		s.applyDesktop(ev.MW, ev.MH, orDefaultFloat(ev.DPR, 1))
	}
	if needReload {
		s.conn.send("Page.reload", nil)
	}
	s.scheduleForceFrame()
}
