package sessions

import (
	"bytes"
	"context"
	"encoding/json"
	"os"
	"regexp"
	"strconv"
	"strings"
	"time"

	"github.com/ybz21/Roami/internal/api/conversations"
	"github.com/ybz21/Roami/internal/api/inbox"
	sessionbackend "github.com/ybz21/Roami/internal/session/backend"
	sessmeta "github.com/ybz21/Roami/internal/session/store"
)

// 会话事件（24 稿 §6）：从终端状态生成通知——
//   session.waiting  屏上出现等你的选择框（抓屏，连续两轮为真才发；回到不等就复位）
//   session.done     Claude 一轮说完了（转录最后一条 assistant 是 end_turn 且不在等你）
//   session.error    agent 进程没了、屏上还留着报错
// 5s 一轮；启动那一轮只登记不发（进程一重启就把早已在等的再推一遍是噪音）。
// event → 收件箱落库 + Web Push 广播。

type sessionEventState struct {
	streak   int
	notified bool
	lastTurn string // 已经通知过的那条 end_turn 的 uuid
	hadAgent bool
}

// lastTurnInfo 转录里最后一条 assistant 的摘要；没有就 key 为空
type lastTurnInfo struct {
	key  string
	stop string // end_turn | tool_use | …
	text string
	at   time.Time
}

type sessionEvents struct {
	state  map[string]sessionEventState
	seeded bool
}

func newSessionEvents() *sessionEvents { return &sessionEvents{state: map[string]sessionEventState{}} }

var yesNoPat = regexp.MustCompile(`(?i)\((?:y/n|yes/no|y/N|Y/n)\)|\[y/n\]`)
var yesFirst = regexp.MustCompile(`(?i)^(yes|allow|approve|ok|continue|proceed|是|允许|确认|继续)\b`)
var errorTail = regexp.MustCompile(`(?i)\b(error|panic|fatal|killed|failed|traceback)\b|exit (?:status |code )?[1-9]|已终止|错误`)

// observeInput 一轮观察的原料，全部由调用方给（便于测试）
type observeInput struct {
	sessions map[string]string              // 活会话 name → label
	capture  func(name string) string       // 抓屏
	agents   map[string]bool                // 这一轮哪些会话里跑着 agent
	lastTurn func(name string) lastTurnInfo // Claude 转录最后一条 assistant
}

func (e *sessionEvents) observe(in observeInput) []inbox.PushPayload {
	var out []inbox.PushPayload
	for name := range e.state {
		if _, ok := in.sessions[name]; !ok {
			delete(e.state, name)
		}
	}
	for name, label := range in.sessions {
		cap := in.capture(name)
		st := e.state[name]
		waiting := SessionWaiting(cap)

		// ── 等你 ──
		if !waiting {
			st.streak, st.notified = 0, false
		} else {
			st.streak++
			if !e.seeded {
				st.streak, st.notified = 2, true
			}
			if st.streak >= 2 && !st.notified {
				st.notified = true
				p := inbox.PushPayload{Type: "session.waiting", Session: name, Label: label, Title: label, Body: waitingSummary(cap, 140)}
				if _, opts, ok := waitingPrompt(cap); (ok && len(opts) > 0 && yesFirst.MatchString(opts[0])) || yesNoPat.MatchString(waitStripCtl(cap)) {
					p.Actions = []string{"allow", "deny"}
				}
				out = append(out, p)
			}
		}

		// ── 做完了：Claude 转录最后一条 assistant 是 end_turn。在等你的不算（那是问题，上面已经发过）──
		if in.lastTurn != nil {
			lt := in.lastTurn(name)
			if lt.key != "" && lt.key != st.lastTurn {
				if lt.stop == "end_turn" && !waiting && e.seeded && time.Since(lt.at) < 10*time.Minute {
					out = append(out, inbox.PushPayload{Type: "session.done", Session: name, Label: label, Title: label, Body: oneLine(lt.text, 140)})
				}
				st.lastTurn = lt.key
			}
		}

		// ── 出错了：上一轮有 agent、这一轮没了，屏上还留着报错 ──
		has := in.agents[name]
		if st.hadAgent && !has && e.seeded {
			tail := SessionTail(cap, 140)
			if errorTail.MatchString(waitStripCtl(cap)) {
				out = append(out, inbox.PushPayload{Type: "session.error", Session: name, Label: label, Title: label, Body: tail})
			}
		}
		st.hadAgent = has
		e.state[name] = st
	}
	e.seeded = true
	return out
}

// oneLine 通知正文：去掉 markdown 换行和标题符，截到 max 个字
func oneLine(s string, max int) string {
	s = strings.NewReplacer("\n", " ", "\r", " ", "**", "", "`", "").Replace(strings.TrimSpace(s))
	s = strings.Join(strings.Fields(s), " ")
	if r := []rune(s); len(r) > max {
		return string(r[:max]) + "…"
	}
	return s
}

// claudeLastTurn 读转录尾部最后一条 assistant 行。只看末尾 64KB：一行 assistant 通常几 KB。
func claudeLastTurn(file string) lastTurnInfo {
	if file == "" {
		return lastTurnInfo{}
	}
	f, err := os.Open(file)
	if err != nil {
		return lastTurnInfo{}
	}
	defer f.Close()
	st, err := f.Stat()
	if err != nil {
		return lastTurnInfo{}
	}
	const tailBytes = 64 << 10
	off := st.Size() - tailBytes
	if off < 0 {
		off = 0
	}
	buf := make([]byte, st.Size()-off)
	if _, err := f.ReadAt(buf, off); err != nil && len(buf) == 0 {
		return lastTurnInfo{}
	}
	lines := bytes.Split(buf, []byte("\n"))
	for i := len(lines) - 1; i >= 0; i-- {
		l := bytes.TrimSpace(lines[i])
		if len(l) == 0 || !bytes.Contains(l, []byte(`"type":"assistant"`)) {
			continue
		}
		var row struct {
			Type      string `json:"type"`
			UUID      string `json:"uuid"`
			Timestamp string `json:"timestamp"`
			Message   struct {
				StopReason string `json:"stop_reason"`
				Content    []struct {
					Type string `json:"type"`
					Text string `json:"text"`
				} `json:"content"`
			} `json:"message"`
		}
		if json.Unmarshal(l, &row) != nil || row.Type != "assistant" {
			continue
		}
		var texts []string
		for _, b := range row.Message.Content {
			if b.Type == "text" && b.Text != "" {
				texts = append(texts, b.Text)
			}
		}
		at, _ := time.Parse(time.RFC3339Nano, row.Timestamp)
		return lastTurnInfo{key: row.UUID, stop: row.Message.StopReason, text: strings.Join(texts, " "), at: at}
	}
	return lastTurnInfo{}
}

// SessionEventLoop 后台探测循环
func (a *Handler) SessionEventLoop() {
	ev := newSessionEvents()
	t := time.NewTicker(5 * time.Second)
	defer t.Stop()
	var openCodeAt time.Time
	var openCodeActive map[string]bool
	openCodeDirs := map[string]string{}
	reviewProbes := map[string]idleReviewProbe{}
	// 转录文件按 (会话, pid) 缓存：pickTranscript 要扫目录，不必每 5s 扫一遍
	type fileKey struct {
		name string
		pid  int
	}
	files := map[fileKey]string{}
	var activities conversations.ActivityTranscripts
	rt := lifecycleRuntime(context.Background())
	meta := sessmeta.New(rt.HomeDir)
	meta.DataDir = rt.DataDir
	healedHosts := map[string]string{}
	for range t.C {
		nativeRows, err := a.ObserveNativeSummaries(context.Background())
		if err != nil {
			continue
		}
		healByHost := map[string][]string{}
		for _, row := range nativeRows {
			if row.Status == sessionbackend.StatusAlive && row.Backend == sessionbackend.BackendNative && row.HostInstanceID != "" {
				if healedHosts[row.ID] != row.HostInstanceID {
					healByHost[row.HostInstanceID] = append(healByHost[row.HostInstanceID], row.ID)
					healedHosts[row.ID] = row.HostInstanceID
				}
			}
		}
		for hostID, ids := range healByHost {
			meta.ReconcileHostRestartAlive(string(sessionbackend.BackendNative), hostID, ids)
		}
		sessions := make(map[string]string, len(nativeRows))
		allSessions := make(map[string]string, len(nativeRows))
		rows := make(map[string]RosterItem, len(nativeRows))
		reviewAuthors := make(map[string]bool, len(nativeRows))
		lineage := meta.Lineage()
		for _, row := range nativeRows {
			if row.Status != sessionbackend.StatusAlive || strings.HasPrefix(row.ID, "_ttmux-") {
				continue
			}
			label := row.Label
			if label == "" {
				label = row.ID
			}
			allSessions[row.ID] = label
			reviewAuthors[row.ID] = true
			if parent := lineage[row.ID].Parent; parent != "" {
				reviewAuthors[parent] = true
			}
			if row.HostInstanceID == "" {
				continue
			}
			sessions[row.ID] = label
			rows[row.ID] = RosterItem{
				Name:           row.ID,
				Label:          label,
				HostInstanceID: row.HostInstanceID,
				Created:        strconv.FormatInt(row.CreatedAt.Unix(), 10),
				LastActivity:   json.RawMessage(strconv.FormatInt(row.LastActivityAt.Unix(), 10)),
			}
		}
		panes := a.NativeAgentPanes(context.Background(), nativeRows)
		agentPanes := make(map[string]conversations.AgentProcess, len(panes))
		procs, _ := conversations.AgentProcesses(panes, false, agentPanes)
		for i := range panes {
			panes[i].Agent = agentPanes[panes[i].ID]
		}
		now := time.Now()
		lockDir := ""
		if a.Lifecycle != nil {
			lockDir = a.Lifecycle.LockDir
		}
		observe := func(name string) (sessionbackend.SessionState, bool) {
			return a.NativeSession(context.Background(), name)
		}
		activities = activities.Sample(panes, now, func(name, kind string) (string, bool) {
			if observed, ok := observe(name); ok {
				return conversations.TerminalTranscriptBinding(observed, kind)
			}
			return "", false
		}, lockDir, observe)
		if time.Since(openCodeAt) >= 10*time.Second {
			openCodeActive = conversations.ScanOpenCodeActive(procs, openCodeDirs)
			openCodeAt = time.Now()
		}
		agents := map[string]bool{}
		for name, p := range procs {
			agents[name] = p.Kind != ""
		}
		type screenCap struct {
			text          string
			width, height int
			ok            bool
		}
		caps := make(map[string]screenCap, len(sessions))
		captureFull := func(name string) screenCap {
			if c, ok := caps[name]; ok {
				return c
			}
			text, width, height, ok := a.CaptureAgentScreenWithSize(context.Background(), name, 60, true)
			c := screenCap{text: text, width: width, height: height, ok: ok}
			caps[name] = c
			return c
		}
		capture := func(name string) string {
			return captureFull(name).text
		}
		observedAt := now.Unix()
		lastTurn := func(name string) lastTurnInfo {
			p, ok := procs[name]
			if !ok || p.Kind != "claude" {
				return lastTurnInfo{}
			}
			k := fileKey{name, p.Pid}
			file, cached := files[k]
			if !cached {
				if observed, ok := a.NativeSession(context.Background(), name); ok {
					file = conversations.FindClaudeSessionTranscript(observed, p)
				}
				if file != "" {
					files[k] = file
				}
			}
			return claudeLastTurn(file)
		}
		for _, p := range ev.observe(observeInput{sessions: sessions, capture: capture, agents: agents, lastTurn: lastTurn}) {
			if a.PublishEvent != nil {
				a.PublishEvent(p)
			}
		}
		panesBySession := make(map[string][]conversations.Pane, len(sessions))
		paneSession := make(map[string]string, len(panes))
		for _, pane := range panes {
			if c, ok := caps[pane.Session]; ok && c.ok {
				pane.Width, pane.Height = c.width, c.height
			}
			panesBySession[pane.Session] = append(panesBySession[pane.Session], pane)
			paneSession[pane.ID] = pane.Session
		}
		capturePane := func(paneID string) (string, bool) {
			name, ok := paneSession[paneID]
			if !ok {
				return "", false
			}
			c := captureFull(name)
			return c.text, c.ok
		}
		now = time.Now()
		for name := range sessions {
			cap := capture(name)
			prior, _ := a.Live.get(name)
			activity := prior.Activity.observe(rows[name], panesBySession[name], observedAt, capturePane)
			snap := liveSnap{Waiting: SessionWaiting(cap), At: now, Activity: activity}
			if p, ok := procs[name]; ok && p.Kind != "" {
				snap.Agent = p.Kind
				snap.Busy = screenBusy(cap) || (p.Kind == "opencode" && openCodeActive[name])
			}
			if snap.Waiting {
				snap.Tail = waitingSummary(cap, 100)
				_, opts, ok := waitingPrompt(cap)
				snap.YesNo = (ok && len(opts) > 0 && yesFirst.MatchString(opts[0])) || yesNoPat.MatchString(waitStripCtl(cap))
			} else {
				snap.Tail = SessionTail(cap, 100)
			}
			a.Live.set(name, snap)
		}
		for _, row := range nativeRows {
			if row.Status == sessionbackend.StatusAlive && row.AgentKind != "" && row.HostInstanceID == "" {
				a.Live.set(row.ID, liveSnap{
					Agent:   row.AgentKind,
					Busy:    row.Running,
					Waiting: row.Waiting,
					At:      now,
				})
			}
		}
		a.Live.prune(allSessions)
		for id := range healedHosts {
			if _, ok := allSessions[id]; !ok {
				delete(healedHosts, id)
			}
		}
		a.driveSessionReviews(allSessions, reviewAuthors, nil, reviewProbes, now)
		for k := range files { // 进程换了就丢缓存
			if p, ok := procs[k.name]; !ok || p.Pid != k.pid {
				delete(files, k)
			}
		}
	}
}
