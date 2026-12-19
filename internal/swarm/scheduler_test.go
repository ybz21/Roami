package swarm

import (
	"context"
	"errors"
	"strings"
	"sync"
	"testing"
	"time"
)

func TestWorkingQueueAndIdleFlushBatchDelivery(t *testing.T) {
	ctx := context.Background()
	svc, driver, clock, projectDir := openTestServiceEnv(t, nil)

	snap, err := svc.CreateSwarm(ctx, CreateSwarmRequest{
		Name:       "队列冲刷测试",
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

	// Put Alice into StateWorking; messages targeting Alice must queue without interrupting.
	driver.setState(alice.SessionID, StateWorking, clock.Now())

	if _, err := svc.SendMessage(ctx, swarmID, SendMessageRequest{
		Body: "@Alice 第一条群聊提醒",
	}); err != nil {
		t.Fatalf("SendMessage group to Alice: %v", err)
	}
	if _, err := svc.SendMessage(ctx, swarmID, SendMessageRequest{
		Body: "@Bob 这是给 Bob 的，不应打扰 Alice",
	}); err != nil {
		t.Fatalf("SendMessage group to Bob: %v", err)
	}
	if _, err := svc.SendMessage(ctx, swarmID, SendMessageRequest{
		RecipientMemberID: alice.ID,
		Body:              "第二条私信给 Alice",
	}); err != nil {
		t.Fatalf("SendMessage direct to Alice: %v", err)
	}

	if got := len(driver.sentForSession(alice.SessionID)); got != 0 {
		t.Fatalf("working member Alice must not be interrupted, got %d deliveries", got)
	}
	if got := len(driver.sentForSession(bob.SessionID)); got != 1 {
		t.Fatalf("idle member Bob should receive immediately, got %d deliveries", got)
	}

	// Scheduler flush while Alice is still working must keep messages queued.
	svc.FlushInboxesOnce(ctx)
	if got := len(driver.sentForSession(alice.SessionID)); got != 0 {
		t.Fatalf("still-working Alice must not receive flush, got %d", got)
	}

	// Transition Alice to StateIdle -> single batched flush delivers both targeted messages.
	driver.setState(alice.SessionID, StateIdle, clock.Now())
	svc.FlushInboxesOnce(ctx)

	aliceSent := driver.sentForSession(alice.SessionID)
	if len(aliceSent) != 1 {
		t.Fatalf("expected 1 batched flush to Alice, got %d", len(aliceSent))
	}
	if !strings.Contains(aliceSent[0].Text, "第一条群聊提醒") || !strings.Contains(aliceSent[0].Text, "第二条私信给 Alice") {
		t.Fatalf("expected both queued messages in flush text, got:\n%s", aliceSent[0].Text)
	}
	if strings.Contains(aliceSent[0].Text, "这是给 Bob 的") {
		t.Fatalf("non-targeted group message should not be pushed into Alice's terminal:\n%s", aliceSent[0].Text)
	}

	// Second flush is a no-op because last_delivered_msg_id advanced.
	svc.FlushInboxesOnce(ctx)
	if len(driver.sentForSession(alice.SessionID)) != 1 {
		t.Fatalf("expected no duplicate delivery after cursor advance, got %d", len(driver.sentForSession(alice.SessionID)))
	}

	// PullInbox marks messages read.
	inbox, err := svc.PullInbox(ctx, swarmID, alice.ID, true, true)
	if err != nil || len(inbox) < 2 {
		t.Fatalf("PullInbox unread: got len=%d err=%v", len(inbox), err)
	}
	inbox2, err := svc.PullInbox(ctx, swarmID, alice.ID, true, true)
	if err != nil || len(inbox2) != 0 {
		t.Fatalf("expected 0 unread after markRead, got len=%d err=%v", len(inbox2), err)
	}
}

func TestOfflineMemberAutoLaunchesOnMentionAndDelivers(t *testing.T) {
	ctx := context.Background()
	svc, driver, _, projectDir := openTestServiceEnv(t, nil)

	snap, err := svc.CreateSwarm(ctx, CreateSwarmRequest{
		Name:       "离线拉起测试",
		ProjectDir: projectDir,
		Members: []AddMemberRequest{
			{Name: "Designer", Executor: "claude", StartNow: false},
		},
	})
	if err != nil {
		t.Fatalf("CreateSwarm: %v", err)
	}
	swarmID := snap.Swarm.ID
	designer := snap.Members[0]
	if designer.SessionID != "" {
		t.Fatalf("expected initially offline member, got %q", designer.SessionID)
	}

	if _, err := svc.SendMessage(ctx, swarmID, SendMessageRequest{
		Body: "@Designer 请出一版封面图",
	}); err != nil {
		t.Fatalf("SendMessage: %v", err)
	}

	updated, err := svc.GetMember(ctx, swarmID, designer.ID)
	if err != nil {
		t.Fatalf("GetMember: %v", err)
	}
	if updated.SessionID == "" || updated.RuntimeState != StateIdle {
		t.Fatalf("expected Designer auto-launched, got %+v", updated)
	}
	sent := driver.sentForSession(updated.SessionID)
	if len(sent) != 1 || !strings.Contains(sent[0].Text, "请出一版封面图") {
		t.Fatalf("expected message delivered right after launch, got %+v", sent)
	}
}

func TestIdleTickCursorDeduplicationAndMissionChange(t *testing.T) {
	ctx := context.Background()
	svc, driver, clock, projectDir := openTestServiceEnv(t, func(o *ServiceOptions) {
		o.IdleTickInterval = 3 * time.Minute
	})

	snap, err := svc.CreateSwarm(ctx, CreateSwarmRequest{
		Name:       "空闲巡检测试",
		ProjectDir: projectDir,
		Members: []AddMemberRequest{
			{Name: "Analyst", Mission: "每周输出数据报告", Executor: "claude", StartNow: true},
		},
	})
	if err != nil {
		t.Fatalf("CreateSwarm: %v", err)
	}
	swarmID := snap.Swarm.ID
	analyst := snap.Members[0]

	// 1. No open tasks, no unread messages, mission unchanged -> silent skip even after 10m idle.
	clock.Advance(10 * time.Minute)
	svc.RunIdleTicksOnce(ctx)
	if got := len(driver.sentForSession(analyst.SessionID)); got != 0 {
		t.Fatalf("expected silent skip when nothing pending, got %d ticks", got)
	}

	// 2. Assign a todo task -> cursor changes -> sends 1 Idle Tick.
	task, err := svc.CreateTask(ctx, swarmID, CreateTaskRequest{
		Title:            "拉取本周增长数据",
		AssigneeMemberID: analyst.ID,
	})
	if err != nil {
		t.Fatalf("CreateTask: %v", err)
	}
	svc.RunIdleTicksOnce(ctx)
	if got := len(driver.sentForSession(analyst.SessionID)); got != 1 {
		t.Fatalf("expected 1 tick for open task, got %d", got)
	}

	// 3. Another 10 minutes pass with no state change -> cursor unchanged & repeated_count >= 1 -> silent!
	clock.Advance(10 * time.Minute)
	svc.RunIdleTicksOnce(ctx)
	if got := len(driver.sentForSession(analyst.SessionID)); got != 1 {
		t.Fatalf("expected deduplicated silence on same cursor, got %d ticks", got)
	}

	// 4. Update task (version increments 1 -> 2) -> cursor changes -> sends 1 new tick.
	doing := TaskDoing
	if _, err := svc.UpdateTask(ctx, swarmID, task.ID, UpdateTaskRequest{Status: &doing}); err != nil {
		t.Fatalf("UpdateTask doing: %v", err)
	}
	clock.Advance(4 * time.Minute)
	svc.RunIdleTicksOnce(ctx)
	if got := len(driver.sentForSession(analyst.SessionID)); got != 2 {
		t.Fatalf("expected new tick after task version bump, got %d", got)
	}

	// 5. Complete task (no open tasks, no unread, mission unchanged) -> silent!
	done := TaskDone
	if _, err := svc.UpdateTask(ctx, swarmID, task.ID, UpdateTaskRequest{Status: &done}); err != nil {
		t.Fatalf("UpdateTask done: %v", err)
	}
	clock.Advance(4 * time.Minute)
	svc.RunIdleTicksOnce(ctx)
	if got := len(driver.sentForSession(analyst.SessionID)); got != 2 {
		t.Fatalf("expected silent skip after task done, got %d", got)
	}

	// 6. Update member mission (mission_version 1 -> 2) -> triggers 1 mission-change tick, then silent!
	newMission := "每日追踪转化漏斗并输出看板"
	if _, err := svc.UpdateMember(ctx, swarmID, analyst.ID, UpdateMemberRequest{Mission: &newMission}); err != nil {
		t.Fatalf("UpdateMember mission: %v", err)
	}
	clock.Advance(4 * time.Minute)
	svc.RunIdleTicksOnce(ctx)
	sent := driver.sentForSession(analyst.SessionID)
	if len(sent) != 3 || !strings.Contains(sent[2].Text, "长久主线任务已更新") {
		t.Fatalf("expected mission update tick, got %+v", sent)
	}
	clock.Advance(4 * time.Minute)
	svc.RunIdleTicksOnce(ctx)
	if len(driver.sentForSession(analyst.SessionID)) != 3 {
		t.Fatalf("expected silent after mission update tick dedup, got %d", len(driver.sentForSession(analyst.SessionID)))
	}
}

func TestCrashReviveBackoffAndHumanAlert(t *testing.T) {
	ctx := context.Background()
	var alertsMu sync.Mutex
	var alerts []HumanAlert
	svc, driver, clock, projectDir := openTestServiceEnv(t, func(o *ServiceOptions) {
		o.ReviveBackoffs = []time.Duration{15 * time.Second, 60 * time.Second, 180 * time.Second}
		o.OnHumanAlert = func(_ context.Context, alert HumanAlert) {
			alertsMu.Lock()
			alerts = append(alerts, alert)
			alertsMu.Unlock()
		}
	})

	snap, err := svc.CreateSwarm(ctx, CreateSwarmRequest{
		Name:       "崩溃自拉起测试",
		ProjectDir: projectDir,
		Members: []AddMemberRequest{
			{Name: "Runner", Executor: "codex", StartNow: false},
			{Name: "IdleNoTask", Executor: "claude", StartNow: false},
		},
	})
	if err != nil {
		t.Fatalf("CreateSwarm: %v", err)
	}
	swarmID := snap.Swarm.ID
	runner := memberByName(t, snap.Members, "Runner")

	// Force all launches to fail so we exercise the 15s -> 60s -> 180s backoff up to 3 attempts.
	driver.failLaunch = func(_ LaunchRequest) error {
		return errors.New("exit status 1")
	}

	// CreateTask attempts an initial EnsureRunning (which fails cleanly); reset launch counter for scheduler verification.
	if _, err := svc.CreateTask(ctx, swarmID, CreateTaskRequest{
		Title:            "执行回归测试",
		AssigneeMemberID: runner.ID,
	}); err != nil {
		t.Fatalf("CreateTask: %v", err)
	}
	initialLaunches := driver.launchCount()

	// Attempt 1 (immediate).
	svc.RunIdleTicksOnce(ctx)
	if driver.launchCount() != initialLaunches+1 {
		t.Fatalf("expected revive attempt 1, got %d launches", driver.launchCount()-initialLaunches)
	}

	// After 10s (< 15s backoff): must NOT retry yet.
	clock.Advance(10 * time.Second)
	svc.RunIdleTicksOnce(ctx)
	if driver.launchCount() != initialLaunches+1 {
		t.Fatalf("expected backoff to suppress retry before 15s, got %d", driver.launchCount()-initialLaunches)
	}

	// At +15s: Attempt 2 runs.
	clock.Advance(5 * time.Second)
	svc.RunIdleTicksOnce(ctx)
	if driver.launchCount() != initialLaunches+2 {
		t.Fatalf("expected revive attempt 2 at +15s, got %d", driver.launchCount()-initialLaunches)
	}

	// After 30s (< 60s backoff): must NOT retry yet.
	clock.Advance(30 * time.Second)
	svc.RunIdleTicksOnce(ctx)
	if driver.launchCount() != initialLaunches+2 {
		t.Fatalf("expected backoff to suppress retry before 60s, got %d", driver.launchCount()-initialLaunches)
	}

	// At +60s: Attempt 3 runs and fails -> stops reviving & fires @human alert + group message!
	clock.Advance(30 * time.Second)
	svc.RunIdleTicksOnce(ctx)
	if driver.launchCount() != initialLaunches+3 {
		t.Fatalf("expected revive attempt 3 at +60s, got %d", driver.launchCount()-initialLaunches)
	}

	// Further scans after +200s must NOT retry anymore.
	clock.Advance(200 * time.Second)
	svc.RunIdleTicksOnce(ctx)
	if driver.launchCount() != initialLaunches+3 {
		t.Fatalf("expected no retries beyond max 3 attempts, got %d", driver.launchCount()-initialLaunches)
	}

	alertsMu.Lock()
	if len(alerts) != 1 || alerts[0].Reason != "revive_failed" || alerts[0].MemberID != runner.ID {
		alertsMu.Unlock()
		t.Fatalf("expected 1 revive_failed alert for Runner, got %+v", alerts)
	}
	alertsMu.Unlock()

	msgs, err := svc.ListMessages(ctx, swarmID, ListMessagesRequest{})
	if err != nil || len(msgs) != 1 || !strings.Contains(msgs[0].Body, "@human") {
		t.Fatalf("expected @human group alert message, got %+v err=%v", msgs, err)
	}
}

func TestOneShotAndPeriodicCrons(t *testing.T) {
	ctx := context.Background()
	svc, driver, clock, projectDir := openTestServiceEnv(t, nil)

	snap, err := svc.CreateSwarm(ctx, CreateSwarmRequest{
		Name:       "闹钟测试",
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

	// Validation: invalid cron expression and mutually exclusive options must fail.
	if _, err := svc.AddCron(ctx, swarmID, AddCronRequest{
		TargetMemberID: mainID,
		Schedule:       "not-a-cron",
		Prompt:         "bad",
	}); !errors.Is(err, ErrInvalid) {
		t.Fatalf("expected ErrInvalid for bad cron expr, got %v", err)
	}
	if _, err := svc.AddCron(ctx, swarmID, AddCronRequest{
		TargetMemberID: mainID,
		Schedule:       "* * * * *",
		AfterSeconds:   60,
		Prompt:         "conflict",
	}); !errors.Is(err, ErrInvalid) {
		t.Fatalf("expected ErrInvalid for conflicting schedule+afterSeconds, got %v", err)
	}

	evCh, cancel := svc.Subscribe(swarmID)
	defer cancel()

	// 1. One-shot delay alarm (after 30s).
	oneShot, err := svc.AddCron(ctx, swarmID, AddCronRequest{
		Name:           "评论巡检",
		TargetMemberID: mainID,
		AfterSeconds:   30,
		Prompt:         "回头复查评论区",
	})
	if err != nil {
		t.Fatalf("AddCron one-shot: %v", err)
	}
	if !oneShot.Enabled || oneShot.RunAtMS <= 0 || oneShot.NextRunMS != oneShot.RunAtMS {
		t.Fatalf("unexpected one-shot cron: %+v", oneShot)
	}

	// Not due yet at +10s.
	clock.Advance(10 * time.Second)
	svc.RunDueCronsOnce(ctx)
	if driver.launchCount() != 0 {
		t.Fatalf("one-shot cron fired too early")
	}

	// Due at +30s -> auto-launches offline Main, delivers prompt, disables one-shot alarm!
	clock.Advance(25 * time.Second)
	svc.RunDueCronsOnce(ctx)

	cronsAfter, err := svc.ListCrons(ctx, swarmID, false)
	if err != nil || len(cronsAfter) != 1 {
		t.Fatalf("ListCrons: %+v err=%v", cronsAfter, err)
	}
	if cronsAfter[0].Enabled || cronsAfter[0].LastRunMS == 0 || cronsAfter[0].NextRunMS != 0 {
		t.Fatalf("one-shot cron should be disabled after firing: %+v", cronsAfter[0])
	}
	mainAfter, err := svc.GetMember(ctx, swarmID, mainID)
	if err != nil || mainAfter.SessionID == "" {
		t.Fatalf("expected Main auto-launched by cron, got %+v err=%v", mainAfter, err)
	}
	sent := driver.sentForSession(mainAfter.SessionID)
	if len(sent) != 1 || !strings.Contains(sent[0].Text, "回头复查评论区") {
		t.Fatalf("expected cron prompt delivered to Main, got %+v", sent)
	}

	// Verify cron.fired event emitted.
	firedEventSeen := false
	deadline := time.After(time.Second)
	for !firedEventSeen {
		select {
		case ev := <-evCh:
			if ev.Type == EventCronFired {
				firedEventSeen = true
			}
		case <-deadline:
			t.Fatal("timed out waiting for cron.fired event")
		}
	}

	// Second scan does NOT re-fire one-shot alarm.
	clock.Advance(time.Minute)
	svc.RunDueCronsOnce(ctx)
	if len(driver.sentForSession(mainAfter.SessionID)) != 1 {
		t.Fatalf("one-shot cron must not re-fire, got %d deliveries", len(driver.sentForSession(mainAfter.SessionID)))
	}

	// 2. Periodic 5-field cron (* * * * * UTC).
	periodic, err := svc.AddCron(ctx, swarmID, AddCronRequest{
		Name:           "每分钟巡检",
		TargetMemberID: mainID,
		Schedule:       "* * * * *",
		Timezone:       "UTC",
		Prompt:         "例行同步状态",
	})
	if err != nil {
		t.Fatalf("AddCron periodic: %v", err)
	}
	if !periodic.Enabled || periodic.NextRunMS <= clock.Now().UnixMilli() {
		t.Fatalf("unexpected periodic cron: %+v", periodic)
	}

	// Advance clock past periodic.NextRunMS -> fires and advances NextRunMS while staying enabled.
	jump := time.UnixMilli(periodic.NextRunMS).Sub(clock.Now()) + time.Second
	if jump > 0 {
		clock.Advance(jump)
	}
	svc.RunDueCronsOnce(ctx)

	cronsNow, err := svc.ListCrons(ctx, swarmID, true)
	if err != nil || len(cronsNow) != 1 || cronsNow[0].ID != periodic.ID {
		t.Fatalf("expected periodic cron still enabled, got %+v err=%v", cronsNow, err)
	}
	if cronsNow[0].NextRunMS <= periodic.NextRunMS || cronsNow[0].LastRunMS == 0 {
		t.Fatalf("expected periodic next_run_ms advanced, before=%d after=%+v", periodic.NextRunMS, cronsNow[0])
	}
	if len(driver.sentForSession(mainAfter.SessionID)) != 2 {
		t.Fatalf("expected periodic cron prompt delivered, got %d deliveries", len(driver.sentForSession(mainAfter.SessionID)))
	}

	if err := svc.DeleteCron(ctx, swarmID, periodic.ID); err != nil {
		t.Fatalf("DeleteCron: %v", err)
	}
}

func TestSwarmAndMemberPauseSilence(t *testing.T) {
	ctx := context.Background()
	svc, driver, clock, projectDir := openTestServiceEnv(t, nil)

	snap, err := svc.CreateSwarm(ctx, CreateSwarmRequest{
		Name:       "暂停静默测试",
		ProjectDir: projectDir,
		Members: []AddMemberRequest{
			{Name: "Main", Role: RoleMain, Executor: "claude", StartNow: false},
			{Name: "Worker", Executor: "codex", StartNow: false},
		},
	})
	if err != nil {
		t.Fatalf("CreateSwarm: %v", err)
	}
	swarmID := snap.Swarm.ID
	mainID := memberByName(t, snap.Members, "Main").ID
	workerID := memberByName(t, snap.Members, "Worker").ID

	// Pause the entire swarm.
	paused := true
	if _, err := svc.UpdateSwarm(ctx, swarmID, SwarmPatch{Paused: &paused}); err != nil {
		t.Fatalf("UpdateSwarm pause: %v", err)
	}

	// Create task, send @Main, add due cron, and run all scheduler passes -> ZERO launches & ZERO sends!
	if _, err := svc.CreateTask(ctx, swarmID, CreateTaskRequest{
		Title:            "暂停期任务",
		AssigneeMemberID: mainID,
	}); err != nil {
		t.Fatalf("CreateTask: %v", err)
	}
	if _, err := svc.SendMessage(ctx, swarmID, SendMessageRequest{
		Body: "@Main @Worker 暂停期消息",
	}); err != nil {
		t.Fatalf("SendMessage: %v", err)
	}
	if _, err := svc.AddCron(ctx, swarmID, AddCronRequest{
		TargetMemberID: mainID,
		RunAtMS:        clock.Now().UnixMilli() - 1000,
		Prompt:         "暂停期闹钟",
	}); err != nil {
		t.Fatalf("AddCron: %v", err)
	}
	if _, err := svc.EnsureRunning(ctx, swarmID, mainID); err != nil {
		t.Fatalf("EnsureRunning while swarm paused: %v", err)
	}

	clock.Advance(5 * time.Minute)
	svc.FlushInboxesOnce(ctx)
	svc.RunDueCronsOnce(ctx)
	svc.RunIdleTicksOnce(ctx)

	if driver.launchCount() != 0 || len(driver.allSent()) != 0 {
		t.Fatalf("paused swarm must remain completely silent: launches=%d sent=%d", driver.launchCount(), len(driver.allSent()))
	}

	// Unpause swarm, but pause Worker individually.
	unpaused := false
	if _, err := svc.UpdateSwarm(ctx, swarmID, SwarmPatch{Paused: &unpaused}); err != nil {
		t.Fatalf("UpdateSwarm unpause: %v", err)
	}
	if _, err := svc.UpdateMember(ctx, swarmID, workerID, UpdateMemberRequest{Paused: &paused}); err != nil {
		t.Fatalf("UpdateMember pause Worker: %v", err)
	}

	// @Worker stays silent while @Main wakes normally.
	if _, err := svc.SendMessage(ctx, swarmID, SendMessageRequest{
		Body: "@Worker @Main 恢复测试",
	}); err != nil {
		t.Fatalf("SendMessage after unpause: %v", err)
	}
	mainAfter, _ := svc.GetMember(ctx, swarmID, mainID)
	workerAfter, _ := svc.GetMember(ctx, swarmID, workerID)
	if mainAfter.SessionID == "" {
		t.Fatalf("expected unpaused Main to wake up")
	}
	if workerAfter.SessionID != "" {
		t.Fatalf("expected paused Worker to remain offline, got session %q", workerAfter.SessionID)
	}

	// Manual ControlMemberSession("start") still works for a paused member if explicitly requested.
	started, err := svc.ControlMemberSession(ctx, swarmID, workerID, "start")
	if err != nil || started.SessionID == "" {
		t.Fatalf("manual start should succeed on paused member, got %+v err=%v", started, err)
	}
}

func TestServeBackgroundLoopFlushesAndExitsCleanly(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	svc, driver, clock, projectDir := openTestServiceEnv(t, func(o *ServiceOptions) {
		o.FlushInterval = 15 * time.Millisecond
		o.CronInterval = 15 * time.Millisecond
		o.TickScanInterval = 15 * time.Millisecond
	})

	snap, err := svc.CreateSwarm(ctx, CreateSwarmRequest{
		Name:       "Serve循环测试",
		ProjectDir: projectDir,
		Members: []AddMemberRequest{
			{Name: "Main", Role: RoleMain, Executor: "claude", StartNow: true},
		},
	})
	if err != nil {
		t.Fatalf("CreateSwarm: %v", err)
	}
	swarmID := snap.Swarm.ID
	mainM := snap.Members[0]

	done := make(chan struct{})
	go func() {
		svc.Serve(ctx)
		close(done)
	}()

	driver.setState(mainM.SessionID, StateWorking, clock.Now())
	if _, err := svc.SendMessage(ctx, swarmID, SendMessageRequest{Body: "@Main 后台冲刷测试"}); err != nil {
		t.Fatalf("SendMessage: %v", err)
	}
	driver.setState(mainM.SessionID, StateIdle, clock.Now())

	deadline := time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) {
		if len(driver.sentForSession(mainM.SessionID)) > 0 {
			break
		}
		time.Sleep(10 * time.Millisecond)
	}
	if len(driver.sentForSession(mainM.SessionID)) != 1 {
		t.Fatalf("expected Serve loop to flush inbox, got %d", len(driver.sentForSession(mainM.SessionID)))
	}

	cancel()
	select {
	case <-done:
	case <-time.After(time.Second):
		t.Fatal("Serve did not exit promptly after context cancellation")
	}
}

func TestDeferredSwitchExecutesOnOfflineAndPausedSwarmSkipsPeriodicCrons(t *testing.T) {
	ctx := context.Background()
	svc, driver, clock, projectDir := openTestServiceEnv(t, nil)

	snap, err := svc.CreateSwarm(ctx, CreateSwarmRequest{
		Name:       "延迟切换与暂停闹钟",
		ProjectDir: projectDir,
		Members: []AddMemberRequest{
			{Name: "Main", Role: RoleMain, Executor: "claude", Model: "claude-sonnet-4", StartNow: true},
		},
	})
	if err != nil {
		t.Fatalf("CreateSwarm: %v", err)
	}
	swarmID := snap.Swarm.ID
	mainM := snap.Members[0]

	// Queue after_turn switch while working, then simulate session exiting to offline.
	driver.setState(mainM.SessionID, StateWorking, clock.Now())
	codexExec := "codex"
	codexModel := "gpt-5.4"
	if _, err := svc.UpdateMember(ctx, swarmID, mainM.ID, UpdateMemberRequest{
		Executor:   &codexExec,
		Model:      &codexModel,
		SwitchMode: SwitchModeAfterTurn,
	}); err != nil {
		t.Fatalf("UpdateMember after_turn: %v", err)
	}

	driver.setState(mainM.SessionID, StateOffline, clock.Now())
	svc.FlushInboxesOnce(ctx)

	switched, err := svc.GetMember(ctx, swarmID, mainM.ID)
	if err != nil {
		t.Fatalf("GetMember: %v", err)
	}
	if switched.Executor != "codex" || switched.Model != "gpt-5.4" ||
		switched.PendingExecutor != "" || switched.SessionID == "" || switched.SessionID == mainM.SessionID {
		t.Fatalf("expected deferred switch to complete when offline, got %+v", switched)
	}

	// Add a periodic cron, pause the Swarm, advance past nextRunMS -> MUST NOT fire.
	job, err := svc.AddCron(ctx, swarmID, AddCronRequest{
		Name:           "巡检",
		TargetMemberID: mainM.ID,
		Schedule:       "*/5 * * * *",
		Prompt:         "执行巡检",
	})
	if err != nil {
		t.Fatalf("AddCron: %v", err)
	}
	paused := true
	if _, err := svc.UpdateSwarm(ctx, swarmID, SwarmPatch{Paused: &paused}); err != nil {
		t.Fatalf("pause swarm: %v", err)
	}
	clock.Advance(time.UnixMilli(job.NextRunMS + 1000).Sub(clock.Now()))
	svc.RunDueCronsOnce(ctx)

	cronsAfterPause, err := svc.ListCrons(ctx, swarmID, false)
	if err != nil || len(cronsAfterPause) != 1 || cronsAfterPause[0].LastRunMS != 0 {
		t.Fatalf("paused swarm must not execute periodic cron: %+v err=%v", cronsAfterPause, err)
	}
	cronMsgs, err := svc.ListMessages(ctx, swarmID, ListMessagesRequest{Kinds: []MessageKind{MsgCron}})
	if err != nil || len(cronMsgs) != 0 {
		t.Fatalf("expected 0 cron messages while paused, got %+v err=%v", cronMsgs, err)
	}

	// Unpause -> now the due periodic cron fires cleanly.
	unpaused := false
	if _, err := svc.UpdateSwarm(ctx, swarmID, SwarmPatch{Paused: &unpaused}); err != nil {
		t.Fatalf("unpause swarm: %v", err)
	}
	svc.RunDueCronsOnce(ctx)
	cronMsgs, err = svc.ListMessages(ctx, swarmID, ListMessagesRequest{Kinds: []MessageKind{MsgCron}})
	if err != nil || len(cronMsgs) != 1 {
		t.Fatalf("expected 1 cron message after unpause, got %+v err=%v", cronMsgs, err)
	}
}

func TestFireCronJobGuardsAgainstConcurrentDisableRescheduleDeleteAndPause(t *testing.T) {
	ctx := context.Background()
	svc, driver, clock, projectDir := openTestServiceEnv(t, nil)

	snap, err := svc.CreateSwarm(ctx, CreateSwarmRequest{
		Name:       "闹钟并发护栏",
		ProjectDir: projectDir,
		Members: []AddMemberRequest{
			{Name: "Main", Role: RoleMain, Executor: "claude", StartNow: true},
		},
	})
	if err != nil {
		t.Fatalf("CreateSwarm: %v", err)
	}
	swarmID := snap.Swarm.ID
	mainID := snap.Members[0].ID
	staleEntry := snap.Swarm

	// 1. Disable between due-list snapshot and fireCronJob must NOT resurrect enabled=true or fire.
	jobDisable, err := svc.AddCron(ctx, swarmID, AddCronRequest{
		Name:           "禁用竞态",
		TargetMemberID: mainID,
		Schedule:       "*/5 * * * *",
		Prompt:         "不应在禁用后触发",
	})
	if err != nil {
		t.Fatalf("AddCron disable case: %v", err)
	}
	fireAt := time.UnixMilli(jobDisable.NextRunMS + 1000)
	clock.Advance(fireAt.Sub(clock.Now()))

	disabled := false
	if _, err := svc.UpdateCron(ctx, swarmID, jobDisable.ID, UpdateCronRequest{Enabled: &disabled}); err != nil {
		t.Fatalf("disable cron: %v", err)
	}
	svc.fireCronJob(ctx, staleEntry, jobDisable, fireAt)

	crons, err := svc.ListCrons(ctx, swarmID, false)
	if err != nil || len(crons) != 1 {
		t.Fatalf("ListCrons after disable race: %+v err=%v", crons, err)
	}
	if crons[0].Enabled || crons[0].LastRunMS != 0 || crons[0].NextRunMS != jobDisable.NextRunMS {
		t.Fatalf("disabled cron was resurrected or mutated: %+v", crons[0])
	}

	// 2. Reschedule between snapshot and fireCronJob must NOT clobber nextRunMS or fire stale run.
	jobResched, err := svc.AddCron(ctx, swarmID, AddCronRequest{
		Name:           "改期竞态",
		TargetMemberID: mainID,
		Schedule:       "*/5 * * * *",
		Prompt:         "不应按旧时间触发",
	})
	if err != nil {
		t.Fatalf("AddCron reschedule case: %v", err)
	}
	fireAt2 := time.UnixMilli(jobResched.NextRunMS + 1000)
	clock.Advance(fireAt2.Sub(clock.Now()))

	newSched := "0 12 * * *"
	rescheduled, err := svc.UpdateCron(ctx, swarmID, jobResched.ID, UpdateCronRequest{Schedule: &newSched})
	if err != nil {
		t.Fatalf("reschedule cron: %v", err)
	}
	svc.fireCronJob(ctx, staleEntry, jobResched, fireAt2)

	var afterResched CronJob
	if err := svc.store.WithInstance(swarmID, func(db *InstanceDB) error {
		var getErr error
		afterResched, getErr = db.GetCron(jobResched.ID)
		return getErr
	}); err != nil {
		t.Fatalf("GetCron after reschedule race: %v", err)
	}
	if afterResched.Schedule != newSched || afterResched.NextRunMS != rescheduled.NextRunMS || afterResched.LastRunMS != 0 {
		t.Fatalf("rescheduled cron was overwritten by stale fire: got %+v want nextRunMS=%d", afterResched, rescheduled.NextRunMS)
	}

	// 3. Delete between snapshot and fireCronJob must abort cleanly without creating a message.
	jobDel, err := svc.AddCron(ctx, swarmID, AddCronRequest{
		Name:           "删除竞态",
		TargetMemberID: mainID,
		Schedule:       "*/5 * * * *",
		Prompt:         "不应在删除后触发",
	})
	if err != nil {
		t.Fatalf("AddCron delete case: %v", err)
	}
	if err := svc.DeleteCron(ctx, swarmID, jobDel.ID); err != nil {
		t.Fatalf("DeleteCron: %v", err)
	}
	svc.fireCronJob(ctx, staleEntry, jobDel, time.UnixMilli(jobDel.NextRunMS+1000))

	// 4. Pause swarm between snapshot and fireCronJob must NOT record run or deliver.
	jobPause, err := svc.AddCron(ctx, swarmID, AddCronRequest{
		Name:           "团队暂停竞态",
		TargetMemberID: mainID,
		Schedule:       "*/5 * * * *",
		Prompt:         "不应在团队暂停后触发",
	})
	if err != nil {
		t.Fatalf("AddCron pause case: %v", err)
	}
	paused := true
	if _, err := svc.UpdateSwarm(ctx, swarmID, SwarmPatch{Paused: &paused}); err != nil {
		t.Fatalf("pause swarm: %v", err)
	}
	svc.fireCronJob(ctx, staleEntry, jobPause, time.UnixMilli(jobPause.NextRunMS+1000))

	var afterPause CronJob
	if err := svc.store.WithInstance(swarmID, func(db *InstanceDB) error {
		var getErr error
		afterPause, getErr = db.GetCron(jobPause.ID)
		return getErr
	}); err != nil {
		t.Fatalf("GetCron after pause race: %v", err)
	}
	if afterPause.LastRunMS != 0 || afterPause.NextRunMS != jobPause.NextRunMS {
		t.Fatalf("paused swarm cron was recorded despite pause: %+v", afterPause)
	}

	// Across all 4 race scenarios: ZERO cron messages created and ZERO terminal deliveries.
	cronMsgs, err := svc.ListMessages(ctx, swarmID, ListMessagesRequest{Kinds: []MessageKind{MsgCron}})
	if err != nil || len(cronMsgs) != 0 {
		t.Fatalf("expected 0 cron messages across all stale fire races, got %+v err=%v", cronMsgs, err)
	}
	if len(driver.allSent()) != 0 {
		t.Fatalf("expected 0 terminal deliveries across all stale fire races, got %d", len(driver.allSent()))
	}
}

func TestFireCronJobDeliveryModesAndTargetUpdate(t *testing.T) {
	ctx := context.Background()
	svc, driver, clock, projectDir := openTestServiceEnv(t, nil)

	snap, err := svc.CreateSwarm(ctx, CreateSwarmRequest{
		Name:       "Cron Delivery Modes",
		ProjectDir: projectDir,
		Members: []AddMemberRequest{
			{Name: "Main", Role: RoleMain, Executor: "claude", StartNow: true},
			{Name: "Worker", Role: RoleMember, Executor: "codex", StartNow: true},
			{Name: "RetiredOne", Role: RoleMember, Executor: "claude"},
		},
	})
	if err != nil {
		t.Fatalf("CreateSwarm: %v", err)
	}
	swarmID := snap.Swarm.ID
	mainID := snap.Members[0].ID
	workerID := snap.Members[1].ID
	retiredID := snap.Members[2].ID
	if _, err := svc.RetireMember(ctx, swarmID, retiredID); err != nil {
		t.Fatalf("RetireMember: %v", err)
	}

	// 1. Group delivery mode prepends @target when missing and writes MsgGroup with Mentions=[targetID].
	groupJob, err := svc.AddCron(ctx, swarmID, AddCronRequest{
		Name:           "群聊巡检",
		TargetMemberID: mainID,
		Schedule:       "*/5 * * * *",
		Prompt:         "汇报当前进度",
		DeliveryMode:   CronDeliveryGroup,
	})
	if err != nil {
		t.Fatalf("AddCron group: %v", err)
	}
	if groupJob.DeliveryMode != CronDeliveryGroup {
		t.Fatalf("expected deliveryMode=group, got %+v", groupJob)
	}

	// 2. Group delivery mode does not duplicate @target when prompt already contains it.
	groupJobNoDup, err := svc.AddCron(ctx, swarmID, AddCronRequest{
		Name:           "不重复提及",
		TargetMemberID: mainID,
		Schedule:       "*/5 * * * *",
		Prompt:         "请 @Main 总结阻塞项",
		DeliveryMode:   CronDeliveryGroup,
	})
	if err != nil {
		t.Fatalf("AddCron group no-dup: %v", err)
	}

	// 3. Direct delivery mode (default when empty) writes MsgCron.
	directJob, err := svc.AddCron(ctx, swarmID, AddCronRequest{
		Name:           "私信巡检",
		TargetMemberID: workerID,
		Schedule:       "*/5 * * * *",
		Prompt:         "私信检查日志",
	})
	if err != nil {
		t.Fatalf("AddCron direct: %v", err)
	}
	if directJob.DeliveryMode != CronDeliveryDirect {
		t.Fatalf("expected default deliveryMode=direct, got %+v", directJob)
	}

	// Fire all due crons.
	fireAt := time.UnixMilli(groupJob.NextRunMS + 1000)
	clock.Advance(fireAt.Sub(clock.Now()))
	svc.RunDueCronsOnce(ctx)

	groupMsgs, err := svc.ListMessages(ctx, swarmID, ListMessagesRequest{Kinds: []MessageKind{MsgGroup}})
	if err != nil || len(groupMsgs) != 2 {
		t.Fatalf("expected 2 group cron messages, got %+v err=%v", groupMsgs, err)
	}
	byAuthor := make(map[string]Message, len(groupMsgs))
	for _, msg := range groupMsgs {
		byAuthor[msg.AuthorName] = msg
	}
	msgPrefixed, ok := byAuthor["定时闹钟 · 群聊巡检"]
	if !ok || msgPrefixed.Body != "@Main 汇报当前进度" || msgPrefixed.RecipientMemberID != "" ||
		len(msgPrefixed.Mentions) != 1 || msgPrefixed.Mentions[0] != mainID ||
		msgPrefixed.AuthorKind != AuthorSystem {
		t.Fatalf("unexpected prefixed group cron message: %+v", msgPrefixed)
	}
	msgNoDup, ok := byAuthor["定时闹钟 · 不重复提及"]
	if !ok || msgNoDup.Body != "请 @Main 总结阻塞项" || msgNoDup.RecipientMemberID != "" ||
		len(msgNoDup.Mentions) != 1 || msgNoDup.Mentions[0] != mainID ||
		msgNoDup.AuthorKind != AuthorSystem {
		t.Fatalf("unexpected no-dup group cron message: %+v", msgNoDup)
	}

	cronMsgs, err := svc.ListMessages(ctx, swarmID, ListMessagesRequest{Kinds: []MessageKind{MsgCron}})
	if err != nil || len(cronMsgs) != 1 {
		t.Fatalf("expected 1 direct MsgCron, got %+v err=%v", cronMsgs, err)
	}
	if cronMsgs[0].RecipientMemberID != workerID || cronMsgs[0].Body != "私信检查日志" {
		t.Fatalf("unexpected direct cron message: %+v", cronMsgs[0])
	}

	// 4. UpdateCron changes targetMemberId and deliveryMode + negative validation cases.
	badMode := "invalid"
	if _, err := svc.UpdateCron(ctx, swarmID, directJob.ID, UpdateCronRequest{DeliveryMode: &badMode}); !errors.Is(err, ErrInvalid) {
		t.Fatalf("expected ErrInvalid for invalid deliveryMode, got %v", err)
	}
	emptyTarget := "  "
	if _, err := svc.UpdateCron(ctx, swarmID, directJob.ID, UpdateCronRequest{TargetMemberID: &emptyTarget}); !errors.Is(err, ErrInvalid) {
		t.Fatalf("expected ErrInvalid for empty targetMemberId, got %v", err)
	}
	missingTarget := "mem-does-not-exist"
	if _, err := svc.UpdateCron(ctx, swarmID, directJob.ID, UpdateCronRequest{TargetMemberID: &missingTarget}); !errors.Is(err, ErrMemberMissing) {
		t.Fatalf("expected ErrMemberMissing for unknown targetMemberId, got %v", err)
	}
	if _, err := svc.UpdateCron(ctx, swarmID, directJob.ID, UpdateCronRequest{TargetMemberID: &retiredID}); !errors.Is(err, ErrInvalid) {
		t.Fatalf("expected ErrInvalid for retired targetMemberId, got %v", err)
	}

	newMode := CronDeliveryGroup
	updated, err := svc.UpdateCron(ctx, swarmID, directJob.ID, UpdateCronRequest{
		TargetMemberID: &mainID,
		DeliveryMode:   &newMode,
	})
	if err != nil {
		t.Fatalf("UpdateCron target+deliveryMode: %v", err)
	}
	if updated.TargetMemberID != mainID || updated.DeliveryMode != CronDeliveryGroup {
		t.Fatalf("unexpected updated cron: %+v", updated)
	}

	// 5. Concurrent UpdateCron + RunDueCronsOnce under -race must stay race-free and fire at most once per schedule slot.
	clock.Advance(5*time.Minute + time.Second)
	var wg sync.WaitGroup
	wg.Add(3)
	go func() {
		defer wg.Done()
		svc.RunDueCronsOnce(ctx)
	}()
	go func() {
		defer wg.Done()
		svc.RunDueCronsOnce(ctx)
	}()
	go func() {
		defer wg.Done()
		mode := CronDeliveryGroup
		_, _ = svc.UpdateCron(ctx, swarmID, groupJobNoDup.ID, UpdateCronRequest{
			TargetMemberID: &workerID,
			DeliveryMode:   &mode,
		})
	}()
	wg.Wait()

	if len(driver.allSent()) == 0 {
		t.Fatalf("expected terminal deliveries for fired cron jobs")
	}
}

func TestFormatGroupCronBodyWordBoundary(t *testing.T) {
	ann := Member{ID: "mem-ann", Name: "Ann", Role: RoleMember}

	cases := []struct {
		name   string
		prompt string
		want   string
	}{
		{
			name:   "prefix collision @Anna must still prepend @Ann",
			prompt: "@Anna 请检查进度",
			want:   "@Ann @Anna 请检查进度",
		},
		{
			name:   "email address must still prepend @Ann",
			prompt: "通知 user@Ann.com 同步状态",
			want:   "@Ann 通知 user@Ann.com 同步状态",
		},
		{
			name:   "exact mention does not duplicate",
			prompt: "请 @Ann 检查进度",
			want:   "请 @Ann 检查进度",
		},
		{
			name:   "case-insensitive mention with punctuation does not duplicate",
			prompt: "@ann, check build",
			want:   "@ann, check build",
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if got := formatGroupCronBody(tc.prompt, ann); got != tc.want {
				t.Fatalf("formatGroupCronBody(%q) = %q, want %q", tc.prompt, got, tc.want)
			}
		})
	}
}

func TestGroupCronResetsConversationHopCount(t *testing.T) {
	ctx := context.Background()
	svc, driver, clock, projectDir := openTestServiceEnv(t, nil)

	snap, err := svc.CreateSwarm(ctx, CreateSwarmRequest{
		Name:       "Group Cron Hop Reset",
		ProjectDir: projectDir,
		Members: []AddMemberRequest{
			{Name: "Main", Role: RoleMain, Executor: "claude", StartNow: true},
			{Name: "Worker", Role: RoleMember, Executor: "codex", StartNow: true},
		},
	})
	if err != nil {
		t.Fatalf("CreateSwarm: %v", err)
	}
	swarmID := snap.Swarm.ID
	mainID := snap.Members[0].ID
	workerID := snap.Members[1].ID

	// Drive member-to-member group @mentions to maxMentionHops so the chain is saturated.
	for i := 0; i < DefaultMaxMentionHops; i++ {
		sender, targetName := mainID, "Worker"
		if i%2 == 1 {
			sender, targetName = workerID, "Main"
		}
		msg, sendErr := svc.SendMessage(ctx, swarmID, SendMessageRequest{
			AuthorMemberID: sender,
			Body:           "@" + targetName + " bounce",
		})
		if sendErr != nil {
			t.Fatalf("bounce %d: %v", i, sendErr)
		}
		if msg.HopCount != i+1 {
			t.Fatalf("bounce %d hopCount=%d, want %d", i, msg.HopCount, i+1)
		}
	}

	// Fire a group cron targeting Main -> must reset hop chain to 0.
	job, err := svc.AddCron(ctx, swarmID, AddCronRequest{
		Name:           "群聊重置",
		TargetMemberID: mainID,
		Schedule:       "*/5 * * * *",
		Prompt:         "开始新一轮检查",
		DeliveryMode:   CronDeliveryGroup,
	})
	if err != nil {
		t.Fatalf("AddCron group: %v", err)
	}
	fireAt := time.UnixMilli(job.NextRunMS + 1000)
	clock.Advance(fireAt.Sub(clock.Now()))
	svc.RunDueCronsOnce(ctx)

	sentBefore := len(driver.allSent())

	// Main replies in group chat mentioning Worker: hopCount must reset to 1 and deliver.
	replyGroup, err := svc.SendMessage(ctx, swarmID, SendMessageRequest{
		AuthorMemberID: mainID,
		Body:           "@Worker 收到定时任务，请开始处理",
	})
	if err != nil {
		t.Fatalf("SendMessage group reply after group cron: %v", err)
	}
	if replyGroup.HopCount != 1 {
		t.Fatalf("expected group reply hopCount=1 after group cron reset, got %d", replyGroup.HopCount)
	}
	if len(driver.allSent()) <= sentBefore {
		t.Fatalf("expected Worker to receive delivery after hop reset")
	}

	// Saturate again, fire group cron, and verify direct reply also resets to hopCount=1.
	for i := 1; i < DefaultMaxMentionHops; i++ {
		sender, targetName := workerID, "Main"
		if i%2 == 0 {
			sender, targetName = mainID, "Worker"
		}
		if _, sendErr := svc.SendMessage(ctx, swarmID, SendMessageRequest{
			AuthorMemberID: sender,
			Body:           "@" + targetName + " bounce2",
		}); sendErr != nil {
			t.Fatalf("bounce2 %d: %v", i, sendErr)
		}
	}

	clock.Advance(5*time.Minute + time.Second)
	svc.RunDueCronsOnce(ctx)

	sentBeforeDirect := len(driver.allSent())
	replyDirect, err := svc.SendMessage(ctx, swarmID, SendMessageRequest{
		AuthorMemberID:    mainID,
		RecipientMemberID: workerID,
		Body:              "私信跟进新一轮任务",
	})
	if err != nil {
		t.Fatalf("SendMessage direct reply after group cron: %v", err)
	}
	if replyDirect.HopCount != 1 {
		t.Fatalf("expected direct reply hopCount=1 after group cron reset, got %d", replyDirect.HopCount)
	}
	if len(driver.allSent()) <= sentBeforeDirect {
		t.Fatalf("expected Worker to receive direct delivery after hop reset")
	}
}
