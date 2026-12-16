package runtime

import (
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/google/uuid"
	"github.com/ybz21/Roami/internal/filelock"
	"github.com/ybz21/Roami/internal/memguard"
	memrelief "github.com/ybz21/Roami/internal/memguard/relief"
	sessionbackend "github.com/ybz21/Roami/internal/session/backend"
)

const MemoryReclaimEnv = "ROAM_MEMORY_RECLAIM"
const MemoryCompactEnv = "ROAM_MEMORY_COMPACT"

type sessionMemoryRecord struct {
	memrelief.State
	PauseReason       string `json:"pauseReason,omitempty"`
	MemoryResumeUntil int64  `json:"memoryResumeUntil,omitempty"`
}

func (r Runtime) now() time.Time {
	if r.Now != nil {
		return r.Now()
	}
	return time.Now()
}

func (r Runtime) MemoryRecoveryEnabled(key string) bool {
	v := strings.ToLower(strings.TrimSpace(r.EnvValue(key)))
	return v != "off" && v != "0" && v != "false"
}

func (r Runtime) memoryStatePath(name string) string {
	return filepath.Join(r.DataDir, "session-memory", fmt.Sprintf("%x.json", sha256.Sum256([]byte(name))))
}

func (r Runtime) readMemoryRecord(name string) sessionMemoryRecord {
	var s sessionMemoryRecord
	b, err := os.ReadFile(r.memoryStatePath(name))
	if err == nil {
		_ = json.Unmarshal(b, &s)
	}
	return s
}

func (r Runtime) saveMemoryRecord(name string, s sessionMemoryRecord) error {
	path := r.memoryStatePath(name)
	if err := os.MkdirAll(filepath.Dir(path), 0700); err != nil {
		return err
	}
	b, err := json.Marshal(s)
	if err != nil {
		return err
	}
	f, err := os.CreateTemp(filepath.Dir(path), ".memory-")
	if err != nil {
		return err
	}
	defer os.Remove(f.Name())
	if _, err = f.Write(b); err != nil {
		_ = f.Close()
		return err
	}
	if err = f.Close(); err != nil {
		return err
	}
	return os.Rename(f.Name(), path)
}

func (r Runtime) MemoryReliefState(name string) memrelief.State {
	return r.readMemoryRecord(name).State
}

func (r Runtime) PauseReason(name string) string {
	return r.readMemoryRecord(name).PauseReason
}

func (r Runtime) MemoryResumeGrace(name string) bool {
	return r.now().Unix() < r.readMemoryRecord(name).MemoryResumeUntil
}

// Shared with pause/resume so competing CLI processes cannot repeat recovery.
func (r Runtime) LockSessionMemory(name string) (func(), error) {
	dir := filepath.Join(r.DataDir, "locks")
	if err := os.MkdirAll(dir, 0700); err != nil {
		return nil, err
	}
	f, err := os.OpenFile(filepath.Join(dir, fmt.Sprintf("session-pause-%x.lock", sha256.Sum256([]byte(name)))), os.O_CREATE|os.O_RDWR, 0600)
	if err != nil {
		return nil, err
	}
	unlock, err := filelock.Lock(f, false, false)
	if err != nil {
		_ = f.Close()
		return nil, err
	}
	return func() { _ = unlock(); _ = f.Close() }, nil
}

func nativePanePIDs(state sessionbackend.SessionState) []int {
	if len(state.PaneProcesses) > 0 {
		pids := make([]int, 0, len(state.PaneProcesses))
		for _, proc := range state.PaneProcesses {
			if proc.PID > 0 {
				pids = append(pids, proc.PID)
			}
		}
		return pids
	}
	if state.PID > 0 {
		return []int{state.PID}
	}
	return nil
}

// SetPausedNative freezes or thaws all pane scopes belonging to a native session.
func (r Runtime) SetPausedNative(ctx context.Context, state sessionbackend.SessionState, pause bool, reason string) error {
	name := state.SessionID
	unlock, err := r.LockSessionMemory(name)
	if err != nil {
		return err
	}
	defer unlock()
	rec := r.readMemoryRecord(name)
	if pause && reason != "manual" && r.now().Unix() < rec.MemoryResumeUntil {
		return nil
	}
	pids := nativePanePIDs(state)
	if len(pids) == 0 {
		return fmt.Errorf("SESSION_PAUSE_UNAVAILABLE")
	}
	before := make(map[int]bool, len(pids))
	for _, pid := range pids {
		frozen, err := memguard.FreezeState(pid)
		if err != nil {
			return fmt.Errorf("SESSION_PAUSE_UNAVAILABLE: %w", err)
		}
		before[pid] = frozen
	}
	changed := []int{}
	rollback := func(cause error) error {
		for _, pid := range changed {
			if err := memguard.Freeze(pid, before[pid]); err != nil {
				cause = errors.Join(cause, err)
			}
		}
		return fmt.Errorf("SESSION_PAUSE_FAILED: %w", cause)
	}
	for _, pid := range pids {
		if before[pid] == pause {
			continue
		}
		changed = append(changed, pid)
		if err := memguard.Freeze(pid, pause); err != nil {
			return rollback(err)
		}
	}
	if !pause {
		rec.MemoryResumeUntil = r.now().Unix() + 30
		rec.PauseReason = ""
	} else {
		rec.PauseReason = reason
	}
	if err := r.saveMemoryRecord(name, rec); err != nil {
		return rollback(err)
	}
	return nil
}

// ReclaimNativeSession pushes cold memory of a native session to swap.
func (r Runtime) ReclaimNativeSession(state sessionbackend.SessionState, automatic bool) (memrelief.State, error) {
	name := state.SessionID
	unlock, err := r.LockSessionMemory(name)
	if err != nil {
		return memrelief.State{}, err
	}
	defer unlock()
	rec := r.readMemoryRecord(name)
	if automatic && (!r.MemoryRecoveryEnabled(MemoryReclaimEnv) || r.now().Unix() < rec.MemoryResumeUntil || r.now().Unix()-rec.ReclaimAt < int64(memrelief.ReclaimCooldown/time.Second)) {
		return rec.State, nil
	}
	rec.ReclaimAt = r.now().Unix()
	rec.Reclaimed = 0
	rec.SwapDelta = 0
	seen := map[string]bool{}
	pids := []int{}
	var before, swapBefore int64
	for _, pid := range nativePanePIDs(state) {
		scope := memguard.ScopeOf(pid)
		if scope == "" || seen[scope] {
			continue
		}
		seen[scope] = true
		cur, _, ok := memguard.Current(pid)
		if !ok {
			continue
		}
		sw, _ := memguard.SwapOf(pid)
		before += cur
		swapBefore += sw
		pids = append(pids, pid)
	}
	rec.ReclaimStatus = "unavailable"
	n := memrelief.Bytes(before, memguard.SwapFree())
	if len(pids) > 0 && n == 0 {
		rec.ReclaimStatus = "no-swap"
	}
	if len(pids) > 0 && n > 0 {
		rec.ReclaimStatus = "failed"
		deadline := time.Now().Add(time.Second)
		for _, pid := range pids {
			if time.Now().After(deadline) {
				break
			}
			_ = memguard.Reclaim(pid, n/int64(len(pids)))
		}
		var after, swapAfter int64
		for _, pid := range pids {
			cur, _, ok := memguard.Current(pid)
			if ok {
				after += cur
			}
			sw, _ := memguard.SwapOf(pid)
			swapAfter += sw
		}
		if swapAfter > swapBefore {
			rec.SwapDelta = swapAfter - swapBefore
		}
		if after < before && rec.SwapDelta > 0 {
			rec.Reclaimed = before - after
			rec.ReclaimStatus = "done"
		}
	}
	if err := r.saveMemoryRecord(name, rec); err != nil {
		return rec.State, err
	}
	return rec.State, nil
}

func (r Runtime) compactNativeProbe(ctx context.Context, backend sessionbackend.SessionBackend, state sessionbackend.SessionState, automatic bool) (string, error) {
	pids := nativePanePIDs(state)
	if len(pids) != 1 {
		return "", fmt.Errorf("MEMORY_COMPACT_DEFERRED")
	}
	kind := foregroundCompactKind(pids[0])
	if kind == "" {
		return "", fmt.Errorf("MEMORY_COMPACT_UNSUPPORTED")
	}
	if automatic && state.Attached > 0 {
		return "", fmt.Errorf("MEMORY_COMPACT_DEFERRED")
	}
	capRes, err := backend.Capture(ctx, sessionbackend.Target{SessionID: state.SessionID, PaneID: state.ActivePaneID}, sessionbackend.CaptureOpts{})
	if err != nil {
		return "", err
	}
	if !memrelief.EmptyPrompt(kind, capRes.Text, capRes.Mode.CursorY) {
		return "", fmt.Errorf("MEMORY_COMPACT_DEFERRED")
	}
	for _, pid := range pids {
		frozen, err := memguard.FreezeState(pid)
		if err != nil || frozen {
			return "", fmt.Errorf("MEMORY_COMPACT_DEFERRED")
		}
	}
	return fmt.Sprintf("%d\t%d\n%s", pids[0], capRes.Mode.CursorY, capRes.Text), nil
}

// CompactNativeSession sends /compact to an idle agent running in a single-pane native session.
func (r Runtime) CompactNativeSession(ctx context.Context, backend sessionbackend.SessionBackend, state sessionbackend.SessionState, automatic bool) (memrelief.State, error) {
	name := state.SessionID
	unlock, err := r.LockSessionMemory(name)
	if err != nil {
		return memrelief.State{}, err
	}
	defer unlock()
	rec := r.readMemoryRecord(name)
	previous := rec
	if automatic && (!r.MemoryRecoveryEnabled(MemoryCompactEnv) || r.now().Unix() < rec.MemoryResumeUntil || r.now().Unix()-rec.CompactAt < int64(memrelief.CompactCooldown/time.Second)) {
		return rec.State, nil
	}
	probe, err := r.compactNativeProbe(ctx, backend, state, automatic)
	if err == nil {
		time.Sleep(100 * time.Millisecond)
		again, e := r.compactNativeProbe(ctx, backend, state, automatic)
		if e != nil || again != probe {
			err = fmt.Errorf("MEMORY_COMPACT_DEFERRED")
		}
	}
	rec.CompactStatus = "deferred"
	if err != nil && strings.Contains(err.Error(), "UNSUPPORTED") {
		rec.CompactStatus = "unsupported"
	}
	if err == nil {
		rec.CompactAt = r.now().Unix()
		rec.CompactStatus = "requested"
		if e := r.saveMemoryRecord(name, rec); e != nil {
			return rec.State, e
		}
		_, err = backend.Submit(ctx, sessionbackend.Target{SessionID: name, PaneID: state.ActivePaneID}, sessionbackend.SubmitReq{
			RequestID:      uuid.NewString(),
			Payload:        "/compact",
			SubmitEnter:    true,
			BracketedPaste: true,
		})
		if err != nil {
			rec.CompactStatus = "unknown"
		}
	}
	if rec == previous {
		return rec.State, err
	}
	if e := r.saveMemoryRecord(name, rec); e != nil {
		return rec.State, e
	}
	if automatic {
		return rec.State, nil
	}
	return rec.State, err
}
