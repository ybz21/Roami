package sessionhost

import (
	"context"
	"errors"
	"fmt"
	"path/filepath"
	"reflect"
	"strings"
	"sync"
	"testing"
	"time"
	"unsafe"

	"github.com/ybz21/Roami/internal/session/backend"
)

func TestCoordDBAtomicSwitchIdempotencyAndDrainCap(t *testing.T) {
	db, err := OpenCoordDB(filepath.Join(t.TempDir(), "session-host.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()

	for _, id := range []string{"h1", "h2", "h3", "h4"} {
		if err := db.RegisterHost(HostRecord{HostID: id, Version: "1.0", Endpoint: "/tmp/" + id + ".sock"}); err != nil {
			t.Fatal(err)
		}
	}

	// Concurrent initial switch: exactly one wins CAS from generation 0 -> 1.
	var wg sync.WaitGroup
	wins := make(chan string, 2)
	for _, target := range []string{"h1", "h2"} {
		wg.Add(1)
		go func(tid string) {
			defer wg.Done()
			if _, err := db.SwitchHost(tid, "", 0, 2); err == nil {
				wins <- tid
			}
		}(target)
	}
	wg.Wait()
	close(wins)
	var winner string
	count := 0
	for w := range wins {
		winner = w
		count++
	}
	if count != 1 {
		t.Fatalf("expected exactly 1 CAS winner, got %d", count)
	}

	ptr, err := db.Pointer()
	if err != nil || ptr.CurrentHost != winner || ptr.Generation != 1 {
		t.Fatalf("unexpected pointer: %+v err=%v", ptr, err)
	}

	// Idempotent admission & stale generation rejection.
	op, existed, err := db.AdmitCreate("op-1", "digest-a", winner, 1)
	if err != nil || existed || op.State != OpStateAccepted {
		t.Fatalf("AdmitCreate = %+v existed=%v err=%v", op, existed, err)
	}
	// Duplicate with same digest returns existing record.
	op2, existed, err := db.AdmitCreate("op-1", "digest-a", winner, 1)
	if err != nil || !existed || op2.OperationID != "op-1" {
		t.Fatalf("duplicate AdmitCreate failed: %+v existed=%v err=%v", op2, existed, err)
	}
	// Duplicate with conflicting digest is rejected.
	if _, _, err := db.AdmitCreate("op-1", "digest-other", winner, 1); !errors.Is(err, ErrOperationConflict) {
		t.Fatalf("expected ErrOperationConflict, got %v", err)
	}
	// Only one worker can claim start.
	c1, _ := db.ClaimStart("op-1", winner)
	c2, _ := db.ClaimStart("op-1", winner)
	if !c1 || c2 {
		t.Fatalf("ClaimStart must succeed exactly once: c1=%v c2=%v", c1, c2)
	}

	// Switch to h3 (1 draining: winner) and h4 (2 draining: winner, h3).
	next := "h2"
	if winner == "h2" {
		next = "h1"
	}
	if _, err := db.SwitchHost("h3", winner, 1, 2); err != nil {
		t.Fatalf("switch to h3 failed: %v", err)
	}
	// Stale host must reject new operation.
	if _, _, err := db.AdmitCreate("op-stale", "d", winner, 1); !errors.Is(err, sessionbackend.ErrStaleGeneration) {
		t.Fatalf("expected ErrStaleGeneration, got %v", err)
	}
	if _, err := db.SwitchHost("h4", "h3", 2, 2); err != nil {
		t.Fatalf("switch to h4 failed: %v", err)
	}
	// Now 2 hosts are draining (winner, h3) -> switching to a fresh host must hit ErrDrainingCap!
	if _, err := db.SwitchHost(next, "h4", 3, 2); !errors.Is(err, sessionbackend.ErrDrainingCap) {
		t.Fatalf("expected ErrDrainingCap with 2 draining hosts, got %v", err)
	}

	// Rollback to h3 succeeds and increments generation to 4 (h3 stops draining, h4 starts draining).
	ptr, err = db.SwitchHost("h3", "h4", 3, 2)
	if err != nil || ptr.CurrentHost != "h3" || ptr.Generation != 4 {
		t.Fatalf("rollback failed: ptr=%+v err=%v", ptr, err)
	}
}

func TestPanePublishesModeBeforeOutput(t *testing.T) {
	pane := &managedPane{
		id:        "pane",
		paneGen:   1,
		vt:        NewEmulator(80, 24, DefaultScrollback),
		maxReplay: defaultReplayBytes,
		subs:      make(map[*paneSub]struct{}),
	}
	stream := pane.attach(sessionbackend.AttachOpts{ClientID: "test", ReadOnly: true})
	defer stream.Close()
	wantEvent := func(kind sessionbackend.StreamEventKind) sessionbackend.StreamEvent {
		t.Helper()
		select {
		case event := <-stream.Events():
			if event.Kind != kind {
				t.Fatalf("event kind = %s, want %s", event.Kind, kind)
			}
			return event
		default:
			t.Fatalf("missing %s event", kind)
			return sessionbackend.StreamEvent{}
		}
	}
	wantEvent(sessionbackend.EventSnapshot)

	output := "\x1b[?1049h\x1b[?1000h\x1b[?1006hready"
	pane.handleOutput([]byte(output))
	mode := wantEvent(sessionbackend.EventMode)
	if mode.Mode == nil || !mode.Mode.AltScreen || !mode.Mode.MouseOn || !mode.Mode.MouseSGR {
		t.Fatalf("mode = %+v, want alternate screen with SGR mouse tracking", mode.Mode)
	}
	data := wantEvent(sessionbackend.EventOutput)
	if string(data.Data) != output || data.Seq != mode.Seq+1 {
		t.Fatalf("output = %q at sequence %d, want %q at sequence %d", data.Data, data.Seq, output, mode.Seq+1)
	}
}

func TestEmulatorQueriesScrollbackAndLastRealCol(t *testing.T) {
	em := NewEmulator(40, 4, 100)
	// Overflow 4-row screen into scrollback.
	em.Feed([]byte("line1\r\nline2\r\nline3\r\nline4\r\nline5\r\nline6"))
	if txt := em.CaptureText(10, true); !strings.Contains(txt, "line1") || !strings.Contains(txt, "line6") {
		t.Fatalf("scrollback missing: %q", txt)
	}

	// DSR cursor query (ESC[6n) and DA1 (ESC[c) get immediate server replies.
	em.Feed([]byte("\x1b[2;5H"))
	replies, _ := em.Feed([]byte("\x1b[6n\x1b[c"))
	if len(replies) != 2 || string(replies[0]) != "\x1b[2;5R" || string(replies[1]) != "\x1b[?62;c" {
		t.Fatalf("unexpected VT replies: %q", replies)
	}

	// DECRQM (?2026$p) advertises DEC synchronized output so TUIs like agy enable ?2026h/?2026l.
	replies, _ = em.Feed([]byte("\x1b[?2026$p\x1b[?2027$p\x1b[?2026h\x1b[?2026$p\x1b[?2026l\x1b[?2026$p"))
	wantDECRPM := []string{"\x1b[?2026;2$y", "\x1b[?2027;0$y", "\x1b[?2026;1$y", "\x1b[?2026;2$y"}
	if len(replies) != len(wantDECRPM) {
		t.Fatalf("DECRQM replies = %q, want %q", replies, wantDECRPM)
	}
	for i, want := range wantDECRPM {
		if string(replies[i]) != want {
			t.Fatalf("DECRQM reply[%d] = %q, want %q", i, replies[i], want)
		}
	}

	// Dim/gray ghost suggestion ignored by LastRealCol.
	em.Feed([]byte("\x1b[?1049h\x1b[1;1Hhello \x1b[90msuggestion\x1b[0m"))
	if !em.Mode().AltScreen {
		t.Fatal("expected AltScreen=true")
	}
	if last := em.LastRealCol(0); last != 4 {
		t.Fatalf("LastRealCol = %d, want 4 ('o' of 'hello')", last)
	}

	// OSC 7 cwd tracking.
	em.Feed([]byte("\x1b]7;file://localhost/tmp/project\x07"))
	if em.Cwd() != "/tmp/project" {
		t.Fatalf("Cwd = %q, want /tmp/project", em.Cwd())
	}

	// Snapshot restores into a fresh emulator cleanly (including mouse tracking + SGR mode).
	em.Feed([]byte("\x1b[?1000;1006h"))
	snap := em.SnapshotANSI()
	em2 := NewEmulator(40, 4, 100)
	em2.Feed(snap)
	if !em2.Mode().AltScreen || !em2.Mode().MouseOn || !em2.Mode().MouseSGR || !strings.Contains(em2.CaptureText(10, false), "hello") {
		t.Fatalf("snapshot replay mismatch: mode=%+v text=%q", em2.Mode(), em2.CaptureText(10, false))
	}
}

func TestEmulatorColonSGRColorsSurviveSnapshot(t *testing.T) {
	em := NewEmulator(40, 4, 100)
	em.Feed([]byte("\x1b[1;38:5:244;48:2::11:12:13mA\x1b[38:2::20:30:40;48:5:125mB\x1b[4:3;48:2::1:2mC\x1b[mD"))
	snap := em.SnapshotANSI()
	for _, want := range []string{"\x1b[0;1;38;5;244;48;2;11;12;13mA", "\x1b[0;1;38;2;20;30;40;48;5;125mBC"} {
		if !strings.Contains(string(snap), want) {
			t.Errorf("snapshot missing %q: %q", want, snap)
		}
	}
	for name, vt := range map[string]*Emulator{"original": em, "replayed": NewEmulator(40, 4, 100)} {
		if name == "replayed" {
			vt.Feed(snap)
		}
		row := vt.cur.grid[0]
		want := []vtCell{
			{ch: 'A', width: 1, flags: vtFlagBold | vtFlagGray, fg: make256Color(244), bg: makeRGBColor(11, 12, 13)},
			{ch: 'B', width: 1, flags: vtFlagBold, fg: makeRGBColor(20, 30, 40), bg: make256Color(125)},
			{ch: 'C', width: 1, flags: vtFlagBold, fg: makeRGBColor(20, 30, 40), bg: make256Color(125)},
			{ch: 'D', width: 1},
		}
		for i, cell := range want {
			if row[i] != cell {
				t.Errorf("%s cell %d = %+v, want %+v", name, i, row[i], cell)
			}
		}
	}
}

func TestEmulatorResizePreservesBottomAndSupportsAgySequences(t *testing.T) {
	// Desktop-tall normal-screen session (10 rows) shrinking to mobile height (4 rows) must keep bottom rows & push top to scrollback.
	em := NewEmulator(20, 10, 100)
	em.Feed([]byte("row0\r\nrow1\r\nrow2\r\nrow3\r\nrow4\r\nrow5\r\nrow6\r\nrow7\r\nrow8\r\n> prompt"))
	if got := em.Mode().CursorY; got != 9 {
		t.Fatalf("before resize CursorY = %d, want 9", got)
	}
	em.Resize(20, 4)
	visible := em.CaptureText(10, false)
	if !strings.Contains(visible, "> prompt") || !strings.Contains(visible, "row8") {
		t.Fatalf("after shrink, visible screen lost bottom rows:\n%s", visible)
	}
	if strings.Contains(visible, "row0") {
		t.Fatalf("after shrink, visible screen kept top row0 instead of scrolling it into history:\n%s", visible)
	}
	if full := em.CaptureText(20, true); !strings.Contains(full, "row0") || !strings.Contains(full, "> prompt") {
		t.Fatalf("after shrink, scrollback lost top rows:\n%s", full)
	}
	if got := em.Mode().CursorY; got != 3 {
		t.Fatalf("after shrink CursorY = %d, want 3", got)
	}

	// Growing rows pulls recent scrollback back into the visible screen.
	em.Resize(20, 6)
	grown := em.CaptureText(10, false)
	if !strings.Contains(grown, "row4") || !strings.Contains(grown, "> prompt") {
		t.Fatalf("after grow, expected pulled history and prompt:\n%s", grown)
	}
	if got := em.Mode().CursorY; got != 5 {
		t.Fatalf("after grow CursorY = %d, want 5", got)
	}

	// Auto-wrap wraps long lines across rows, while DECAWM off (?7l) clamps without wrapping.
	wrap := NewEmulator(5, 4, 100)
	wrap.Feed([]byte("abcdefgh"))
	if txt := wrap.CaptureText(10, false); txt != "abcde\nfgh" {
		t.Fatalf("auto-wrap mismatch: got %q, want %q", txt, "abcde\nfgh")
	}
	wrap.Feed([]byte("\r\n\x1b[?7l1234567\x1b[?7h"))
	if lines := strings.Split(wrap.CaptureText(10, false), "\n"); len(lines) != 3 || lines[2] != "12347" {
		t.Fatalf("DECAWM off mismatch: %q", lines)
	}

	// Kitty keyboard protocol CSI < 1 u must NOT trigger DECRC (restore cursor to 0,0).
	kitty := NewEmulator(20, 5, 100)
	kitty.Feed([]byte("line0\r\nline1\r\nline2\r\n> input"))
	before := kitty.Mode()
	kitty.Feed([]byte("\x1b[<1u"))
	after := kitty.Mode()
	if after.CursorY != before.CursorY || after.CursorX != before.CursorX {
		t.Fatalf("CSI < 1 u corrupted cursor: before=(%d,%d) after=(%d,%d)", before.CursorX, before.CursorY, after.CursorX, after.CursorY)
	}

	// ECH (CSI n X), DCH (CSI n P), and ED 3 (CSI 3 J clears scrollback only).
	edit := NewEmulator(10, 2, 100)
	edit.Feed([]byte("old0\r\nold1\r\nabcdef"))
	edit.Feed([]byte("\x1b[3J"))
	if full := edit.CaptureText(10, true); strings.Contains(full, "old0") || !strings.Contains(full, "abcdef") {
		t.Fatalf("CSI 3 J should clear scrollback only: %q", full)
	}
	edit.Feed([]byte("\x1b[2G\x1b[2X"))
	if line := strings.Split(edit.CaptureText(10, false), "\n")[1]; line != "a  def" {
		t.Fatalf("ECH mismatch: got %q, want %q", line, "a  def")
	}
	edit.Feed([]byte("\x1b[2P"))
	if line := strings.Split(edit.CaptureText(10, false), "\n")[1]; line != "adef" {
		t.Fatalf("DCH mismatch: got %q, want %q", line, "adef")
	}
}

func TestHostSessionLifecycleReconnectAndSplits(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()

	logsDir := t.TempDir()
	coord, err := OpenCoordDB(filepath.Join(t.TempDir(), "session-host.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer coord.Close()

	h := NewHost(Config{HostID: "h-test", LogsDir: logsDir, Coord: coord})
	defer h.Shutdown(ctx)

	if err := coord.RegisterHost(HostRecord{HostID: "h-test", State: HostStateReady}); err != nil {
		t.Fatal(err)
	}
	if _, err := coord.SwitchHost("h-test", "", 0, 2); err != nil {
		t.Fatal(err)
	}

	ref, err := h.Create(ctx, sessionbackend.CreateSpec{
		OperationID:        "create-1",
		ExpectedGeneration: 1,
		Label:              "demo",
		Exe:                "/bin/sh",
		Env:                []string{"ROAMI_NATIVE_OK=yes"},
		Cols:               80,
		Rows:               24,
	})
	if err != nil {
		t.Fatalf("Create failed: %v", err)
	}
	// Idempotent replay with same operation ID returns same session without spawning a second PTY.
	refDup, err := h.Create(ctx, sessionbackend.CreateSpec{
		OperationID:        "create-1",
		ExpectedGeneration: 1,
		Label:              "demo",
		Exe:                "/bin/sh",
		Env:                []string{"ROAMI_NATIVE_OK=yes"},
		Cols:               80,
		Rows:               24,
	})
	if err != nil || !refDup.Reused || refDup.SessionID != ref.SessionID {
		t.Fatalf("idempotent Create failed: refDup=%+v err=%v", refDup, err)
	}

	target := sessionbackend.Target{SessionID: ref.SessionID, PaneID: ref.PaneID}
	stream1, err := h.Attach(ctx, target, sessionbackend.AttachOpts{ClientID: "web-1"})
	if err != nil {
		t.Fatal(err)
	}

	// First event must be a snapshot.
	ev := <-stream1.Events()
	if ev.Kind != sessionbackend.EventSnapshot {
		t.Fatalf("first event = %s, want snapshot", ev.Kind)
	}

	lease, err := h.ClaimControl(ctx, target, "web-1")
	if err != nil {
		t.Fatal(err)
	}
	// Stale control generation must be rejected.
	if err := h.WriteInput(ctx, target, lease.ControlGen+99, []byte("bad\n")); !errors.Is(err, sessionbackend.ErrStaleControl) {
		t.Fatalf("expected ErrStaleControl, got %v", err)
	}

	// Managed idempotent submit.
	rec1, err := h.Submit(ctx, target, sessionbackend.SubmitReq{
		RequestID:   "req-1",
		Payload:     "echo HELLO_$ROAMI_NATIVE_OK",
		SubmitEnter: true,
	})
	if err != nil || !rec1.Accepted || rec1.Duplicate {
		t.Fatalf("Submit failed: %+v err=%v", rec1, err)
	}
	rec2, err := h.Submit(ctx, target, sessionbackend.SubmitReq{
		RequestID:   "req-1",
		Payload:     "echo HELLO_$ROAMI_NATIVE_OK",
		SubmitEnter: true,
	})
	if err != nil || !rec2.Duplicate {
		t.Fatalf("duplicate Submit should be deduplicated: %+v err=%v", rec2, err)
	}

	// Wait for output to appear in Capture.
	deadline := time.Now().Add(3 * time.Second)
	for time.Now().Before(deadline) {
		capRes, err := h.Capture(ctx, target, sessionbackend.CaptureOpts{Lines: 50, IncludeHistory: true})
		if err == nil && strings.Contains(capRes.Text, "HELLO_yes") {
			break
		}
		time.Sleep(30 * time.Millisecond)
	}
	capRes, _ := h.Capture(ctx, target, sessionbackend.CaptureOpts{Lines: 50, IncludeHistory: true})
	if !strings.Contains(capRes.Text, "HELLO_yes") {
		t.Fatalf("expected HELLO_yes in capture, got:\n%s", capRes.Text)
	}

	// Detach stream1 -> process stays alive, control is released.
	_ = stream1.Close()
	st, err := h.Observe(ctx, ref.SessionID)
	if err != nil || st.Status != sessionbackend.StatusAlive || st.Attached != 0 {
		t.Fatalf("after detach, Observe = %+v err=%v", st, err)
	}

	// Split horizontally and vertically -> layout_changed broadcast + 3 live panes!
	winAfterH, pane2, err := h.SplitPane(ctx, ref.SessionID, ref.PaneID, sessionbackend.SplitSpec{
		Dir: sessionbackend.SplitHorizontal, Ratio: 0.5, Exe: "/bin/sh",
	})
	if err != nil || len(winAfterH.Layout.PaneIDs()) != 2 {
		t.Fatalf("horizontal SplitPane failed: win=%+v err=%v", winAfterH, err)
	}
	winAfterV, pane3, err := h.SplitPane(ctx, ref.SessionID, pane2, sessionbackend.SplitSpec{
		Dir: sessionbackend.SplitVertical, Ratio: 0.5, Exe: "/bin/sh",
	})
	if err != nil || len(winAfterV.Layout.PaneIDs()) != 3 {
		t.Fatalf("vertical SplitPane failed: win=%+v err=%v", winAfterV, err)
	}
	if h.ActivePaneCount() != 3 {
		t.Fatalf("ActivePaneCount = %d, want 3", h.ActivePaneCount())
	}

	// Close pane2 -> collapses cleanly to 2 panes.
	updated, err := h.ClosePane(ctx, ref.SessionID, pane2)
	if err != nil || updated == nil || len(updated.Layout.PaneIDs()) != 2 {
		t.Fatalf("ClosePane(pane2) failed: updated=%+v err=%v", updated, err)
	}

	// Close session terminates remaining panes.
	if err := h.Close(ctx, ref.SessionID); err != nil {
		t.Fatalf("Close session failed: %v", err)
	}
	if pane3 == "" || h.ActivePaneCount() != 0 {
		t.Fatalf("expected 0 active panes after Close, got %d", h.ActivePaneCount())
	}
}

func TestEmulatorSnapshotPreservesDECAWMAndDelayedWrap(t *testing.T) {
	t.Run("autowrap disabled matches continuous output", func(t *testing.T) {
		host := NewEmulator(5, 3, 20)
		host.Feed([]byte("\x1b[?7l"))
		snap := host.SnapshotANSI()

		replay := NewEmulator(5, 3, 20)
		replay.Feed(snap)

		host.Feed([]byte("abcdef"))
		replay.Feed([]byte("abcdef"))

		if got, want := replay.CaptureText(0, true), host.CaptureText(0, true); got != want || want != "abcdf" {
			t.Fatalf("replay=%q host=%q, want both %q", got, want, "abcdf")
		}
	})

	t.Run("autowrap enabled with delayed wrap matches continuous output", func(t *testing.T) {
		host := NewEmulator(5, 3, 20)
		host.Feed([]byte("abcde"))
		snap := host.SnapshotANSI()

		replay := NewEmulator(5, 3, 20)
		replay.Feed(snap)

		host.Feed([]byte("f"))
		replay.Feed([]byte("f"))

		if got, want := replay.CaptureText(0, true), host.CaptureText(0, true); got != want || want != "abcde\nf" {
			t.Fatalf("replay=%q host=%q, want both %q", got, want, "abcde\nf")
		}
	})

	t.Run("autowrap enabled without delayed wrap at last col matches continuous output", func(t *testing.T) {
		host := NewEmulator(5, 3, 20)
		host.Feed([]byte("abcde\x1b[1;5H"))
		snap := host.SnapshotANSI()

		replay := NewEmulator(5, 3, 20)
		replay.Feed(snap)

		host.Feed([]byte("f"))
		replay.Feed([]byte("f"))

		if got, want := replay.CaptureText(0, true), host.CaptureText(0, true); got != want || want != "abcdf" {
			t.Fatalf("replay=%q host=%q, want both %q", got, want, "abcdf")
		}
	})
}

func TestEmulatorResizeRoundTripPreservesScrollbackContent(t *testing.T) {
	em := NewEmulator(12, 2, 50)
	em.Feed([]byte("long-history\r\nrow-1\r\nrow-2"))

	// Narrow width while growing rows pulls scrollback; widening back must keep full line intact.
	em.Resize(5, 3)
	em.Resize(12, 3)
	if got, want := em.CaptureText(0, true), "long-history\nrow-1\nrow-2"; got != want {
		t.Fatalf("after 12x2 -> 5x3 -> 12x3: got %q, want %q", got, want)
	}

	// Repeat shrink+grow cycle back to original 12x2 height.
	em.Resize(5, 2)
	em.Resize(12, 2)
	if got, want := em.CaptureText(0, true), "long-history\nrow-1\nrow-2"; got != want {
		t.Fatalf("after 12x3 -> 5x2 -> 12x2: got %q, want %q", got, want)
	}
}

func TestEmulatorDCHAndECHClampHugeCountsWithoutPanic(t *testing.T) {
	em := NewEmulator(10, 2, 20)
	em.Feed([]byte("abcdefghij\x1b[1;3H\x1b[9223372036854775807P"))
	if got := em.CaptureText(0, false); got != "ab" {
		t.Fatalf("after huge DCH at col 3: got %q, want %q", got, "ab")
	}

	em.Feed([]byte("\x1b[2J\x1b[Habcdefghij\x1b[1;4H\x1b[9223372036854775807X"))
	if got := em.CaptureText(0, false); got != "abc" {
		t.Fatalf("after huge ECH at col 4: got %q, want %q", got, "abc")
	}

	// Huge cursor movement and scroll counts must also clamp safely.
	em.Feed([]byte("\x1b[9223372036854775807C\x1b[9223372036854775807B\x1b[9223372036854775807S"))
}

func TestEmulatorResizeWindowFollowsCursorAndPreservesStyledRows(t *testing.T) {
	t.Run("cursor on top row stays on row0 when shrinking height", func(t *testing.T) {
		em := NewEmulator(12, 5, 20)
		em.Feed([]byte("row0\r\nrow1\r\nrow2\r\nrow3\r\nrow4\x1b[1;1H"))
		em.Resize(12, 4)
		em.Feed([]byte("X"))
		if got, want := em.CaptureText(0, false), "Xow0\nrow1\nrow2\nrow3"; got != want {
			t.Fatalf("got %q, want %q", got, want)
		}
	})

	t.Run("cursor on bottom row stays pinned to bottom when shrinking height", func(t *testing.T) {
		em := NewEmulator(12, 5, 20)
		em.Feed([]byte("row0\r\nrow1\r\nrow2\r\nrow3\r\nrow4"))
		em.Resize(12, 4)
		if got, want := em.CaptureText(0, false), "row1\nrow2\nrow3\nrow4"; got != want {
			t.Fatalf("visible = %q, want %q", got, want)
		}
		if em.Mode().CursorY != 3 {
			t.Fatalf("cursorY = %d, want 3", em.Mode().CursorY)
		}
	})

	t.Run("explicit space before wide char survives reflow while synthetic wrap pad is stripped", func(t *testing.T) {
		withSpace := NewEmulator(5, 3, 20)
		withSpace.Feed([]byte("abcd 你"))
		withSpace.Resize(10, 3)
		if got, want := withSpace.CaptureText(0, true), "abcd 你"; got != want {
			t.Fatalf("explicit space lost: got %q, want %q", got, want)
		}

		noSpace := NewEmulator(5, 3, 20)
		noSpace.Feed([]byte("abcd你"))
		noSpace.Resize(10, 3)
		if got, want := noSpace.CaptureText(0, true), "abcd你"; got != want {
			t.Fatalf("synthetic wrap pad kept: got %q, want %q", got, want)
		}
	})

	t.Run("styled blank row below cursor survives height growth", func(t *testing.T) {
		em := NewEmulator(6, 4, 20)
		em.Feed([]byte("\x1b[3;1H\x1b[41m      \x1b[0m\x1b[1;1H"))
		em.Resize(6, 5)
		for x := 0; x < 6; x++ {
			if got := em.normal.grid[2][x].bg; got != makeANSIColor(41) {
				t.Fatalf("row 2 col %d bg = %#x, want ANSI 41 (%#x)", x, got, makeANSIColor(41))
			}
		}
		if !strings.Contains(string(em.SnapshotANSI()), "41m") {
			t.Fatalf("SnapshotANSI lost styled blank row background")
		}
	})
}

func TestEmulatorDCHAndECHCleanWideCharBoundaries(t *testing.T) {
	replayText := func(em *Emulator) string {
		r := NewEmulator(uint16(em.cur.cols), uint16(em.cur.rows), 20)
		r.Feed(em.SnapshotANSI())
		return r.CaptureText(0, false)
	}

	t.Run("DCH on wide char lead replaces orphaned trail with space", func(t *testing.T) {
		em := NewEmulator(10, 2, 20)
		em.Feed([]byte("你ab\x1b[1;1H\x1b[1P"))
		if got, want := em.CaptureText(0, false), " ab"; got != want {
			t.Fatalf("host = %q, want %q", got, want)
		}
		if got, want := replayText(em), " ab"; got != want {
			t.Fatalf("replay = %q, want %q", got, want)
		}
	})

	t.Run("DCH on wide char trail clears lead and shifts remaining", func(t *testing.T) {
		em := NewEmulator(10, 2, 20)
		em.Feed([]byte("你ab\x1b[1;2H\x1b[1P"))
		if got, want := em.CaptureText(0, false), " ab"; got != want {
			t.Fatalf("host = %q, want %q", got, want)
		}
		if got, want := replayText(em), " ab"; got != want {
			t.Fatalf("replay = %q, want %q", got, want)
		}
	})

	t.Run("ECH on wide char trail clears both halves", func(t *testing.T) {
		em := NewEmulator(10, 2, 20)
		em.Feed([]byte("你ab\x1b[1;2H\x1b[1X"))
		if got, want := em.CaptureText(0, false), "  ab"; got != want {
			t.Fatalf("host = %q, want %q", got, want)
		}
		if got, want := replayText(em), "  ab"; got != want {
			t.Fatalf("replay = %q, want %q", got, want)
		}
	})

	t.Run("ECH on wide char lead clears both halves", func(t *testing.T) {
		em := NewEmulator(10, 2, 20)
		em.Feed([]byte("你ab\x1b[1;1H\x1b[1X"))
		if got, want := em.CaptureText(0, false), "  ab"; got != want {
			t.Fatalf("host = %q, want %q", got, want)
		}
		if got, want := replayText(em), "  ab"; got != want {
			t.Fatalf("replay = %q, want %q", got, want)
		}
	})
}

func TestExitOnlySubscriptionOmitsTerminalOutput(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	h := NewHost(Config{HostID: "exit-events", LogsDir: t.TempDir()})
	defer h.Shutdown(ctx)
	ref, err := h.Create(ctx, sessionbackend.CreateSpec{Exe: "/bin/sh", Args: []string{"-c", "read message; printf '%s' \"$message\"; exit 7"}})
	if err != nil {
		t.Fatal(err)
	}
	target := sessionbackend.Target{SessionID: ref.SessionID, PaneID: ref.PaneID}
	watch, err := h.Attach(ctx, target, sessionbackend.AttachOpts{ExitOnly: true})
	if err != nil {
		t.Fatal(err)
	}
	defer watch.Close()
	state, err := h.Observe(ctx, ref.SessionID)
	if err != nil || state.Attached != 0 {
		t.Fatalf("exit observer counted as attached: %+v %v", state, err)
	}
	if _, err := h.Submit(ctx, target, sessionbackend.SubmitReq{Payload: "output", SubmitEnter: true}); err != nil {
		t.Fatal(err)
	}
	select {
	case event := <-watch.Events():
		if event.Kind != sessionbackend.EventExited || event.ExitCode == nil || *event.ExitCode != 7 {
			t.Fatalf("exit event: %+v", event)
		}
	case <-ctx.Done():
		t.Fatal(ctx.Err())
	}
}

func TestCaptureIncludeStylesPreservesDimPromptSuggestion(t *testing.T) {
	em := NewEmulator(80, 6, 20)
	em.Feed([]byte("────────────────────────────────\r\n\x1b[39m❯\u00a0\x1b[2m继续干活，别停\x1b[22m\r\n────────────────────────────────\r\n"))

	plain := em.CaptureText(10, false)
	if strings.Contains(plain, "\x1b[") {
		t.Fatalf("CaptureText leaked ANSI escapes: %q", plain)
	}
	styled := em.CaptureStyledText(10, false)
	if !strings.Contains(styled, "\x1b[0;2m继续干活，别停\x1b[0m") {
		t.Fatalf("CaptureStyledText missing dim SGR sequence: %q", styled)
	}

	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	h := NewHost(Config{HostID: "styled-capture", LogsDir: t.TempDir()})
	defer h.Shutdown(ctx)
	ref, err := h.Create(ctx, sessionbackend.CreateSpec{
		Exe:  "/bin/sh",
		Args: []string{"-c", "printf '────────\\r\\n\\033[39m❯ \\033[2mcontinue work\\033[22m\\r\\n────────\\r\\n'; sleep 5"},
	})
	if err != nil {
		t.Fatal(err)
	}
	target := sessionbackend.Target{SessionID: ref.SessionID, PaneID: ref.PaneID}
	deadline := time.Now().Add(3 * time.Second)
	for time.Now().Before(deadline) {
		capStyled, err := h.Capture(ctx, target, sessionbackend.CaptureOpts{Lines: 10, IncludeStyles: true})
		if err == nil && strings.Contains(capStyled.Text, "\x1b[0;2mcontinue work\x1b[0m") {
			capPlain, err := h.Capture(ctx, target, sessionbackend.CaptureOpts{Lines: 10, IncludeStyles: false})
			if err != nil {
				t.Fatal(err)
			}
			if strings.Contains(capPlain.Text, "\x1b[") {
				t.Fatalf("IncludeStyles=false leaked ANSI: %q", capPlain.Text)
			}
			return
		}
		time.Sleep(30 * time.Millisecond)
	}
	got, _ := h.Capture(ctx, target, sessionbackend.CaptureOpts{Lines: 10, IncludeStyles: true})
	t.Fatalf("expected styled dim capture, got %q", got.Text)
}

func TestHostRejectsAdHocCreateAfterPointerSwitch(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()

	coord, err := OpenCoordDB(filepath.Join(t.TempDir(), "session-host.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer coord.Close()

	h := NewHost(Config{HostID: "h-old", LogsDir: t.TempDir(), Coord: coord})
	defer h.Shutdown(ctx)

	if err := coord.RegisterHost(HostRecord{HostID: "h-old", State: HostStateReady}); err != nil {
		t.Fatal(err)
	}
	if err := coord.RegisterHost(HostRecord{HostID: "h-new", State: HostStateReady}); err != nil {
		t.Fatal(err)
	}
	if _, err := coord.SwitchHost("h-old", "", 0, 2); err != nil {
		t.Fatal(err)
	}
	if _, err := coord.SwitchHost("h-new", "h-old", 1, 2); err != nil {
		t.Fatal(err)
	}

	if _, err := h.Create(ctx, sessionbackend.CreateSpec{Exe: "/bin/sh", Args: []string{"-c", "sleep 5"}}); !errors.Is(err, sessionbackend.ErrStaleGeneration) {
		t.Fatalf("demoted host accepted ad-hoc Create: err=%v, want ErrStaleGeneration", err)
	}
}

func TestVTCellLayoutAndScrollbackRing(t *testing.T) {
	if DefaultScrollback != 2000 {
		t.Fatalf("DefaultScrollback = %d, want 2000", DefaultScrollback)
	}
	if got := unsafe.Sizeof(vtCell{}); got != 16 {
		t.Fatalf("sizeof(vtCell) = %d, want 16", got)
	}
	typ := reflect.TypeOf(vtCell{})
	for i := 0; i < typ.NumField(); i++ {
		kind := typ.Field(i).Type.Kind()
		if kind == reflect.Pointer || kind == reflect.String || kind == reflect.Slice || kind == reflect.Interface || kind == reflect.Map {
			t.Fatalf("vtCell field %s has pointer-containing kind %s", typ.Field(i).Name, kind)
		}
	}

	// Verify scrollback ring bounds capacity and preserves chronological order across wraparound.
	em := NewEmulator(20, 2, 5)
	for i := 0; i < 20; i++ {
		em.Feed([]byte(fmt.Sprintf("line-%02d\r\n", i)))
	}
	if got := em.ScrollbackLen(); got != 5 {
		t.Fatalf("ScrollbackLen = %d, want 5", got)
	}
	if cap(em.normal.scrollback.rows) > 5 {
		t.Fatalf("scrollback backing cap = %d, want <= 5", cap(em.normal.scrollback.rows))
	}
	txt := em.CaptureText(20, true)
	if strings.Contains(txt, "line-00") || !strings.Contains(txt, "line-14") || !strings.Contains(txt, "line-19") {
		t.Fatalf("unexpected wrapped scrollback text:\n%s", txt)
	}

	// Snapshot round-trip preserves scrolled ring lines and TrueColor SGR.
	em.Feed([]byte("\x1b[38;2;12;34;56;48;2;78;90;123mRGB\x1b[0m"))
	snap := em.SnapshotANSI()
	replayed := NewEmulator(20, 2, 5)
	replayed.Feed(snap)
	if !strings.Contains(string(snap), "38;2;12;34;56;48;2;78;90;123mRGB") {
		t.Fatalf("snapshot missing RGB SGR: %q", snap)
	}
	if !strings.Contains(replayed.CaptureText(20, true), "RGB") {
		t.Fatalf("replayed snapshot missing RGB text")
	}
}

func TestReplayRingClearsEvictedSlotsAndIdleShrinksBuffers(t *testing.T) {
	var ring replayRing
	for i := uint64(1); i <= 40; i++ {
		ring.append(i, make([]byte, 1024), 4096)
	}
	if ring.bytes > 4096 {
		t.Fatalf("replayRing bytes = %d, want <= 4096", ring.bytes)
	}
	if ring.len() != 4 {
		t.Fatalf("replayRing len = %d, want 4", ring.len())
	}
	if ring.at(0).seq != 37 || ring.at(3).seq != 40 {
		t.Fatalf("replayRing seq range = [%d..%d], want [37..40]", ring.at(0).seq, ring.at(3).seq)
	}
	// Every unused slot in the ring backing slice must be cleared (data == nil).
	used := make(map[int]bool, ring.count)
	for i := 0; i < ring.count; i++ {
		used[(ring.head+i)%len(ring.chunks)] = true
	}
	for i, c := range ring.chunks {
		if !used[i] && c.data != nil {
			t.Fatalf("evicted replay slot %d still retains data pointer", i)
		}
	}

	// Idle buffer shrinking on detached pane after 10 minutes.
	base := time.Now().Add(-20 * time.Minute)
	pane := &managedPane{
		id:             "pane-idle",
		paneGen:        1,
		vt:             NewEmulator(40, 4, DefaultScrollback),
		maxReplay:      defaultReplayBytes,
		subs:           make(map[*paneSub]struct{}),
		lastInputAt:    base,
		lastOutputAt:   base,
		lastDetachedAt: base,
	}
	for i := 0; i < 900; i++ {
		chunk := []byte(fmt.Sprintf("line-%04d %s\r\n", i, strings.Repeat("x", 200)))
		pane.handleOutput(chunk)
	}
	// Rewind timestamps to simulate 11 minutes of inactivity.
	pane.mu.Lock()
	pane.lastOutputAt = time.Now().Add(-11 * time.Minute)
	pane.lastInputAt = pane.lastOutputAt
	pane.lastDetachedAt = pane.lastOutputAt
	pane.mu.Unlock()

	// Attached viewer prevents shrinking.
	viewer := pane.attach(sessionbackend.AttachOpts{ClientID: "viewer-1"})
	if pane.shrinkIdleBuffers(time.Now(), idleShrinkAfter, idleReplayBytes, idleScrollbackLines) {
		t.Fatal("shrinkIdleBuffers shrunk a pane with an active viewer")
	}
	_ = viewer.Close()

	// Just detached (< 10m ago) must not shrink yet.
	if pane.shrinkIdleBuffers(time.Now(), idleShrinkAfter, idleReplayBytes, idleScrollbackLines) {
		t.Fatal("shrinkIdleBuffers shrunk immediately after detach")
	}

	// 10+ minutes after detach with no activity: shrinks replay to <= 64 KiB and scrollback to <= 500 lines.
	if !pane.shrinkIdleBuffers(time.Now().Add(idleShrinkAfter+time.Second), idleShrinkAfter, idleReplayBytes, idleScrollbackLines) {
		t.Fatal("expected shrinkIdleBuffers to shrink idle detached pane")
	}
	pane.mu.Lock()
	gotReplayBytes := pane.replay.bytes
	gotScrollback := pane.vt.ScrollbackLen()
	pane.mu.Unlock()
	if gotReplayBytes > idleReplayBytes {
		t.Fatalf("after idle shrink, replay bytes = %d, want <= %d", gotReplayBytes, idleReplayBytes)
	}
	if gotScrollback > idleScrollbackLines {
		t.Fatalf("after idle shrink, scrollback lines = %d, want <= %d", gotScrollback, idleScrollbackLines)
	}
	// Repeat sweep is a no-op until new output arrives.
	if pane.shrinkIdleBuffers(time.Now().Add(2*idleShrinkAfter), idleShrinkAfter, idleReplayBytes, idleScrollbackLines) {
		t.Fatal("expected second shrinkIdleBuffers sweep to be a no-op")
	}
}

func TestRetireIfIdleHandlesAlreadyRetiringAndRetiredDrainingHosts(t *testing.T) {
	coord, err := OpenCoordDB(filepath.Join(t.TempDir(), "session-host.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer coord.Close()

	hOld := NewHost(Config{HostID: "h-old", LogsDir: t.TempDir(), Coord: coord})
	if err := coord.RegisterHost(HostRecord{HostID: "h-old", State: HostStateReady}); err != nil {
		t.Fatal(err)
	}
	if err := coord.RegisterHost(HostRecord{HostID: "h-new", State: HostStateReady}); err != nil {
		t.Fatal(err)
	}
	if _, err := coord.SwitchHost("h-old", "", 0, 2); err != nil {
		t.Fatal(err)
	}

	// Active host must not retire.
	if retiring, err := hOld.RetireIfIdle(); err != nil || retiring {
		t.Fatalf("active host RetireIfIdle = (%v, %v), want (false, nil)", retiring, err)
	}

	// Switch pointer to h-new -> h-old becomes draining.
	if _, err := coord.SwitchHost("h-new", "h-old", 1, 2); err != nil {
		t.Fatal(err)
	}
	// First RetireIfIdle marks retiring and returns true.
	if retiring, err := hOld.RetireIfIdle(); err != nil || !retiring {
		t.Fatalf("draining host first RetireIfIdle = (%v, %v), want (true, nil)", retiring, err)
	}
	// Subsequent RetireIfIdle (e.g. main loop polling after IPC retire-idle) must still return true.
	if retiring, err := hOld.RetireIfIdle(); err != nil || !retiring {
		t.Fatalf("already-retiring host RetireIfIdle = (%v, %v), want (true, nil)", retiring, err)
	}

	// Even if a fresh Host object observes state=retiring or state=retired in coord DB, it must retire cleanly.
	hMirror := NewHost(Config{HostID: "h-old", LogsDir: t.TempDir(), Coord: coord})
	if retiring, err := hMirror.RetireIfIdle(); err != nil || !retiring {
		t.Fatalf("DB-retiring host RetireIfIdle = (%v, %v), want (true, nil)", retiring, err)
	}
	if err := coord.MarkRetired("h-old"); err != nil {
		t.Fatal(err)
	}
	hRetired := NewHost(Config{HostID: "h-old", LogsDir: t.TempDir(), Coord: coord})
	if retiring, err := hRetired.RetireIfIdle(); err != nil || !retiring {
		t.Fatalf("DB-retired idle host RetireIfIdle = (%v, %v), want (true, nil)", retiring, err)
	}
}
