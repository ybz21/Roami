package swarm

import (
	"context"
	"crypto/sha1"
	"database/sql"
	"encoding/hex"
	"errors"
	"fmt"
	"log"
	"sort"
	"strconv"
	"strings"
	"time"
)

// Serve runs the background Swarm scheduler loops (inbox flush, due cron alarms, and
// Idle Tick + crash-revive backoff) until ctx is cancelled.
func (s *Service) Serve(ctx context.Context) {
	if s == nil || s.store == nil {
		return
	}
	flushTicker := time.NewTicker(s.flushInterval)
	cronTicker := time.NewTicker(s.cronInterval)
	tickTicker := time.NewTicker(s.tickScanInterval)
	defer flushTicker.Stop()
	defer cronTicker.Stop()
	defer tickTicker.Stop()

	for {
		select {
		case <-ctx.Done():
			return
		case <-flushTicker.C:
			s.FlushInboxesOnce(ctx)
		case <-cronTicker.C:
			s.RunDueCronsOnce(ctx)
		case <-tickTicker.C:
			s.RunIdleTicksOnce(ctx)
		}
	}
}

// FlushInboxesOnce delivers queued @mention, direct, and cron messages to all currently
// idle, unpaused members in active unpaused Swarms.
func (s *Service) FlushInboxesOnce(ctx context.Context) {
	if s.store == nil || s.driver == nil {
		return
	}
	swarms, err := s.store.ListSwarms(SwarmFilter{IncludeArchived: false})
	if err != nil {
		return
	}
	for _, entry := range swarms {
		if ctx.Err() != nil {
			return
		}
		if entry.Paused || entry.Archived {
			continue
		}
		var members []Member
		if err := s.store.WithInstance(entry.ID, func(db *InstanceDB) error {
			var listErr error
			members, listErr = db.ListMembers(false)
			return listErr
		}); err != nil {
			continue
		}
		for _, m := range members {
			if ctx.Err() != nil {
				return
			}
			if m.Paused || m.Retired {
				continue
			}
			if strings.TrimSpace(m.PendingSwitchMode) != "" {
				s.tryExecutePendingSwitch(ctx, entry, m.ID)
			} else if strings.TrimSpace(m.SessionID) == "" {
				continue
			}
			s.flushMemberInbox(ctx, entry.ID, m.ID)
		}
	}
}

func (s *Service) tryExecutePendingSwitch(ctx context.Context, entry SwarmEntry, memberID string) {
	mu := s.memberLock(entry.ID, memberID)
	mu.Lock()
	defer mu.Unlock()

	var member Member
	err := s.store.WithInstance(entry.ID, func(db *InstanceDB) error {
		var getErr error
		member, getErr = db.GetMember(memberID)
		return getErr
	})
	if err != nil || member.Paused || member.Retired || strings.TrimSpace(member.PendingSwitchMode) == "" {
		return
	}
	obs := s.observeMember(ctx, member)
	if obs.State == StateWorking {
		return
	}
	s.executePendingSwitchLocked(ctx, entry, member)
}

func (s *Service) executePendingSwitchLocked(ctx context.Context, entry SwarmEntry, cur Member) {
	targetExec := strings.ToLower(strings.TrimSpace(cur.PendingExecutor))
	if targetExec == "" {
		targetExec = cur.Executor
	}
	targetModel := strings.TrimSpace(cur.PendingModel)
	empty := ""
	if !SupportedExecutor(targetExec) {
		log.Printf("swarm %s: invalid pending executor %q for member %s, clearing pending switch", entry.ID, targetExec, cur.ID)
		_ = s.store.WithInstance(entry.ID, func(db *InstanceDB) error {
			_, updErr := db.UpdateMember(cur.ID, MemberPatch{
				PendingExecutor:   &empty,
				PendingModel:      &empty,
				PendingSwitchMode: &empty,
			})
			return updErr
		})
		return
	}

	var updated Member
	err := s.store.WithInstance(entry.ID, func(db *InstanceDB) error {
		var updErr error
		updated, updErr = db.UpdateMember(cur.ID, MemberPatch{
			Executor:          &targetExec,
			Model:             &targetModel,
			LastError:         &empty,
			PendingExecutor:   &empty,
			PendingModel:      &empty,
			PendingSwitchMode: &empty,
		})
		return updErr
	})
	if err != nil {
		log.Printf("swarm %s: apply pending switch for %s failed: %v", entry.ID, cur.ID, err)
		return
	}

	announceChange := updated.Executor != cur.Executor || updated.Model != cur.Model
	if _, switchErr := s.executeMemberSwitchLocked(ctx, entry, cur, updated, true, announceChange); switchErr != nil {
		log.Printf("swarm %s: deferred switch for %s failed: %v", entry.ID, cur.Name, switchErr)
	}
}

func (s *Service) flushMemberInbox(ctx context.Context, swarmID, memberID string) {
	mu := s.memberLock(swarmID, memberID)
	mu.Lock()
	defer mu.Unlock()

	var member Member
	var pending []Message
	var highWatermark int64
	err := s.store.WithInstance(swarmID, func(db *InstanceDB) error {
		var getErr error
		member, getErr = db.GetMember(memberID)
		if getErr != nil || member.Paused || member.Retired || strings.TrimSpace(member.SessionID) == "" {
			return getErr
		}
		read, readErr := db.GetMemberRead(memberID)
		if readErr != nil {
			return readErr
		}
		msgs, listErr := db.ListInboxMessages(memberID, read.LastDeliveredMsgID, maxInboxBatchLimit)
		if listErr != nil || len(msgs) == 0 {
			return listErr
		}
		highWatermark = msgs[len(msgs)-1].ID
		for _, m := range msgs {
			if shouldDeliverMessageToMember(m, memberID, s.maxMentionHops) {
				pending = append(pending, m)
			}
		}
		return nil
	})
	if err != nil || highWatermark == 0 {
		return
	}
	if len(pending) == 0 {
		// Advance cursor past non-targeted/system/hop-limited messages without poking the terminal.
		_ = s.store.WithInstance(swarmID, func(db *InstanceDB) error {
			_, advErr := db.AdvanceDeliveredMsgID(memberID, highWatermark)
			return advErr
		})
		return
	}

	obs, obsErr := s.driver.Observe(ctx, member.SessionID)
	if obsErr != nil || obs.State != StateIdle {
		return
	}

	text := BuildInboxDeliveryText(pending)
	reqID := fmt.Sprintf("swarm-%s-flush-%d", memberID, highWatermark)
	if sendErr := s.driver.SendText(ctx, member.SessionID, reqID, text); sendErr != nil {
		log.Printf("swarm %s: flush inbox for %s failed: %v", swarmID, member.Name, sendErr)
		return
	}
	_ = s.store.WithInstance(swarmID, func(db *InstanceDB) error {
		_, advErr := db.AdvanceDeliveredMsgID(memberID, highWatermark)
		return advErr
	})
}

// RunDueCronsOnce triggers all due periodic crons and one-shot alarms in unpaused Swarms.
func (s *Service) RunDueCronsOnce(ctx context.Context) {
	if s.store == nil {
		return
	}
	swarms, err := s.store.ListSwarms(SwarmFilter{IncludeArchived: false})
	if err != nil {
		return
	}
	now := s.nowTime()
	nowMS := now.UnixMilli()

	for _, entry := range swarms {
		if ctx.Err() != nil {
			return
		}
		if entry.Paused || entry.Archived {
			continue
		}
		var due []CronJob
		if err := s.store.WithInstance(entry.ID, func(db *InstanceDB) error {
			var listErr error
			due, listErr = db.ListDueCrons(nowMS)
			return listErr
		}); err != nil {
			continue
		}
		for _, job := range due {
			if ctx.Err() != nil {
				return
			}
			s.fireCronJob(ctx, entry, job, now)
		}
	}
}

func (s *Service) fireCronJob(ctx context.Context, entry SwarmEntry, job CronJob, now time.Time) {
	latestEntry, entryErr := s.store.GetSwarm(entry.ID)
	if entryErr != nil || latestEntry.Paused || latestEntry.Archived {
		return
	}
	entry = latestEntry

	nowMS := now.UnixMilli()
	var updatedJob CronJob
	var createdMsg Message
	var shouldDeliver bool

	err := s.store.WithInstance(entry.ID, func(db *InstanceDB) error {
		return db.Tx(func(tx *sql.Tx) error {
			// Re-verify catalog pause/archive state inside the serialized transaction so a
			// concurrent pause cannot slip in between listing due crons and recording the run.
			freshEntry, freshErr := s.store.GetSwarm(entry.ID)
			if freshErr != nil || freshEntry.Paused || freshEntry.Archived {
				return nil
			}
			entry = freshEntry

			cur, curErr := scanCron(tx.QueryRow(
				`SELECT `+cronSelectCols+` FROM crons WHERE id = ?`,
				job.ID,
			))
			if curErr != nil {
				if errors.Is(curErr, ErrCronMissing) {
					return nil
				}
				return curErr
			}
			// Guard against concurrent disable, reschedule, timezone change, or duplicate fire.
			if !cur.Enabled || cur.NextRunMS != job.NextRunMS || cur.Schedule != job.Schedule || cur.Timezone != job.Timezone {
				return nil
			}

			target, getErr := scanMember(tx.QueryRow(
				`SELECT `+memberSelectCols+` FROM members WHERE id = ?`,
				cur.TargetMemberID,
			))
			if getErr != nil {
				if errors.Is(getErr, ErrMemberMissing) {
					_, _, _ = recordCronRunIfMatchTx(tx, cur, nowMS, 0, false)
					return nil
				}
				return getErr
			}
			if target.Retired {
				_, _, _ = recordCronRunIfMatchTx(tx, cur, nowMS, 0, false)
				return nil
			}
			if target.Paused {
				// Paused member stays completely silent until resumed.
				return nil
			}

			var nextRunMS int64
			var enabled bool
			if isOneShotCron(cur) {
				nextRunMS = 0
				enabled = false
			} else {
				var evalErr error
				nextRunMS, evalErr = EvaluateNextCronRunMS(cur.Schedule, cur.Timezone, now)
				if evalErr != nil {
					nextRunMS = 0
					enabled = false
				} else {
					enabled = true
				}
			}

			var matched bool
			var recErr error
			updatedJob, matched, recErr = recordCronRunIfMatchTx(tx, cur, nowMS, nextRunMS, enabled)
			if recErr != nil || !matched {
				return recErr
			}

			authorName := "定时闹钟"
			if name := strings.TrimSpace(cur.Name); name != "" {
				authorName = "定时闹钟 · " + name
			}
			if cur.DeliveryMode == CronDeliveryGroup {
				createdMsg, recErr = insertMessageTx(tx, Message{
					Kind:              MsgGroup,
					AuthorKind:        AuthorSystem,
					AuthorName:        authorName,
					RecipientMemberID: "",
					Body:              formatGroupCronBody(cur.Prompt, target),
					Mentions:          []string{target.ID},
					HopCount:          0,
					CreatedMS:         nowMS,
				}, nowMS)
			} else {
				createdMsg, recErr = insertMessageTx(tx, Message{
					Kind:              MsgCron,
					AuthorKind:        AuthorSystem,
					AuthorName:        authorName,
					RecipientMemberID: cur.TargetMemberID,
					Body:              cur.Prompt,
					HopCount:          0,
					CreatedMS:         nowMS,
				}, nowMS)
			}
			if recErr != nil {
				return recErr
			}
			shouldDeliver = true
			return nil
		})
	})
	if err != nil || !shouldDeliver {
		return
	}

	s.events.Publish(entry.ID, EventMessageCreated, createdMsg)
	s.events.Publish(entry.ID, EventCronFired, updatedJob)
	s.deliverOrWakeMember(ctx, entry, updatedJob.TargetMemberID, createdMsg.ID)
}

func formatGroupCronBody(prompt string, target Member) string {
	prompt = strings.TrimSpace(prompt)
	targetName := strings.TrimSpace(target.Name)
	if targetName == "" {
		return prompt
	}
	parsed := ParseMentions(prompt, []Member{target}, "")
	for _, tok := range parsed.Tokens {
		if target.ID != "" && tok == target.ID {
			return prompt
		}
	}
	return "@" + targetName + " " + prompt
}

// RunIdleTicksOnce runs cursor-deduplicated Idle Ticks for idle members and crash-revive
// backoff for offline members with open todo/doing tasks.
func (s *Service) RunIdleTicksOnce(ctx context.Context) {
	if s.store == nil || s.driver == nil {
		return
	}
	swarms, err := s.store.ListSwarms(SwarmFilter{IncludeArchived: false})
	if err != nil {
		return
	}
	now := s.nowTime()

	for _, entry := range swarms {
		if ctx.Err() != nil {
			return
		}
		if entry.Paused || entry.Archived {
			continue
		}
		var members []Member
		if err := s.store.WithInstance(entry.ID, func(db *InstanceDB) error {
			var listErr error
			members, listErr = db.ListMembers(false)
			return listErr
		}); err != nil {
			continue
		}
		for _, m := range members {
			if ctx.Err() != nil {
				return
			}
			if m.Paused || m.Retired {
				continue
			}
			s.evaluateMemberTickOrRevive(ctx, entry, m.ID, now)
		}
	}
}

func (s *Service) evaluateMemberTickOrRevive(ctx context.Context, entry SwarmEntry, memberID string, now time.Time) {
	mu := s.memberLock(entry.ID, memberID)
	mu.Lock()

	var member Member
	var tickState TickState
	var openTasks []Task
	err := s.store.WithInstance(entry.ID, func(db *InstanceDB) error {
		var dbErr error
		member, dbErr = db.GetMember(memberID)
		if dbErr != nil {
			return dbErr
		}
		tickState, dbErr = db.GetTickState(memberID)
		if dbErr != nil {
			return dbErr
		}
		openTasks, dbErr = db.ListTasks(TaskFilter{
			AssigneeMemberID: memberID,
			Statuses:         []TaskStatus{TaskTodo, TaskDoing},
		})
		return dbErr
	})
	if err != nil || member.Paused || member.Retired {
		mu.Unlock()
		return
	}

	var obs RuntimeObservation
	if strings.TrimSpace(member.SessionID) == "" {
		obs = RuntimeObservation{State: StateOffline}
	} else {
		var obsErr error
		obs, obsErr = s.driver.Observe(ctx, member.SessionID)
		if obsErr != nil {
			mu.Unlock()
			return
		}
		if obs.State == "" {
			obs.State = StateOffline
		}
	}

	if strings.TrimSpace(member.PendingSwitchMode) != "" && obs.State != StateWorking {
		s.executePendingSwitchLocked(ctx, entry, member)
		mu.Unlock()
		return
	}

	switch obs.State {
	case StateOffline:
		alert, alertMsg := s.handleOfflineReviveLocked(ctx, entry, member, tickState, openTasks, now)
		mu.Unlock()
		if alertMsg != nil {
			s.events.Publish(entry.ID, EventMessageCreated, *alertMsg)
		}
		if alert != nil {
			s.emitHumanAlert(ctx, *alert)
		}
		return

	case StateWorking:
		if tickState.ReviveCount > 0 || tickState.NextReviveMS > 0 {
			tickState.ReviveCount = 0
			tickState.NextReviveMS = 0
			_ = s.store.WithInstance(entry.ID, func(db *InstanceDB) error {
				_, saveErr := db.SaveTickState(tickState)
				return saveErr
			})
		}
		mu.Unlock()
		return

	case StateIdle:
		tickMsg := s.handleIdleTickLocked(ctx, entry, member, tickState, openTasks, obs, now)
		mu.Unlock()
		if tickMsg != nil {
			s.events.Publish(entry.ID, EventMessageCreated, *tickMsg)
		}
	default:
		mu.Unlock()
	}
}

func (s *Service) handleOfflineReviveLocked(
	ctx context.Context,
	entry SwarmEntry,
	member Member,
	st TickState,
	openTasks []Task,
	now time.Time,
) (*HumanAlert, *Message) {
	if len(openTasks) == 0 {
		return nil, nil
	}
	nowMS := now.UnixMilli()
	maxAttempts := len(s.reviveBackoffs)
	if maxAttempts <= 0 {
		maxAttempts = DefaultMaxReviveAttempts
	}

	if st.ReviveCount >= maxAttempts {
		// If the final attempt launched cleanly earlier and then died again after backoff, alert once.
		if st.NextReviveMS > 0 && nowMS >= st.NextReviveMS {
			st.NextReviveMS = 0
			_ = s.store.WithInstance(entry.ID, func(db *InstanceDB) error {
				_, err := db.SaveTickState(st)
				return err
			})
			return s.recordReviveExhaustedLocked(entry, member, maxAttempts, "进程重启后再次异常退出", nowMS)
		}
		return nil, nil
	}

	if st.NextReviveMS > 0 && nowMS < st.NextReviveMS {
		return nil, nil
	}

	attemptIdx := st.ReviveCount
	backoff := s.reviveBackoffs[attemptIdx]
	_, launchErr := s.launchMemberLocked(ctx, entry, member)

	st.ReviveCount = attemptIdx + 1
	st.NextReviveMS = nowMS + backoff.Milliseconds()

	if launchErr != nil && st.ReviveCount >= maxAttempts {
		// All maxAttempts consecutive launch attempts failed: stop reviving and alert @human once.
		st.NextReviveMS = 0
		_ = s.store.WithInstance(entry.ID, func(db *InstanceDB) error {
			_, err := db.SaveTickState(st)
			return err
		})
		return s.recordReviveExhaustedLocked(entry, member, maxAttempts, launchErr.Error(), nowMS)
	}

	_ = s.store.WithInstance(entry.ID, func(db *InstanceDB) error {
		_, err := db.SaveTickState(st)
		return err
	})
	return nil, nil
}

func (s *Service) recordReviveExhaustedLocked(
	entry SwarmEntry,
	member Member,
	attempts int,
	reasonDetail string,
	nowMS int64,
) (*HumanAlert, *Message) {
	body := fmt.Sprintf("@human 成员「%s」处于离线状态但仍有未完成任务，连续 %d 次自动拉起失败，已停止重试：%s",
		member.Name, attempts, strings.TrimSpace(reasonDetail))
	var alertMsg *Message
	_ = s.store.WithInstance(entry.ID, func(db *InstanceDB) error {
		msg, err := db.CreateMessage(Message{
			Kind:       MsgGroup,
			AuthorKind: AuthorSystem,
			AuthorName: authorFallback(AuthorSystem),
			Body:       body,
			Mentions:   []string{MentionHuman},
			HopCount:   0,
			CreatedMS:  nowMS,
		})
		if err == nil {
			alertMsg = &msg
		}
		return err
	})
	alert := &HumanAlert{
		SwarmID:    entry.ID,
		SwarmName:  entry.Name,
		MemberID:   member.ID,
		MemberName: member.Name,
		Reason:     "revive_failed",
		Body:       body,
		CreatedMS:  nowMS,
	}
	return alert, alertMsg
}

func (s *Service) handleIdleTickLocked(
	ctx context.Context,
	entry SwarmEntry,
	member Member,
	st TickState,
	openTasks []Task,
	obs RuntimeObservation,
	now time.Time,
) *Message {
	reviveCleared := st.ReviveCount > 0 || st.NextReviveMS > 0
	if reviveCleared {
		st.ReviveCount = 0
		st.NextReviveMS = 0
	}

	lastAct := obs.LastActivityAt
	if lastAct.IsZero() && member.UpdatedMS > 0 {
		candidate := time.UnixMilli(member.UpdatedMS)
		if !candidate.After(now) {
			lastAct = candidate
		}
	}
	if !lastAct.IsZero() && now.Sub(lastAct) < s.idleTickInterval {
		if reviveCleared {
			_ = s.saveTickStateBestEffort(entry.ID, st)
		}
		return nil
	}
	if st.LastTickMS > 0 && now.Sub(time.UnixMilli(st.LastTickMS)) < s.idleTickInterval {
		if reviveCleared {
			_ = s.saveTickStateBestEffort(entry.ID, st)
		}
		return nil
	}

	var unreadCount int
	var maxUnreadMsgID int64
	err := s.store.WithInstance(entry.ID, func(db *InstanceDB) error {
		var err error
		unreadCount, maxUnreadMsgID, err = unreadSummaryForTick(db, member.ID, s.maxMentionHops)
		return err
	})
	if err != nil {
		return nil
	}

	cursor := computeIdleTickCursor(member.MissionVersion, openTasks, maxUnreadMsgID)
	prevMissionVer := parseCursorMissionVersion(st.LastCursor)
	missionChanged := member.MissionVersion != prevMissionVer

	// Nothing pending and mission unchanged: stay silent and sync baseline cursor.
	if len(openTasks) == 0 && unreadCount == 0 && !missionChanged {
		if st.LastCursor != cursor || st.RepeatedCount != 0 || reviveCleared {
			st.LastCursor = cursor
			st.RepeatedCount = 0
			_ = s.saveTickStateBestEffort(entry.ID, st)
		}
		return nil
	}

	// Same cursor already ticked at least once: stay silent to prevent spam.
	if cursor == st.LastCursor && st.RepeatedCount >= 1 {
		if reviveCleared {
			_ = s.saveTickStateBestEffort(entry.ID, st)
		}
		return nil
	}

	text := BuildIdleTickText(IdleTickSummary{
		MemberName:     member.Name,
		MissionChanged: missionChanged,
		MissionVersion: member.MissionVersion,
		OpenTasks:      openTasks,
		UnreadCount:    unreadCount,
	})
	if strings.TrimSpace(text) == "" {
		return nil
	}

	nowMS := now.UnixMilli()
	reqID := fmt.Sprintf("swarm-%s-tick-%d", member.ID, nowMS)
	if sendErr := s.driver.SendText(ctx, member.SessionID, reqID, text); sendErr != nil {
		log.Printf("swarm %s: idle tick send to %s failed: %v", entry.ID, member.Name, sendErr)
		return nil
	}

	var createdMsg *Message
	_ = s.store.WithInstance(entry.ID, func(db *InstanceDB) error {
		msg, msgErr := db.CreateMessage(Message{
			Kind:              MsgTick,
			AuthorKind:        AuthorSystem,
			AuthorName:        authorFallback(AuthorSystem),
			RecipientMemberID: member.ID,
			Body:              text,
			HopCount:          0,
			CreatedMS:         nowMS,
		})
		if msgErr == nil {
			createdMsg = &msg
		}
		st.LastCursor = cursor
		st.RepeatedCount = 1
		st.LastTickMS = nowMS
		_, saveErr := db.SaveTickState(st)
		return saveErr
	})
	return createdMsg
}

func (s *Service) saveTickStateBestEffort(swarmID string, st TickState) error {
	return s.store.WithInstance(swarmID, func(db *InstanceDB) error {
		_, err := db.SaveTickState(st)
		return err
	})
}

func unreadSummaryForTick(db *InstanceDB, memberID string, maxHops int) (int, int64, error) {
	read, err := db.GetMemberRead(memberID)
	if err != nil {
		return 0, 0, err
	}
	var count int
	var maxID sql.NullInt64
	err = db.db.QueryRow(
		`SELECT COUNT(*), MAX(id)
		 FROM messages
		 WHERE id > ?
		   AND (recipient_member_id = '' OR recipient_member_id = ?)
		   AND author_member_id != ?
		   AND kind IN ('group', 'direct', 'cron')
		   AND hop_count < ?`,
		read.LastReadMsgID, memberID, memberID, maxHops,
	).Scan(&count, &maxID)
	if err != nil {
		return 0, 0, err
	}
	return count, maxID.Int64, nil
}

// computeIdleTickCursor returns a deterministic sha1-backed cursor over mission_version,
// open tasks (id, status, version), and max_unread_msg_id.
func computeIdleTickCursor(missionVersion int, openTasks []Task, maxUnreadMsgID int64) string {
	sorted := make([]Task, len(openTasks))
	copy(sorted, openTasks)
	sort.Slice(sorted, func(i, j int) bool {
		return sorted[i].ID < sorted[j].ID
	})

	var b strings.Builder
	fmt.Fprintf(&b, "m:%d|", missionVersion)
	for _, t := range sorted {
		fmt.Fprintf(&b, "t:%s:%s:%d|", t.ID, t.Status, t.Version)
	}
	fmt.Fprintf(&b, "msg:%d", maxUnreadMsgID)

	sum := sha1.Sum([]byte(b.String()))
	return fmt.Sprintf("m:%d|%s", missionVersion, hex.EncodeToString(sum[:]))
}

func parseCursorMissionVersion(cursor string) int {
	if !strings.HasPrefix(cursor, "m:") {
		// Newly initialized members start at mission_version=1 (delivered via bootstrap prompt).
		return 1
	}
	rest := cursor[2:]
	if idx := strings.IndexByte(rest, '|'); idx >= 0 {
		rest = rest[:idx]
	}
	ver, err := strconv.Atoi(rest)
	if err != nil || ver <= 0 {
		return 1
	}
	return ver
}
