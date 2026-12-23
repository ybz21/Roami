package swarm

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/ybz21/Roami/internal/storage"
)

type fakeSentText struct {
	SessionID string
	RequestID string
	Text      string
	At        time.Time
}

type fakeRuntimeDriver struct {
	mu          sync.Mutex
	seq         int64
	sessions    map[string]RuntimeObservation
	launches    []LaunchRequest
	sent        []fakeSentText
	stopped     []string
	failLaunch  func(req LaunchRequest) error
	failStop    func(sessionID string) error
	failSend    func(sessionID, text string) error
	launchState RuntimeState
	clock       func() time.Time
}

func newFakeRuntimeDriver(clock func() time.Time) *fakeRuntimeDriver {
	if clock == nil {
		clock = time.Now
	}
	return &fakeRuntimeDriver{
		sessions:    make(map[string]RuntimeObservation),
		launchState: StateIdle,
		clock:       clock,
	}
}

func (d *fakeRuntimeDriver) Launch(_ context.Context, req LaunchRequest) (string, error) {
	d.mu.Lock()
	defer d.mu.Unlock()
	d.launches = append(d.launches, req)
	if d.failLaunch != nil {
		if err := d.failLaunch(req); err != nil {
			return "", err
		}
	}
	d.seq++
	sid := fmt.Sprintf("sess-%s-%d", req.Member.Executor, d.seq)
	state := d.launchState
	if state == "" {
		state = StateIdle
	}
	d.sessions[sid] = RuntimeObservation{
		State:          state,
		LastActivityAt: d.clock(),
	}
	return sid, nil
}

func (d *fakeRuntimeDriver) SendText(_ context.Context, sessionID, requestID, text string) error {
	d.mu.Lock()
	defer d.mu.Unlock()
	if d.failSend != nil {
		if err := d.failSend(sessionID, text); err != nil {
			return err
		}
	}
	if obs, ok := d.sessions[sessionID]; !ok || obs.State == StateOffline {
		return fmt.Errorf("session %s is offline", sessionID)
	}
	d.sent = append(d.sent, fakeSentText{
		SessionID: sessionID,
		RequestID: requestID,
		Text:      text,
		At:        d.clock(),
	})
	return nil
}

func (d *fakeRuntimeDriver) Observe(_ context.Context, sessionID string) (RuntimeObservation, error) {
	d.mu.Lock()
	defer d.mu.Unlock()
	obs, ok := d.sessions[sessionID]
	if !ok {
		return RuntimeObservation{State: StateOffline}, nil
	}
	return obs, nil
}

func (d *fakeRuntimeDriver) Stop(_ context.Context, sessionID string) error {
	d.mu.Lock()
	defer d.mu.Unlock()
	d.stopped = append(d.stopped, sessionID)
	if d.failStop != nil {
		if err := d.failStop(sessionID); err != nil {
			return err
		}
	}
	delete(d.sessions, sessionID)
	return nil
}

func (d *fakeRuntimeDriver) setState(sessionID string, state RuntimeState, lastActivity time.Time) {
	d.mu.Lock()
	defer d.mu.Unlock()
	if state == StateOffline {
		delete(d.sessions, sessionID)
		return
	}
	d.sessions[sessionID] = RuntimeObservation{
		State:          state,
		LastActivityAt: lastActivity,
	}
}

func (d *fakeRuntimeDriver) sentForSession(sessionID string) []fakeSentText {
	d.mu.Lock()
	defer d.mu.Unlock()
	var out []fakeSentText
	for _, s := range d.sent {
		if s.SessionID == sessionID {
			out = append(out, s)
		}
	}
	return out
}

func (d *fakeRuntimeDriver) allSent() []fakeSentText {
	d.mu.Lock()
	defer d.mu.Unlock()
	out := make([]fakeSentText, len(d.sent))
	copy(out, d.sent)
	return out
}

func (d *fakeRuntimeDriver) launchCount() int {
	d.mu.Lock()
	defer d.mu.Unlock()
	return len(d.launches)
}

func (d *fakeRuntimeDriver) stoppedList() []string {
	d.mu.Lock()
	defer d.mu.Unlock()
	out := make([]string, len(d.stopped))
	copy(out, d.stopped)
	return out
}

type fakeClock struct {
	mu  sync.Mutex
	cur time.Time
}

func newFakeClock(start time.Time) *fakeClock {
	return &fakeClock{cur: start}
}

func (c *fakeClock) Now() time.Time {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.cur
}

func (c *fakeClock) Advance(d time.Duration) time.Time {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.cur = c.cur.Add(d)
	return c.cur
}

func openTestServiceEnv(t *testing.T, optsModifier func(*ServiceOptions)) (*Service, *fakeRuntimeDriver, *fakeClock, string) {
	t.Helper()
	home := t.TempDir()
	projectDir := filepath.Join(t.TempDir(), "project")
	if err := os.MkdirAll(projectDir, 0o755); err != nil {
		t.Fatalf("mkdir projectDir: %v", err)
	}
	paths, err := storage.ResolvePaths(home, home)
	if err != nil {
		t.Fatalf("ResolvePaths: %v", err)
	}
	store, err := OpenStore(paths)
	if err != nil {
		t.Fatalf("OpenStore: %v", err)
	}
	t.Cleanup(func() { _ = store.Close() })

	clock := newFakeClock(time.Now().Truncate(time.Second))
	driver := newFakeRuntimeDriver(clock.Now)
	opts := ServiceOptions{
		Store:            store,
		Driver:           driver,
		IdleTickInterval: 3 * time.Minute,
		MaxMentionHops:   5,
		FlushInterval:    20 * time.Millisecond,
		CronInterval:     20 * time.Millisecond,
		TickScanInterval: 20 * time.Millisecond,
		Now:              clock.Now,
	}
	if optsModifier != nil {
		optsModifier(&opts)
	}
	svc := NewService(opts)
	return svc, driver, clock, projectDir
}

func memberByName(t *testing.T, members []MemberView, name string) MemberView {
	t.Helper()
	for _, m := range members {
		if m.Name == name {
			return m
		}
	}
	t.Fatalf("member %q not found in %+v", name, members)
	return MemberView{}
}

func TestParseMentionsExactPrefixUnicodeAndGuards(t *testing.T) {
	members := []Member{
		{ID: "m-main", Name: "总管", Role: RoleMain},
		{ID: "m-x", Name: "X维护", Role: RoleMember},
		{ID: "m-xpro", Name: "X维护Pro", Role: RoleMember},
		{ID: "m-dev", Name: "Dev", Role: RoleMember},
		{ID: "m-ret", Name: "OldBot", Role: RoleMember, Retired: true},
	}

	got := ParseMentions(
		"请@X维护Pro、@X维护！再叫一下@Main和@dev，邮件 test@dev.com 不算，@OldBot 已退，最后 @human 拍板",
		members,
		"",
	)
	if !got.MentionsHuman {
		t.Fatalf("expected MentionsHuman=true, got %+v", got)
	}
	wantWake := map[string]bool{"m-xpro": true, "m-x": true, "m-main": true, "m-dev": true}
	if len(got.WakeupMemberIDs) != len(wantWake) {
		t.Fatalf("unexpected wakeup IDs: got %v", got.WakeupMemberIDs)
	}
	for _, id := range got.WakeupMemberIDs {
		if !wantWake[id] {
			t.Fatalf("unexpected member %q in wakeup list %v", id, got.WakeupMemberIDs)
		}
	}

	// Self-mention must never self-wake; @所有人 wakes all active teammates except author.
	selfRes := ParseMentions("@X维护 自己查一下，然后通知 @所有人 和 @人类", members, "m-x")
	if !selfRes.MentionsAll || !selfRes.MentionsHuman {
		t.Fatalf("expected MentionsAll and MentionsHuman, got %+v", selfRes)
	}
	for _, id := range selfRes.WakeupMemberIDs {
		if id == "m-x" || id == "m-ret" {
			t.Fatalf("self or retired member must not be woken: %v", selfRes.WakeupMemberIDs)
		}
	}
	if len(selfRes.WakeupMemberIDs) != 3 {
		t.Fatalf("expected 3 teammates woken by @所有人, got %v", selfRes.WakeupMemberIDs)
	}

	// ASCII word boundary prevents @allowance or @dev2 from false matching @all / @dev.
	boundary := ParseMentions("@allowance @dev2 @humanity", members, "")
	if boundary.MentionsAll || boundary.MentionsHuman || len(boundary.WakeupMemberIDs) != 0 {
		t.Fatalf("expected zero matches for boundary words, got %+v", boundary)
	}
}

func TestHotSwitchClaudeCodexMCodeAndSinglePointFaultTolerance(t *testing.T) {
	ctx := context.Background()
	svc, driver, _, projectDir := openTestServiceEnv(t, nil)

	snap, err := svc.CreateSwarm(ctx, CreateSwarmRequest{
		Name:       "宣传团队",
		ProjectID:  "proj-1",
		ProjectDir: projectDir,
		Members: []AddMemberRequest{
			{Name: "Main", Role: RoleMain, Mission: "统筹内容节奏", Executor: "claude", Model: "claude-sonnet-4", StartNow: true},
			{Name: "X维护", Mission: "负责 X 发布", Executor: "claude", Model: "claude-sonnet-4", StartNow: true},
		},
	})
	if err != nil {
		t.Fatalf("CreateSwarm: %v", err)
	}
	swarmID := snap.Swarm.ID
	mainMember := memberByName(t, snap.Members, "Main")
	xMember := memberByName(t, snap.Members, "X维护")
	if mainMember.SessionID == "" || xMember.SessionID == "" {
		t.Fatalf("expected initial sessions to start, got main=%q x=%q", mainMember.SessionID, xMember.SessionID)
	}

	// Create task and message history owned by Main before switching frameworks.
	task, err := svc.CreateTask(ctx, swarmID, CreateTaskRequest{
		Title:            "审核本周文案",
		AssigneeMemberID: mainMember.ID,
	})
	if err != nil {
		t.Fatalf("CreateTask: %v", err)
	}
	if _, err := svc.SendMessage(ctx, swarmID, SendMessageRequest{
		Body: "历史讨论记录保留验证",
	}); err != nil {
		t.Fatalf("SendMessage: %v", err)
	}

	evCh, cancel := svc.Subscribe(swarmID)
	defer cancel()

	// Step 1: claude -> codex (even if stopping the old session returns an error, switch must succeed).
	driver.failStop = func(sessionID string) error {
		return errors.New("zombie session close timeout")
	}
	newMission := "统筹节奏并把控数据复盘"
	viewCodex, err := svc.SwitchMemberRuntime(ctx, swarmID, mainMember.ID, SwitchRuntimeRequest{
		Executor: "codex",
		Model:    "gpt-5.4",
		Mission:  &newMission,
	})
	if err != nil {
		t.Fatalf("SwitchMemberRuntime claude->codex: %v", err)
	}
	driver.failStop = nil

	if viewCodex.Executor != "codex" || viewCodex.Model != "gpt-5.4" {
		t.Fatalf("unexpected codex config: %+v", viewCodex)
	}
	if viewCodex.MissionVersion != 2 || viewCodex.Mission != newMission {
		t.Fatalf("expected mission_version=2, got %d (%q)", viewCodex.MissionVersion, viewCodex.Mission)
	}
	if viewCodex.SessionID == "" || viewCodex.SessionID == mainMember.SessionID {
		t.Fatalf("expected new session id, old=%q new=%q", mainMember.SessionID, viewCodex.SessionID)
	}
	if viewCodex.LastError != "" {
		t.Fatalf("expected empty lastError, got %q", viewCodex.LastError)
	}

	// Verify member.updated event emitted.
	select {
	case ev := <-evCh:
		if ev.Type != EventMemberUpdated {
			t.Fatalf("expected member.updated, got %s", ev.Type)
		}
	case <-time.After(time.Second):
		t.Fatal("timed out waiting for member.updated event")
	}

	// Step 2: codex -> mcode.
	viewMCode, err := svc.SwitchMemberRuntime(ctx, swarmID, mainMember.ID, SwitchRuntimeRequest{
		Executor: "mcode",
		Model:    "MiniMax-M2.5",
	})
	if err != nil {
		t.Fatalf("SwitchMemberRuntime codex->mcode: %v", err)
	}
	if viewMCode.Executor != "mcode" || viewMCode.Model != "MiniMax-M2.5" || viewMCode.SessionID == viewCodex.SessionID {
		t.Fatalf("unexpected mcode switch view: %+v", viewMCode)
	}

	// Step 3: Launch failure single-point fault tolerance (simulate missing codex binary).
	driver.failLaunch = func(req LaunchRequest) error {
		if req.Member.Executor == "opencode" {
			return errors.New("opencode binary not found in PATH")
		}
		return nil
	}
	failedView, err := svc.SwitchMemberRuntime(ctx, swarmID, mainMember.ID, SwitchRuntimeRequest{
		Executor: "opencode",
		Model:    "gpt-5",
	})
	if !errors.Is(err, ErrLaunchFailed) {
		t.Fatalf("expected ErrLaunchFailed, got %v", err)
	}
	if failedView.SessionID != "" {
		t.Fatalf("expected cleared sessionId on launch failure, got %q", failedView.SessionID)
	}
	if !strings.Contains(failedView.LastError, "opencode binary not found") {
		t.Fatalf("expected persisted lastError, got %q", failedView.LastError)
	}

	// Verify member is still in snapshot, task & message history intact, and teammate X维护 unaffected.
	snapAfterFail, err := svc.GetSwarmSnapshot(ctx, swarmID)
	if err != nil {
		t.Fatalf("GetSwarmSnapshot: %v", err)
	}
	if len(snapAfterFail.Members) != 2 {
		t.Fatalf("member must never vanish on launch failure, got %d members", len(snapAfterFail.Members))
	}
	if len(snapAfterFail.Tasks) != 1 || snapAfterFail.Tasks[0].ID != task.ID {
		t.Fatalf("tasks must stay intact, got %+v", snapAfterFail.Tasks)
	}
	msgs, err := svc.ListMessages(ctx, swarmID, ListMessagesRequest{})
	if err != nil || len(msgs) != 3 {
		t.Fatalf("expected original message + 2 successful switch system notices, got len=%d err=%v msgs=%+v", len(msgs), err, msgs)
	}
	if msgs[0].Body != "历史讨论记录保留验证" || msgs[1].Kind != MsgSystem || msgs[2].Kind != MsgSystem {
		t.Fatalf("unexpected group message sequence after switches: %+v", msgs)
	}
	for _, m := range snapAfterFail.Members {
		if m.ID == xMember.ID && (m.SessionID != xMember.SessionID || m.RuntimeState != StateIdle) {
			t.Fatalf("teammate X维护 should be completely unaffected: %+v", m)
		}
	}

	// Step 4: Recover smoothly by switching back to claude.
	driver.failLaunch = nil
	recovered, err := svc.SwitchMemberRuntime(ctx, swarmID, mainMember.ID, SwitchRuntimeRequest{
		Executor: "claude",
		Model:    "claude-sonnet-4",
	})
	if err != nil {
		t.Fatalf("recover switch to claude: %v", err)
	}
	if recovered.SessionID == "" || recovered.LastError != "" || recovered.RuntimeState != StateIdle {
		t.Fatalf("expected clean recovery, got %+v", recovered)
	}
}

func TestMentionHopLimitCircuitBreakerAndReset(t *testing.T) {
	ctx := context.Background()
	var alertsMu sync.Mutex
	var alerts []HumanAlert
	svc, driver, clock, projectDir := openTestServiceEnv(t, func(o *ServiceOptions) {
		o.MaxMentionHops = 5
		o.OnHumanAlert = func(_ context.Context, alert HumanAlert) {
			alertsMu.Lock()
			alerts = append(alerts, alert)
			alertsMu.Unlock()
		}
	})

	snap, err := svc.CreateSwarm(ctx, CreateSwarmRequest{
		Name:       "互@熔断测试",
		ProjectDir: projectDir,
		Members: []AddMemberRequest{
			{Name: "Alice", Executor: "claude", StartNow: true},
			{Name: "Bob", Executor: "codex", StartNow: true},
		},
	})
	if err != nil {
		t.Fatalf("CreateSwarm: %v", err)
	}
	swarmID := snap.Swarm.ID
	alice := memberByName(t, snap.Members, "Alice")
	bob := memberByName(t, snap.Members, "Bob")

	// Human starts the chain -> hop_count = 0, wakes Alice.
	m0, err := svc.SendMessage(ctx, swarmID, SendMessageRequest{
		Body: "@Alice 开始协作",
	})
	if err != nil || m0.HopCount != 0 {
		t.Fatalf("expected human hop=0, got msg=%+v err=%v", m0, err)
	}
	if len(driver.sentForSession(alice.SessionID)) != 1 {
		t.Fatalf("expected Alice delivered 1 message, got %d", len(driver.sentForSession(alice.SessionID)))
	}

	// Bounce 1..4 between Alice and Bob: each wakes the counterpart.
	bounces := []struct {
		from   MemberView
		to     MemberView
		body   string
		hopExp int
	}{
		{alice, bob, "@Bob 请看第1轮", 1},
		{bob, alice, "@Alice 请看第2轮", 2},
		{alice, bob, "@Bob 请看第3轮", 3},
		{bob, alice, "@Alice 请看第4轮", 4},
	}
	for _, tc := range bounces {
		before := len(driver.sentForSession(tc.to.SessionID))
		msg, err := svc.SendMessage(ctx, swarmID, SendMessageRequest{
			AuthorMemberID: tc.from.ID,
			Body:           tc.body,
		})
		if err != nil {
			t.Fatalf("SendMessage hop %d: %v", tc.hopExp, err)
		}
		if msg.HopCount != tc.hopExp {
			t.Fatalf("expected hop=%d, got %d", tc.hopExp, msg.HopCount)
		}
		after := len(driver.sentForSession(tc.to.SessionID))
		if after != before+1 {
			t.Fatalf("expected delivery for hop %d (before=%d after=%d)", tc.hopExp, before, after)
		}
	}

	// Bounce 5: reaches MaxMentionHops (5) -> persisted in DB, NOT delivered, triggers OnHumanAlert!
	bobBefore := len(driver.sentForSession(bob.SessionID))
	m5, err := svc.SendMessage(ctx, swarmID, SendMessageRequest{
		AuthorMemberID: alice.ID,
		Body:           "@Bob 第5跳应当熔断",
	})
	if err != nil {
		t.Fatalf("SendMessage hop 5: %v", err)
	}
	if m5.HopCount != 5 {
		t.Fatalf("expected hop=5, got %d", m5.HopCount)
	}
	if len(driver.sentForSession(bob.SessionID)) != bobBefore {
		t.Fatalf("hop 5 must NOT auto-deliver to Bob")
	}

	// Scheduler inbox flush must also respect hop limit and NOT deliver m5.
	svc.FlushInboxesOnce(ctx)
	if len(driver.sentForSession(bob.SessionID)) != bobBefore {
		t.Fatalf("scheduler flush must NOT deliver hop-limited message to Bob")
	}

	alertsMu.Lock()
	if len(alerts) != 1 || alerts[0].Reason != "mention_hop_limit" {
		alertsMu.Unlock()
		t.Fatalf("expected mention_hop_limit alert, got %+v", alerts)
	}
	alertsMu.Unlock()

	// Human message resets hop_count = 0 so Alice -> Bob works again!
	mReset, err := svc.SendMessage(ctx, swarmID, SendMessageRequest{
		Body: "@Alice 人类介入重置",
	})
	if err != nil || mReset.HopCount != 0 {
		t.Fatalf("expected human reset hop=0, got %+v err=%v", mReset, err)
	}
	mAfterReset, err := svc.SendMessage(ctx, swarmID, SendMessageRequest{
		AuthorMemberID: alice.ID,
		Body:           "@Bob 重置后第一跳",
	})
	if err != nil || mAfterReset.HopCount != 1 {
		t.Fatalf("expected hop=1 after human reset, got %+v err=%v", mAfterReset, err)
	}
	if len(driver.sentForSession(bob.SessionID)) != bobBefore+1 {
		t.Fatalf("expected Bob delivered after human reset, got %d vs %d", len(driver.sentForSession(bob.SessionID)), bobBefore+1)
	}

	// Cron trigger also resets hop_count = 0 (push hops back up, then fire due cron for Alice).
	for i := 2; i <= 5; i++ {
		from, to := bob, alice
		if i%2 == 1 {
			from, to = alice, bob
		}
		if _, err := svc.SendMessage(ctx, swarmID, SendMessageRequest{
			AuthorMemberID: from.ID,
			Body:           fmt.Sprintf("@%s 第%d跳", to.Name, i),
		}); err != nil {
			t.Fatalf("SendMessage push hop %d: %v", i, err)
		}
	}
	if _, err := svc.AddCron(ctx, swarmID, AddCronRequest{
		TargetMemberID: alice.ID,
		RunAtMS:        clock.Now().UnixMilli() - 1000,
		Prompt:         "定时巡检唤醒 Alice",
	}); err != nil {
		t.Fatalf("AddCron reset test: %v", err)
	}
	svc.RunDueCronsOnce(ctx)

	mAfterCron, err := svc.SendMessage(ctx, swarmID, SendMessageRequest{
		AuthorMemberID: alice.ID,
		Body:           "@Bob 定时任务重置后的第一跳",
	})
	if err != nil || mAfterCron.HopCount != 1 {
		t.Fatalf("expected hop=1 after cron reset, got %+v err=%v", mAfterCron, err)
	}
}

func TestMentionHopLimitAcrossGroupAndDirectMessages(t *testing.T) {
	ctx := context.Background()
	var alertsMu sync.Mutex
	var alerts []HumanAlert
	svc, driver, _, projectDir := openTestServiceEnv(t, func(o *ServiceOptions) {
		o.MaxMentionHops = 5
		o.OnHumanAlert = func(_ context.Context, alert HumanAlert) {
			alertsMu.Lock()
			alerts = append(alerts, alert)
			alertsMu.Unlock()
		}
	})

	snap, err := svc.CreateSwarm(ctx, CreateSwarmRequest{
		Name:       "跨群私信熔断回归",
		ProjectDir: projectDir,
		Members: []AddMemberRequest{
			{Name: "Alice", Executor: "claude", StartNow: true},
			{Name: "Bob", Executor: "codex", StartNow: true},
			{Name: "Carol", Executor: "mcode", StartNow: true},
		},
	})
	if err != nil {
		t.Fatalf("CreateSwarm: %v", err)
	}
	swarmID := snap.Swarm.ID
	alice := memberByName(t, snap.Members, "Alice")
	bob := memberByName(t, snap.Members, "Bob")
	carol := memberByName(t, snap.Members, "Carol")

	// Human starts in group chat (hop=0).
	if _, err := svc.SendMessage(ctx, swarmID, SendMessageRequest{
		Body: "@Alice 开始讨论",
	}); err != nil {
		t.Fatalf("human start: %v", err)
	}

	// Alternating Group @ -> DM -> Group @ -> DM -> DM must continuously increment hop 1..5.
	m1, err := svc.SendMessage(ctx, swarmID, SendMessageRequest{
		AuthorMemberID: alice.ID,
		Body:           "@Bob 群里第1跳",
	})
	if err != nil || m1.HopCount != 1 {
		t.Fatalf("expected hop=1 for group @Bob, got %+v err=%v", m1, err)
	}

	m2, err := svc.SendMessage(ctx, swarmID, SendMessageRequest{
		AuthorMemberID:    bob.ID,
		RecipientMemberID: alice.ID,
		Body:              "私信回 Alice 第2跳",
	})
	if err != nil || m2.HopCount != 2 {
		t.Fatalf("expected hop=2 for DM Bob->Alice after group @Bob, got %+v err=%v", m2, err)
	}

	m3, err := svc.SendMessage(ctx, swarmID, SendMessageRequest{
		AuthorMemberID: alice.ID,
		Body:           "@Bob 再回群里第3跳",
	})
	if err != nil || m3.HopCount != 3 {
		t.Fatalf("expected hop=3 for group @Bob after DM, got %+v err=%v", m3, err)
	}

	m4, err := svc.SendMessage(ctx, swarmID, SendMessageRequest{
		AuthorMemberID:    bob.ID,
		RecipientMemberID: alice.ID,
		Body:              "再私信回 Alice 第4跳",
	})
	if err != nil || m4.HopCount != 4 {
		t.Fatalf("expected hop=4 for DM Bob->Alice, got %+v err=%v", m4, err)
	}

	// 5th hop via DM must trip circuit breaker and NOT deliver to Bob.
	bobBefore := len(driver.sentForSession(bob.SessionID))
	m5, err := svc.SendMessage(ctx, swarmID, SendMessageRequest{
		AuthorMemberID:    alice.ID,
		RecipientMemberID: bob.ID,
		Body:              "私信第5跳应当熔断",
	})
	if err != nil || m5.HopCount != 5 {
		t.Fatalf("expected hop=5 circuit breaker via DM, got %+v err=%v", m5, err)
	}
	if len(driver.sentForSession(bob.SessionID)) != bobBefore {
		t.Fatalf("expected hop=5 DM not delivered to Bob")
	}
	svc.FlushInboxesOnce(ctx)
	if len(driver.sentForSession(bob.SessionID)) != bobBefore {
		t.Fatalf("expected scheduler flush not to deliver hop=5 DM to Bob")
	}

	alertsMu.Lock()
	if len(alerts) != 1 || alerts[0].Reason != "mention_hop_limit" {
		alertsMu.Unlock()
		t.Fatalf("expected 1 mention_hop_limit alert, got %+v", alerts)
	}
	alertsMu.Unlock()

	// Human intervention resets; 3-way Group @Bob -> Bob DM Carol must also preserve hop chain (1 -> 2).
	if _, err := svc.SendMessage(ctx, swarmID, SendMessageRequest{
		Body: "@Alice 人类重置后开始三方接力",
	}); err != nil {
		t.Fatalf("human reset: %v", err)
	}
	g1, err := svc.SendMessage(ctx, swarmID, SendMessageRequest{
		AuthorMemberID: alice.ID,
		Body:           "@Bob 接力第1跳",
	})
	if err != nil || g1.HopCount != 1 {
		t.Fatalf("expected hop=1, got %+v err=%v", g1, err)
	}
	d2, err := svc.SendMessage(ctx, swarmID, SendMessageRequest{
		AuthorMemberID:    bob.ID,
		RecipientMemberID: carol.ID,
		Body:              "转发给 Carol 第2跳",
	})
	if err != nil || d2.HopCount != 2 {
		t.Fatalf("expected hop=2 for 3-way group->DM relay, got %+v err=%v", d2, err)
	}
}

func TestSubmitArtifactPathTraversalSymlinkAndSHA256(t *testing.T) {
	ctx := context.Background()
	svc, _, _, projectDir := openTestServiceEnv(t, nil)

	snap, err := svc.CreateSwarm(ctx, CreateSwarmRequest{
		Name:       "产物测试",
		ProjectDir: projectDir,
		Members: []AddMemberRequest{
			{Name: "X维护", Executor: "claude"},
		},
	})
	if err != nil {
		t.Fatalf("CreateSwarm: %v", err)
	}
	swarmID := snap.Swarm.ID
	memberID := snap.Members[0].ID

	// Create valid file inside projectDir.
	subDir := filepath.Join(projectDir, "materials", "drafts")
	if err := os.MkdirAll(subDir, 0o755); err != nil {
		t.Fatalf("mkdir drafts: %v", err)
	}
	content := []byte("# Roami Launch Post\nHello world!\n")
	validFile := filepath.Join(subDir, "post.md")
	if err := os.WriteFile(validFile, content, 0o644); err != nil {
		t.Fatalf("write post.md: %v", err)
	}
	wantSum := sha256.Sum256(content)
	wantHex := hex.EncodeToString(wantSum[:])

	evCh, cancel := svc.Subscribe(swarmID)
	defer cancel()

	art, err := svc.SubmitArtifact(ctx, swarmID, SubmitArtifactRequest{
		MemberID: memberID,
		Path:     "materials/drafts/post.md",
		Summary:  "本周宣传初稿",
	})
	if err != nil {
		t.Fatalf("SubmitArtifact valid: %v", err)
	}
	if art.Bytes != int64(len(content)) || art.SHA256 != wantHex || art.Path != "materials/drafts/post.md" {
		t.Fatalf("unexpected artifact metadata: %+v (want sha=%s bytes=%d)", art, wantHex, len(content))
	}

	// Verify system group announcement was posted automatically.
	msgs, err := svc.ListMessages(ctx, swarmID, ListMessagesRequest{})
	if err != nil || len(msgs) != 1 {
		t.Fatalf("expected 1 system broadcast message, got len=%d err=%v", len(msgs), err)
	}
	if msgs[0].Kind != MsgSystem || !strings.Contains(msgs[0].Body, "materials/drafts/post.md") || !strings.Contains(msgs[0].Body, "本周宣传初稿") {
		t.Fatalf("unexpected broadcast message: %+v", msgs[0])
	}

	// Verify artifact.created and message.created events were broadcast.
	seenTypes := map[string]bool{}
	for range 2 {
		select {
		case ev := <-evCh:
			seenTypes[ev.Type] = true
		case <-time.After(time.Second):
			t.Fatalf("timed out waiting for artifact/message events; seen=%v", seenTypes)
		}
	}
	if !seenTypes[EventArtifactCreated] || !seenTypes[EventMessageCreated] {
		t.Fatalf("expected artifact.created and message.created, got %v", seenTypes)
	}

	// Path traversal: relative escape with "..".
	if _, err := svc.SubmitArtifact(ctx, swarmID, SubmitArtifactRequest{
		MemberID: memberID,
		Path:     "../secret.txt",
	}); !errors.Is(err, ErrInvalid) {
		t.Fatalf("expected ErrInvalid for .. traversal, got %v", err)
	}

	// Path traversal: absolute path.
	if _, err := svc.SubmitArtifact(ctx, swarmID, SubmitArtifactRequest{
		MemberID: memberID,
		Path:     "/etc/hosts",
	}); !errors.Is(err, ErrInvalid) {
		t.Fatalf("expected ErrInvalid for absolute path, got %v", err)
	}

	// Path traversal: symlink inside projectDir pointing outside projectDir.
	outsideDir := t.TempDir()
	outsideFile := filepath.Join(outsideDir, "secret.txt")
	if err := os.WriteFile(outsideFile, []byte("top-secret"), 0o644); err != nil {
		t.Fatalf("write outside file: %v", err)
	}
	linkPath := filepath.Join(projectDir, "escape-link.txt")
	if err := os.Symlink(outsideFile, linkPath); err != nil {
		t.Fatalf("create symlink: %v", err)
	}
	if _, err := svc.SubmitArtifact(ctx, swarmID, SubmitArtifactRequest{
		MemberID: memberID,
		Path:     "escape-link.txt",
	}); !errors.Is(err, ErrScopeMismatch) {
		t.Fatalf("expected ErrScopeMismatch for symlink escape, got %v", err)
	}

	// Symlink to an internal file must also be rejected (O_NOFOLLOW prevents TOCTOU swap).
	internalLink := filepath.Join(projectDir, "internal-link.md")
	if err := os.Symlink(validFile, internalLink); err != nil {
		t.Fatalf("create internal symlink: %v", err)
	}
	if _, err := svc.SubmitArtifact(ctx, swarmID, SubmitArtifactRequest{
		MemberID: memberID,
		Path:     "internal-link.md",
	}); !errors.Is(err, ErrScopeMismatch) {
		t.Fatalf("expected ErrScopeMismatch for final-component symlink, got %v", err)
	}

	// Intermediate directory symlink escaping projectDir must be blocked atomically by os.OpenRoot.
	escapeDirLink := filepath.Join(projectDir, "escape-dir")
	if err := os.Symlink(outsideDir, escapeDirLink); err != nil {
		t.Fatalf("create escape dir symlink: %v", err)
	}
	if _, err := svc.SubmitArtifact(ctx, swarmID, SubmitArtifactRequest{
		MemberID: memberID,
		Path:     "escape-dir/secret.txt",
	}); !errors.Is(err, ErrScopeMismatch) {
		t.Fatalf("expected ErrScopeMismatch for intermediate dir symlink escape, got %v", err)
	}

	// Directory path must also be rejected.
	if _, err := svc.SubmitArtifact(ctx, swarmID, SubmitArtifactRequest{
		MemberID: memberID,
		Path:     "materials/drafts",
	}); !errors.Is(err, ErrInvalid) {
		t.Fatalf("expected ErrInvalid for directory path, got %v", err)
	}
}

func TestHumanAlertsForMentionAndNeedHumanTask(t *testing.T) {
	ctx := context.Background()
	var alertsMu sync.Mutex
	var alerts []HumanAlert
	svc, _, _, projectDir := openTestServiceEnv(t, func(o *ServiceOptions) {
		o.OnHumanAlert = func(_ context.Context, alert HumanAlert) {
			alertsMu.Lock()
			alerts = append(alerts, alert)
			alertsMu.Unlock()
		}
	})

	snap, err := svc.CreateSwarm(ctx, CreateSwarmRequest{
		Name:       "决策通知测试",
		ProjectDir: projectDir,
		Members: []AddMemberRequest{
			{Name: "Main", Role: RoleMain, Executor: "claude"},
		},
	})
	if err != nil {
		t.Fatalf("CreateSwarm: %v", err)
	}
	swarmID := snap.Swarm.ID
	mainID := snap.Members[0].ID

	// 1. @人类 in chat triggers mention_human.
	if _, err := svc.SendMessage(ctx, swarmID, SendMessageRequest{
		AuthorMemberID: mainID,
		Body:           "@人类 封面两版方案请选一个",
	}); err != nil {
		t.Fatalf("SendMessage @人类: %v", err)
	}

	// 2. Task marked need_human=true triggers task_need_human.
	task, err := svc.CreateTask(ctx, swarmID, CreateTaskRequest{
		Title:            "确认对外发布文案",
		AssigneeMemberID: mainID,
	})
	if err != nil {
		t.Fatalf("CreateTask: %v", err)
	}
	needHuman := true
	if _, err := svc.UpdateTask(ctx, swarmID, task.ID, UpdateTaskRequest{NeedHuman: &needHuman}); err != nil {
		t.Fatalf("UpdateTask need_human: %v", err)
	}

	alertsMu.Lock()
	defer alertsMu.Unlock()
	if len(alerts) != 2 {
		t.Fatalf("expected 2 human alerts, got %+v", alerts)
	}
	if alerts[0].Reason != "mention_human" || alerts[0].MemberName != "Main" {
		t.Fatalf("unexpected first alert: %+v", alerts[0])
	}
	if alerts[1].Reason != "task_need_human" || alerts[1].Body != "确认对外发布文案" {
		t.Fatalf("unexpected second alert: %+v", alerts[1])
	}
}

func TestSwarmLifecycleDeleteStopsSessionsAndRetirePreservesHistory(t *testing.T) {
	ctx := context.Background()
	svc, driver, _, projectDir := openTestServiceEnv(t, nil)

	snap, err := svc.CreateSwarm(ctx, CreateSwarmRequest{
		Name:       "生命周期团队",
		ProjectDir: projectDir,
		Members: []AddMemberRequest{
			{Name: "Main", Role: RoleMain, Executor: "claude", StartNow: true},
			{Name: "Worker", Executor: "codex", StartNow: true},
		},
	})
	if err != nil {
		t.Fatalf("CreateSwarm: %v", err)
	}
	swarmID := snap.Swarm.ID
	mainM := memberByName(t, snap.Members, "Main")
	workerM := memberByName(t, snap.Members, "Worker")

	// Worker posts a message, then is retired.
	if _, err := svc.SendMessage(ctx, swarmID, SendMessageRequest{
		AuthorMemberID: workerM.ID,
		Body:           "离职前最后一条同步",
	}); err != nil {
		t.Fatalf("SendMessage: %v", err)
	}
	retired, err := svc.RetireMember(ctx, swarmID, workerM.ID)
	if err != nil {
		t.Fatalf("RetireMember: %v", err)
	}
	if !retired.Retired || retired.SessionID != "" {
		t.Fatalf("expected retired member with empty session, got %+v", retired)
	}

	// Historical messages remain intact; active list hides retired member.
	msgs, err := svc.ListMessages(ctx, swarmID, ListMessagesRequest{})
	if err != nil || len(msgs) != 1 || msgs[0].AuthorName != "Worker" {
		t.Fatalf("expected retired member history preserved, got %+v err=%v", msgs, err)
	}
	summaries, err := svc.ListSwarms(ctx, SwarmFilter{})
	if err != nil || len(summaries) != 1 || summaries[0].MemberCount != 1 || summaries[0].OnlineCount != 1 {
		t.Fatalf("unexpected swarm summaries: %+v err=%v", summaries, err)
	}
	if len(summaries[0].SessionIDs) != 1 || summaries[0].SessionIDs[0] != mainM.SessionID {
		t.Fatalf("expected active member sessionIds [%q], got %+v", mainM.SessionID, summaries[0].SessionIDs)
	}

	// DeleteSwarm stops remaining active sessions and removes catalog entry.
	if err := svc.DeleteSwarm(ctx, swarmID); err != nil {
		t.Fatalf("DeleteSwarm: %v", err)
	}
	stopped := driver.stoppedList()
	foundMain := false
	foundWorker := false
	for _, sid := range stopped {
		if sid == mainM.SessionID {
			foundMain = true
		}
		if sid == workerM.SessionID {
			foundWorker = true
		}
	}
	if !foundMain || !foundWorker {
		t.Fatalf("expected both sessions stopped (%q, %q), got %v", mainM.SessionID, workerM.SessionID, stopped)
	}
	if _, err := svc.GetSwarmSnapshot(ctx, swarmID); !errors.Is(err, ErrNotFound) {
		t.Fatalf("expected ErrNotFound after delete, got %v", err)
	}
}

func TestEventHubOverflowEmitsResyncWithoutBlocking(t *testing.T) {
	hub := NewEventHub(2)
	ch, cancel := hub.SubscribeWithBuffer("sw-test0001", 2)
	defer cancel()

	// Publish 10 events without reading -> must never block.
	for i := range 10 {
		hub.Publish("sw-test0001", EventMessageCreated, i)
	}
	if hub.DroppedCount() == 0 {
		t.Fatal("expected dropped events on slow subscriber")
	}

	var received []Event
	for len(received) < 3 {
		select {
		case ev := <-ch:
			received = append(received, ev)
		case <-time.After(time.Second):
			t.Fatalf("timed out reading buffered events, got %d", len(received))
		}
	}
	if received[0].Type != EventMessageCreated || received[1].Type != EventMessageCreated {
		t.Fatalf("expected first 2 buffered events, got %+v", received[:2])
	}
	if received[2].Type != EventResyncRequired || !received[2].Resync {
		t.Fatalf("expected resync.required marker after overflow, got %+v", received[2])
	}
}

func TestServiceConcurrentOperationsRaceSafety(t *testing.T) {
	ctx := context.Background()
	svc, _, _, projectDir := openTestServiceEnv(t, nil)

	snap, err := svc.CreateSwarm(ctx, CreateSwarmRequest{
		Name:       "并发竞态测试",
		ProjectDir: projectDir,
		Members: []AddMemberRequest{
			{Name: "Main", Role: RoleMain, Executor: "claude", StartNow: true},
			{Name: "Dev", Executor: "codex", StartNow: true},
		},
	})
	if err != nil {
		t.Fatalf("CreateSwarm: %v", err)
	}
	swarmID := snap.Swarm.ID
	mainID := memberByName(t, snap.Members, "Main").ID
	devID := memberByName(t, snap.Members, "Dev").ID

	artifactPath := filepath.Join(projectDir, "report.txt")
	if err := os.WriteFile(artifactPath, []byte("race-check"), 0o644); err != nil {
		t.Fatalf("write report.txt: %v", err)
	}

	var wg sync.WaitGroup
	var errCount atomic.Int64

	// Concurrent subscribers & unsubscribers.
	for range 4 {
		wg.Add(1)
		go func() {
			defer wg.Done()
			ch, cancel := svc.Subscribe(swarmID)
			defer cancel()
			timer := time.NewTimer(80 * time.Millisecond)
			defer timer.Stop()
			for {
				select {
				case <-ch:
				case <-timer.C:
					return
				}
			}
		}()
	}

	// Concurrent messages, hot-switches, task updates, artifact submissions, and scheduler passes.
	for i := range 6 {
		wg.Add(1)
		go func(idx int) {
			defer wg.Done()
			if _, err := svc.SendMessage(ctx, swarmID, SendMessageRequest{
				Body: fmt.Sprintf("@Dev 并发消息 %d", idx),
			}); err != nil {
				errCount.Add(1)
			}
			if _, err := svc.CreateTask(ctx, swarmID, CreateTaskRequest{
				Title:            fmt.Sprintf("并发任务 %d", idx),
				AssigneeMemberID: devID,
			}); err != nil {
				errCount.Add(1)
			}
			if _, err := svc.SubmitArtifact(ctx, swarmID, SubmitArtifactRequest{
				MemberID: devID,
				Path:     "report.txt",
				Summary:  fmt.Sprintf("提交 %d", idx),
			}); err != nil {
				errCount.Add(1)
			}
		}(i)
	}

	wg.Add(2)
	go func() {
		defer wg.Done()
		for _, exec := range []string{"codex", "mcode", "claude"} {
			if _, err := svc.SwitchMemberRuntime(ctx, swarmID, mainID, SwitchRuntimeRequest{Executor: exec}); err != nil {
				errCount.Add(1)
			}
		}
	}()
	go func() {
		defer wg.Done()
		for range 5 {
			svc.FlushInboxesOnce(ctx)
			svc.RunDueCronsOnce(ctx)
			svc.RunIdleTicksOnce(ctx)
		}
	}()

	wg.Wait()
	if n := errCount.Load(); n != 0 {
		t.Fatalf("expected zero errors under concurrent load, got %d", n)
	}
}

func TestMessageAuthorExecutorModelSnapshotPreservedAcrossSwitch(t *testing.T) {
	ctx := context.Background()
	svc, _, _, projectDir := openTestServiceEnv(t, nil)

	snap, err := svc.CreateSwarm(ctx, CreateSwarmRequest{
		Name:       "快照测试",
		ProjectDir: projectDir,
		Members: []AddMemberRequest{
			{Name: "Main", Role: RoleMain, Executor: "claude", Model: "claude-sonnet-4", StartNow: true},
			{Name: "Dev", Executor: "mcode", Model: "MiniMax-M2.5", StartNow: true},
		},
	})
	if err != nil {
		t.Fatalf("CreateSwarm: %v", err)
	}
	swarmID := snap.Swarm.ID
	mainM := memberByName(t, snap.Members, "Main")
	devM := memberByName(t, snap.Members, "Dev")

	// Human message has no authorExecutor/authorModel.
	humanMsg, err := svc.SendMessage(ctx, swarmID, SendMessageRequest{
		Body: "请同步状态",
	})
	if err != nil {
		t.Fatalf("human SendMessage: %v", err)
	}
	if humanMsg.AuthorExecutor != "" || humanMsg.AuthorModel != "" {
		t.Fatalf("expected empty snapshot on human msg, got %+v", humanMsg)
	}

	// Member sends group & direct messages while on claude/claude-sonnet-4.
	m1, err := svc.SendMessage(ctx, swarmID, SendMessageRequest{
		AuthorMemberID: mainM.ID,
		Body:           "我在 claude 上完成初稿",
	})
	if err != nil {
		t.Fatalf("member group SendMessage: %v", err)
	}
	if m1.AuthorExecutor != "claude" || m1.AuthorModel != "claude-sonnet-4" {
		t.Fatalf("unexpected m1 snapshot: %+v", m1)
	}
	dm1, err := svc.SendMessage(ctx, swarmID, SendMessageRequest{
		AuthorMemberID:    mainM.ID,
		RecipientMemberID: devM.ID,
		Body:              "私信通知 Dev",
	})
	if err != nil {
		t.Fatalf("member dm SendMessage: %v", err)
	}
	if dm1.AuthorExecutor != "claude" || dm1.AuthorModel != "claude-sonnet-4" {
		t.Fatalf("unexpected dm1 snapshot: %+v", dm1)
	}

	// Switch Main to codex/gpt-5.4.
	newExec := "codex"
	newModel := "gpt-5.4"
	if _, err := svc.UpdateMember(ctx, swarmID, mainM.ID, UpdateMemberRequest{
		Executor: &newExec,
		Model:    &newModel,
	}); err != nil {
		t.Fatalf("UpdateMember switch: %v", err)
	}

	// Member sends another message after switching.
	m2, err := svc.SendMessage(ctx, swarmID, SendMessageRequest{
		AuthorMemberID: mainM.ID,
		Body:           "切到 codex 继续推进",
	})
	if err != nil {
		t.Fatalf("post-switch SendMessage: %v", err)
	}
	if m2.AuthorExecutor != "codex" || m2.AuthorModel != "gpt-5.4" {
		t.Fatalf("unexpected m2 snapshot: %+v", m2)
	}

	// Historical messages retain original claude/claude-sonnet-4 snapshot!
	groupMsgs, err := svc.ListMessages(ctx, swarmID, ListMessagesRequest{})
	if err != nil {
		t.Fatalf("ListMessages group: %v", err)
	}
	byID := make(map[int64]Message, len(groupMsgs))
	for _, msg := range groupMsgs {
		byID[msg.ID] = msg
	}
	if byID[m1.ID].AuthorExecutor != "claude" || byID[m1.ID].AuthorModel != "claude-sonnet-4" {
		t.Fatalf("historical m1 snapshot mutated: %+v", byID[m1.ID])
	}
	if byID[m2.ID].AuthorExecutor != "codex" || byID[m2.ID].AuthorModel != "gpt-5.4" {
		t.Fatalf("post-switch m2 snapshot mismatch: %+v", byID[m2.ID])
	}

	dmMsgs, err := svc.ListMessages(ctx, swarmID, ListMessagesRequest{Kinds: []MessageKind{MsgDirect}})
	if err != nil || len(dmMsgs) != 1 {
		t.Fatalf("expected 1 direct message, got %+v err=%v", dmMsgs, err)
	}
	if dmMsgs[0].AuthorExecutor != "claude" || dmMsgs[0].AuthorModel != "claude-sonnet-4" {
		t.Fatalf("historical dm1 snapshot mismatch: %+v", dmMsgs[0])
	}
}

func TestListMessagesGlobalKindAuditAndPagination(t *testing.T) {
	ctx := context.Background()
	svc, _, clock, projectDir := openTestServiceEnv(t, nil)

	snap, err := svc.CreateSwarm(ctx, CreateSwarmRequest{
		Name:       "全局私信审计",
		ProjectDir: projectDir,
		Members: []AddMemberRequest{
			{Name: "Alice", Role: RoleMain, Executor: "claude", StartNow: false},
			{Name: "Bob", Executor: "codex", StartNow: false},
		},
	})
	if err != nil {
		t.Fatalf("CreateSwarm: %v", err)
	}
	swarmID := snap.Swarm.ID
	alice := memberByName(t, snap.Members, "Alice")
	bob := memberByName(t, snap.Members, "Bob")

	// Seed group, direct (to Alice & to Bob), tick, and cron messages.
	if _, err := svc.SendMessage(ctx, swarmID, SendMessageRequest{Body: "group-1"}); err != nil {
		t.Fatalf("group msg: %v", err)
	}
	dmAlice, err := svc.SendMessage(ctx, swarmID, SendMessageRequest{
		AuthorMemberID:    bob.ID,
		RecipientMemberID: alice.ID,
		Body:              "dm-to-alice",
	})
	if err != nil {
		t.Fatalf("dm to alice: %v", err)
	}
	dmBob, err := svc.SendMessage(ctx, swarmID, SendMessageRequest{
		AuthorMemberID:    alice.ID,
		RecipientMemberID: bob.ID,
		Body:              "dm-to-bob",
	})
	if err != nil {
		t.Fatalf("dm to bob: %v", err)
	}
	var tickMsg, cronMsg Message
	if err := svc.store.WithInstance(swarmID, func(db *InstanceDB) error {
		var err error
		tickMsg, err = db.CreateMessage(Message{
			Kind:              MsgTick,
			AuthorKind:        AuthorSystem,
			AuthorName:        "system",
			RecipientMemberID: alice.ID,
			Body:              "tick-for-alice",
			CreatedMS:         clock.Now().UnixMilli(),
		})
		if err != nil {
			return err
		}
		cronMsg, err = db.CreateMessage(Message{
			Kind:              MsgCron,
			AuthorKind:        AuthorSystem,
			AuthorName:        "定时闹钟",
			RecipientMemberID: bob.ID,
			Body:              "cron-for-bob",
			CreatedMS:         clock.Now().UnixMilli(),
		})
		return err
	}); err != nil {
		t.Fatalf("seed tick/cron: %v", err)
	}

	// Default (no recipient, no kind) still returns group chat only.
	groupOnly, err := svc.ListMessages(ctx, swarmID, ListMessagesRequest{})
	if err != nil || len(groupOnly) != 1 || groupOnly[0].Body != "group-1" {
		t.Fatalf("expected group chat only, got %+v err=%v", groupOnly, err)
	}

	// Global kind=direct returns DMs across BOTH Alice and Bob in ascending ID order.
	allDirect, err := svc.ListMessages(ctx, swarmID, ListMessagesRequest{
		Kinds: []MessageKind{MsgDirect},
	})
	if err != nil || len(allDirect) != 2 || allDirect[0].ID != dmAlice.ID || allDirect[1].ID != dmBob.ID {
		t.Fatalf("expected 2 direct msgs in ascending order, got %+v err=%v", allDirect, err)
	}

	// Global kind=direct,tick,cron returns all 4 audit messages across members + pagination works.
	auditAll, err := svc.ListMessages(ctx, swarmID, ListMessagesRequest{
		Kinds: []MessageKind{MsgDirect, MsgTick, MsgCron},
	})
	if err != nil || len(auditAll) != 4 ||
		auditAll[0].ID != dmAlice.ID || auditAll[1].ID != dmBob.ID ||
		auditAll[2].ID != tickMsg.ID || auditAll[3].ID != cronMsg.ID {
		t.Fatalf("unexpected auditAll: %+v err=%v", auditAll, err)
	}

	pageForward, err := svc.ListMessages(ctx, swarmID, ListMessagesRequest{
		Kinds:   []MessageKind{MsgDirect, MsgTick, MsgCron},
		AfterID: dmAlice.ID,
		Limit:   2,
	})
	if err != nil || len(pageForward) != 2 || pageForward[0].ID != dmBob.ID || pageForward[1].ID != tickMsg.ID {
		t.Fatalf("unexpected forward page: %+v err=%v", pageForward, err)
	}

	pageBackward, err := svc.ListMessages(ctx, swarmID, ListMessagesRequest{
		Kinds:    []MessageKind{MsgDirect, MsgTick, MsgCron},
		BeforeID: cronMsg.ID,
		Limit:    2,
	})
	if err != nil || len(pageBackward) != 2 || pageBackward[0].ID != dmBob.ID || pageBackward[1].ID != tickMsg.ID {
		t.Fatalf("unexpected backward page: %+v err=%v", pageBackward, err)
	}

	// Invalid kind rejected with ErrInvalid.
	if _, err := svc.ListMessages(ctx, swarmID, ListMessagesRequest{
		Kinds: []MessageKind{"bogus"},
	}); !errors.Is(err, ErrInvalid) {
		t.Fatalf("expected ErrInvalid for bogus kind, got %v", err)
	}
}

func TestUpdateMemberImmediateAndAfterTurnSwitchHandoff(t *testing.T) {
	ctx := context.Background()
	svc, driver, clock, projectDir := openTestServiceEnv(t, nil)

	snap, err := svc.CreateSwarm(ctx, CreateSwarmRequest{
		Name:       "切换模式测试",
		ProjectDir: projectDir,
		Members: []AddMemberRequest{
			{Name: "Main", Role: RoleMain, Mission: "初始职责", Executor: "claude", Model: "claude-sonnet-4", StartNow: true},
		},
	})
	if err != nil {
		t.Fatalf("CreateSwarm: %v", err)
	}
	swarmID := snap.Swarm.ID
	mainM := snap.Members[0]

	// Invalid switchMode -> ErrInvalid.
	badExec := "codex"
	if _, err := svc.UpdateMember(ctx, swarmID, mainM.ID, UpdateMemberRequest{
		Executor:   &badExec,
		SwitchMode: "later",
	}); !errors.Is(err, ErrInvalid) {
		t.Fatalf("expected ErrInvalid for invalid switchMode, got %v", err)
	}

	// 1. Deferred switch (after_turn) while member is working.
	driver.setState(mainM.SessionID, StateWorking, clock.Now())
	evCh, cancel := svc.Subscribe(swarmID)
	defer cancel()

	codexExec := "codex"
	codexModel := "gpt-5.4"
	updatedMission := "本轮结束后接手代码评审"
	deferredView, err := svc.UpdateMember(ctx, swarmID, mainM.ID, UpdateMemberRequest{
		Executor:   &codexExec,
		Model:      &codexModel,
		Mission:    &updatedMission,
		SwitchMode: SwitchModeAfterTurn,
	})
	if err != nil {
		t.Fatalf("UpdateMember after_turn: %v", err)
	}
	if deferredView.RuntimeState != StateWorking ||
		deferredView.Executor != "claude" || deferredView.Model != "claude-sonnet-4" ||
		deferredView.SessionID != mainM.SessionID ||
		deferredView.PendingExecutor != "codex" || deferredView.PendingModel != "gpt-5.4" ||
		deferredView.PendingSwitchMode != string(SwitchModeAfterTurn) ||
		deferredView.Mission != updatedMission || deferredView.MissionVersion != 2 {
		t.Fatalf("unexpected deferred view: %+v", deferredView)
	}

	// Drain the deferred member.updated event.
	select {
	case ev := <-evCh:
		if ev.Type != EventMemberUpdated {
			t.Fatalf("expected member.updated for deferred switch, got %s", ev.Type)
		}
	case <-time.After(time.Second):
		t.Fatal("timed out waiting for deferred member.updated")
	}

	// Scheduler FlushInboxesOnce while STILL working must NOT interrupt session or switch!
	svc.FlushInboxesOnce(ctx)
	stillWorking, err := svc.GetMember(ctx, swarmID, mainM.ID)
	if err != nil {
		t.Fatalf("GetMember while working: %v", err)
	}
	if stillWorking.SessionID != mainM.SessionID || stillWorking.Executor != "claude" || stillWorking.PendingExecutor != "codex" {
		t.Fatalf("must not switch while working: %+v", stillWorking)
	}

	// Transition to idle -> FlushInboxesOnce executes the 4-step handoff automatically!
	driver.setState(mainM.SessionID, StateIdle, clock.Now())
	svc.FlushInboxesOnce(ctx)

	afterDeferred, err := svc.GetMember(ctx, swarmID, mainM.ID)
	if err != nil {
		t.Fatalf("GetMember after deferred handoff: %v", err)
	}
	if afterDeferred.Executor != "codex" || afterDeferred.Model != "gpt-5.4" ||
		afterDeferred.SessionID == "" || afterDeferred.SessionID == mainM.SessionID ||
		afterDeferred.PendingExecutor != "" || afterDeferred.PendingModel != "" || afterDeferred.PendingSwitchMode != "" ||
		afterDeferred.SwitchStep != 0 || afterDeferred.RuntimeState != StateIdle {
		t.Fatalf("unexpected member after deferred handoff: %+v", afterDeferred)
	}

	// Verify 4-step switching events (1..4), final idle member.updated, and system message.created.
	var steps []int
	var sawFinalIdle, sawSysMsg bool
	drainDeadline := time.After(time.Second)
	for !(len(steps) == 4 && sawFinalIdle && sawSysMsg) {
		select {
		case ev := <-evCh:
			switch ev.Type {
			case EventMemberUpdated:
				mv, ok := ev.Payload.(MemberView)
				if !ok {
					t.Fatalf("unexpected member.updated payload type %T", ev.Payload)
				}
				if mv.RuntimeState == StateSwitching {
					steps = append(steps, mv.SwitchStep)
				} else if mv.RuntimeState == StateIdle && mv.Executor == "codex" && mv.SwitchStep == 0 && mv.PendingExecutor == "" {
					sawFinalIdle = true
				}
			case EventMessageCreated:
				msg, ok := ev.Payload.(Message)
				if ok && msg.Kind == MsgSystem && msg.AuthorKind == AuthorSystem && msg.AuthorName == "system" &&
					strings.Contains(msg.Body, "claude") && strings.Contains(msg.Body, "codex") {
					sawSysMsg = true
				}
			}
		case <-drainDeadline:
			t.Fatalf("missing expected handoff events: steps=%v finalIdle=%v sysMsg=%v", steps, sawFinalIdle, sawSysMsg)
		}
	}
	if len(steps) != 4 || steps[0] != 1 || steps[1] != 2 || steps[2] != 3 || steps[3] != 4 {
		t.Fatalf("expected switching steps [1 2 3 4], got %v", steps)
	}

	// 2. Immediate switch while working interrupts right away and emits system message.
	driver.setState(afterDeferred.SessionID, StateWorking, clock.Now())
	mcodeExec := "mcode"
	mcodeModel := "MiniMax-M2.5"
	immView, err := svc.UpdateMember(ctx, swarmID, mainM.ID, UpdateMemberRequest{
		Executor:   &mcodeExec,
		Model:      &mcodeModel,
		SwitchMode: SwitchModeImmediate,
	})
	if err != nil {
		t.Fatalf("UpdateMember immediate: %v", err)
	}
	if immView.Executor != "mcode" || immView.Model != "MiniMax-M2.5" ||
		immView.SessionID == "" || immView.SessionID == afterDeferred.SessionID ||
		immView.RuntimeState != StateIdle || immView.SwitchStep != 0 {
		t.Fatalf("unexpected immediate switch view: %+v", immView)
	}

	// Confirm 2 system messages persisted in group chat.
	sysMsgs, err := svc.ListMessages(ctx, swarmID, ListMessagesRequest{Kinds: []MessageKind{MsgSystem}})
	if err != nil || len(sysMsgs) != 2 {
		t.Fatalf("expected 2 system handoff messages, got %+v err=%v", sysMsgs, err)
	}
	if sysMsgs[0].AuthorName != "system" || !strings.Contains(sysMsgs[0].Body, "codex") ||
		sysMsgs[1].AuthorName != "system" || !strings.Contains(sysMsgs[1].Body, "mcode") {
		t.Fatalf("unexpected system messages: %+v", sysMsgs)
	}

	// 3. after_turn when already idle executes immediately without queuing pending_*.
	claudeExec := "claude"
	idleAfterTurn, err := svc.UpdateMember(ctx, swarmID, mainM.ID, UpdateMemberRequest{
		Executor:   &claudeExec,
		SwitchMode: SwitchModeAfterTurn,
	})
	if err != nil {
		t.Fatalf("UpdateMember after_turn when idle: %v", err)
	}
	if idleAfterTurn.Executor != "claude" || idleAfterTurn.PendingExecutor != "" {
		t.Fatalf("expected immediate switch when idle, got %+v", idleAfterTurn)
	}
}

func TestUpdateCronToggleAndRescheduleEmitsEvent(t *testing.T) {
	ctx := context.Background()
	svc, _, clock, projectDir := openTestServiceEnv(t, nil)

	snap, err := svc.CreateSwarm(ctx, CreateSwarmRequest{
		Name:       "闹钟更新测试",
		ProjectDir: projectDir,
		Members: []AddMemberRequest{
			{Name: "Main", Role: RoleMain, Executor: "claude", StartNow: false},
		},
	})
	if err != nil {
		t.Fatalf("CreateSwarm: %v", err)
	}
	swarmID := snap.Swarm.ID
	mainID := snap.Members[0].ID

	job, err := svc.AddCron(ctx, swarmID, AddCronRequest{
		Name:           "早报",
		TargetMemberID: mainID,
		Schedule:       "0 9 * * *",
		Prompt:         "汇总昨日进度",
	})
	if err != nil {
		t.Fatalf("AddCron: %v", err)
	}

	evCh, cancel := svc.Subscribe(swarmID)
	defer cancel()

	disabled := false
	newName := "晚报"
	newSched := "*/15 * * * *"
	newPrompt := "汇总今日进展"
	updated, err := svc.UpdateCron(ctx, swarmID, job.ID, UpdateCronRequest{
		Enabled:  &disabled,
		Name:     &newName,
		Schedule: &newSched,
		Prompt:   &newPrompt,
	})
	if err != nil {
		t.Fatalf("UpdateCron disable: %v", err)
	}
	if updated.Enabled || updated.Name != newName || updated.Schedule != newSched || updated.Prompt != newPrompt {
		t.Fatalf("unexpected updated cron: %+v", updated)
	}
	select {
	case ev := <-evCh:
		if ev.Type != EventCronUpdated {
			t.Fatalf("expected cron.updated event, got %s", ev.Type)
		}
		payload, ok := ev.Payload.(CronJob)
		if !ok || payload.ID != job.ID || payload.Enabled {
			t.Fatalf("unexpected cron.updated payload: %+v", ev.Payload)
		}
	case <-time.After(time.Second):
		t.Fatal("timed out waiting for cron.updated")
	}

	// Advance clock past nextRunMS while disabled -> must NOT fire.
	clock.Advance(time.UnixMilli(updated.NextRunMS + 60_000).Sub(clock.Now()))
	svc.RunDueCronsOnce(ctx)
	cronMsgs, err := svc.ListMessages(ctx, swarmID, ListMessagesRequest{Kinds: []MessageKind{MsgCron}})
	if err != nil || len(cronMsgs) != 0 {
		t.Fatalf("disabled cron must not fire, got %+v err=%v", cronMsgs, err)
	}

	// Re-enable -> nextRunMS recomputed ahead of clock, emits cron.updated.
	enabled := true
	reEnabled, err := svc.UpdateCron(ctx, swarmID, job.ID, UpdateCronRequest{Enabled: &enabled})
	if err != nil {
		t.Fatalf("UpdateCron re-enable: %v", err)
	}
	if !reEnabled.Enabled || reEnabled.NextRunMS <= clock.Now().UnixMilli() {
		t.Fatalf("expected re-enabled cron with future nextRunMS > %d, got %+v", clock.Now().UnixMilli(), reEnabled)
	}
}
