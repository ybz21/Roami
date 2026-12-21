package sessionhost

import (
	"context"
	"fmt"
	"io"
	"strings"
	"sync"
	"time"

	"github.com/ybz21/Roami/internal/session/backend"
	"github.com/ybz21/Roami/internal/terminal"
)

const (
	defaultReplayBytes  = 2 << 20          // 2 MiB bounded output history per pane
	idleShrinkAfter     = 10 * time.Minute // shrink buffers after 10m with no viewers & no activity
	idleReplayBytes     = 64 << 10         // 64 KiB replay cap while idle/detached
	idleScrollbackLines = 500              // 500 scrollback lines while idle/detached
	subChannelSize      = 128
)

type outputChunk struct {
	seq  uint64
	data []byte
}

// replayRing is a bounded circular queue of output chunks that clears evicted slots
// immediately so evicted byte slices are never pinned in a resliced backing array.
type replayRing struct {
	chunks []outputChunk
	head   int
	count  int
	bytes  int
}

func (r *replayRing) len() int { return r.count }

func (r *replayRing) at(i int) outputChunk {
	return r.chunks[(r.head+i)%len(r.chunks)]
}

func (r *replayRing) append(seq uint64, data []byte, maxBytes int) {
	if r.count == len(r.chunks) {
		newCap := len(r.chunks) * 2
		if newCap < 16 {
			newCap = 16
		}
		next := make([]outputChunk, newCap)
		for i := 0; i < r.count; i++ {
			next[i] = r.at(i)
		}
		r.chunks = next
		r.head = 0
	}
	idx := (r.head + r.count) % len(r.chunks)
	r.chunks[idx] = outputChunk{seq: seq, data: data}
	r.count++
	r.bytes += len(data)
	r.evict(maxBytes, false)
}

func (r *replayRing) evict(maxBytes int, keepZero bool) {
	minKeep := 1
	if keepZero {
		minKeep = 0
	}
	for r.bytes > maxBytes && r.count > minKeep {
		r.bytes -= len(r.chunks[r.head].data)
		r.chunks[r.head] = outputChunk{}
		r.head = (r.head + 1) % len(r.chunks)
		r.count--
	}
	if r.count == 0 {
		r.chunks = nil
		r.head = 0
		return
	}
	if len(r.chunks) >= 256 && r.count*4 < len(r.chunks) {
		r.compact(len(r.chunks) / 2)
	}
}

func (r *replayRing) compact(capHint int) {
	if r.count == 0 {
		r.chunks = nil
		r.head = 0
		return
	}
	if capHint < r.count {
		capHint = r.count
	}
	next := make([]outputChunk, capHint)
	for i := 0; i < r.count; i++ {
		next[i] = r.at(i)
	}
	r.chunks = next
	r.head = 0
}

func (r *replayRing) shrink(maxBytes int) {
	r.evict(maxBytes, maxBytes <= 0)
	if r.count == 0 {
		return
	}
	if len(r.chunks) > r.count {
		r.compact(r.count)
	}
}

type paneSub struct {
	id       string
	readOnly bool
	exitOnly bool
	ch       chan sessionbackend.StreamEvent
	closed   bool
	desynced bool
	once     sync.Once
	onClose  func()
}

func (s *paneSub) Events() <-chan sessionbackend.StreamEvent { return s.ch }

func (s *paneSub) Close() error {
	s.once.Do(func() {
		if s.onClose != nil {
			s.onClose()
		}
	})
	return nil
}

// managedPane owns one running terminal.Terminal, its VT emulator, replay ring, log writer, and subscribers.
type managedPane struct {
	id         string
	sessionID  string
	paneGen    int64
	term       terminal.Terminal
	processID  string
	initialDir string
	createdAt  time.Time

	mu             sync.Mutex
	vt             *Emulator
	seq            uint64
	replay         replayRing
	maxReplay      int
	subs           map[*paneSub]struct{}
	controller     string
	controlGen     uint64
	lastInputAt    time.Time
	lastOutputAt   time.Time
	lastDetachedAt time.Time
	buffersShrunk  bool

	exited        bool
	outputDrained bool
	exitResult    terminal.ExitResult
	doneCh        chan struct{}

	// Serializes writes/submits so managed paste+Enter is never interleaved with interactive input.
	inputMu      sync.Mutex
	inputVersion uint64
	receipts     map[string]sessionbackend.SubmitReceipt

	outputLog      io.WriteCloser
	terminateGrace time.Duration
	onExit         func()
}

func newManagedPane(sessionID, paneID string, paneGen int64, term terminal.Terminal, processID, initialDir string, outputLog io.WriteCloser, cols, rows uint16, onExit func()) *managedPane {
	now := time.Now()
	p := &managedPane{
		id:             paneID,
		sessionID:      sessionID,
		paneGen:        paneGen,
		term:           term,
		processID:      processID,
		initialDir:     initialDir,
		createdAt:      now,
		vt:             NewEmulator(cols, rows, DefaultScrollback),
		maxReplay:      defaultReplayBytes,
		subs:           make(map[*paneSub]struct{}),
		lastInputAt:    now,
		lastOutputAt:   now,
		lastDetachedAt: now,
		doneCh:         make(chan struct{}),
		receipts:       make(map[string]sessionbackend.SubmitReceipt),
		outputLog:      outputLog,
		onExit:         onExit,
	}
	go p.readLoop()
	go p.waitLoop()
	return p
}

func (p *managedPane) readLoop() {
	buf := make([]byte, 16384)
	for {
		n, err := p.term.Read(buf)
		if n > 0 {
			chunk := make([]byte, n)
			copy(chunk, buf[:n])
			p.handleOutput(chunk)
		}
		if err != nil {
			if err != io.EOF {
				// Record EOF/drain cleanly even on EIO/broken pipe.
			}
			p.handleDrained()
			return
		}
	}
}

func (p *managedPane) waitLoop() {
	res, _ := p.term.Wait()
	p.mu.Lock()
	p.exited = true
	p.exitResult = res
	exitCode := res.ExitCode
	p.seq++
	ev := sessionbackend.StreamEvent{
		Seq:      p.seq,
		PaneID:   p.id,
		PaneGen:  p.paneGen,
		Kind:     sessionbackend.EventExited,
		ExitCode: &exitCode,
		Signal:   res.Signal,
		Drained:  p.outputDrained,
	}
	p.broadcastLocked(ev)
	drained := p.outputDrained
	p.mu.Unlock()
	if drained {
		p.finishClose()
	}
}

func (p *managedPane) handleDrained() {
	p.mu.Lock()
	p.outputDrained = true
	exited := p.exited
	if exited {
		exitCode := p.exitResult.ExitCode
		p.seq++
		p.broadcastLocked(sessionbackend.StreamEvent{
			Seq:      p.seq,
			PaneID:   p.id,
			PaneGen:  p.paneGen,
			Kind:     sessionbackend.EventExited,
			ExitCode: &exitCode,
			Signal:   p.exitResult.Signal,
			Drained:  true,
		})
	}
	p.mu.Unlock()
	if exited {
		p.finishClose()
	}
}

func (p *managedPane) finishClose() {
	p.mu.Lock()
	p.closeLogLocked()
	closedNow := false
	select {
	case <-p.doneCh:
	default:
		close(p.doneCh)
		closedNow = true
	}
	onExit := p.onExit
	p.mu.Unlock()
	if closedNow && onExit != nil {
		onExit()
	}
}

func (p *managedPane) handleOutput(chunk []byte) {
	p.mu.Lock()
	replies, modeChanged := p.vt.Feed(chunk)
	p.lastOutputAt = time.Now()
	p.buffersShrunk = false
	// Clients can send input as soon as they see this output.
	if modeChanged {
		mode := p.vt.Mode()
		p.seq++
		p.broadcastLocked(sessionbackend.StreamEvent{
			Seq:     p.seq,
			PaneID:  p.id,
			PaneGen: p.paneGen,
			Kind:    sessionbackend.EventMode,
			Mode:    &mode,
		})
	}
	p.seq++
	seq := p.seq
	p.appendReplayLocked(seq, chunk)
	if p.outputLog != nil {
		if _, err := p.outputLog.Write(chunk); err != nil {
			p.closeLogLocked()
		}
	}
	p.broadcastLocked(sessionbackend.StreamEvent{
		Seq:     seq,
		PaneID:  p.id,
		PaneGen: p.paneGen,
		Kind:    sessionbackend.EventOutput,
		Data:    chunk,
	})
	p.mu.Unlock()

	// Answer DA/DSR queries directly from the server-side VT (required for ConPTY ESC[6n).
	for _, reply := range replies {
		p.inputMu.Lock()
		_, _ = p.term.Write(reply)
		p.inputMu.Unlock()
	}
}

func (p *managedPane) appendReplayLocked(seq uint64, data []byte) {
	maxReplay := p.maxReplay
	if maxReplay <= 0 {
		maxReplay = defaultReplayBytes
	}
	p.replay.append(seq, data, maxReplay)
}

func (p *managedPane) attachedViewersLocked() int {
	attached := 0
	for sub := range p.subs {
		if !sub.exitOnly {
			attached++
		}
	}
	return attached
}

func (p *managedPane) shrinkIdleBuffers(now time.Time, idleAfter time.Duration, maxReplayBytes, maxScrollback int) bool {
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.buffersShrunk || p.attachedViewersLocked() > 0 {
		return false
	}
	idleSince := p.lastOutputAt
	if p.lastInputAt.After(idleSince) {
		idleSince = p.lastInputAt
	}
	if p.lastDetachedAt.After(idleSince) {
		idleSince = p.lastDetachedAt
	}
	if now.Sub(idleSince) < idleAfter {
		return false
	}
	p.replay.shrink(maxReplayBytes)
	p.vt.ShrinkScrollback(maxScrollback)
	p.buffersShrunk = true
	return true
}

func (p *managedPane) closeLogLocked() {
	if p.outputLog != nil {
		_ = p.outputLog.Close()
		p.outputLog = nil
	}
}

func (p *managedPane) broadcastLocked(ev sessionbackend.StreamEvent) {
	for sub := range p.subs {
		if sub.closed || sub.desynced || sub.exitOnly && ev.Kind != sessionbackend.EventExited {
			continue
		}
		select {
		case sub.ch <- ev:
		default:
			// Slow subscriber: never stall PTY or other subscribers; ask this client to resync.
			sub.desynced = true
			resync := sessionbackend.StreamEvent{
				Seq:     p.seq,
				PaneID:  p.id,
				PaneGen: p.paneGen,
				Kind:    sessionbackend.EventResyncNeeded,
			}
			select {
			case sub.ch <- resync:
			default:
			}
		}
	}
}

func (p *managedPane) broadcastLayout(win sessionbackend.Window) {
	cp := win.Clone()
	p.mu.Lock()
	p.seq++
	p.broadcastLocked(sessionbackend.StreamEvent{
		Seq:     p.seq,
		PaneID:  p.id,
		PaneGen: p.paneGen,
		Kind:    sessionbackend.EventLayoutChanged,
		Window:  &cp,
	})
	p.mu.Unlock()
}

func (p *managedPane) attach(opts sessionbackend.AttachOpts) sessionbackend.PaneStream {
	p.mu.Lock()
	defer p.mu.Unlock()

	sub := &paneSub{
		id:       opts.ClientID,
		readOnly: opts.ReadOnly || opts.ExitOnly,
		exitOnly: opts.ExitOnly,
		ch:       make(chan sessionbackend.StreamEvent, subChannelSize),
	}
	sub.onClose = func() {
		p.detach(sub)
	}

	// Decide incremental replay vs full snapshot at an exact sequence boundary.
	replayed := false
	if !opts.ExitOnly && opts.LastSeq > 0 && opts.LastSeq <= p.seq && p.replay.len() > 0 {
		firstSeq := p.replay.at(0).seq
		if opts.LastSeq+1 >= firstSeq {
			for i := 0; i < p.replay.len(); i++ {
				c := p.replay.at(i)
				if c.seq > opts.LastSeq {
					sub.ch <- sessionbackend.StreamEvent{
						Seq:     c.seq,
						PaneID:  p.id,
						PaneGen: p.paneGen,
						Kind:    sessionbackend.EventOutput,
						Data:    c.data,
					}
				}
			}
			mode := p.vt.Mode()
			sub.ch <- sessionbackend.StreamEvent{
				Seq:     p.seq,
				PaneID:  p.id,
				PaneGen: p.paneGen,
				Kind:    sessionbackend.EventMode,
				Mode:    &mode,
			}
			replayed = true
		}
	}

	if !opts.ExitOnly && !replayed {
		mode := p.vt.Mode()
		sub.ch <- sessionbackend.StreamEvent{
			Seq:        p.seq,
			PaneID:     p.id,
			PaneGen:    p.paneGen,
			Kind:       sessionbackend.EventSnapshot,
			Data:       p.vt.SnapshotANSI(),
			Mode:       &mode,
			ControlGen: p.controlGen,
			Controller: p.controller,
		}
	}
	if p.exited {
		code := p.exitResult.ExitCode
		sub.ch <- sessionbackend.StreamEvent{
			Seq:      p.seq,
			PaneID:   p.id,
			PaneGen:  p.paneGen,
			Kind:     sessionbackend.EventExited,
			ExitCode: &code,
			Signal:   p.exitResult.Signal,
			Drained:  p.outputDrained,
		}
	}
	p.subs[sub] = struct{}{}
	return sub
}

func (p *managedPane) detach(sub *paneSub) {
	p.mu.Lock()
	if !sub.closed {
		sub.closed = true
		delete(p.subs, sub)
		close(sub.ch)
		if !sub.exitOnly && p.attachedViewersLocked() == 0 {
			p.lastDetachedAt = time.Now()
		}
	}
	// Release control automatically when the controlling client disconnects, keeping current size.
	if sub.id != "" && p.controller == sub.id {
		p.controller = ""
		p.seq++
		p.broadcastLocked(sessionbackend.StreamEvent{
			Seq:        p.seq,
			PaneID:     p.id,
			PaneGen:    p.paneGen,
			Kind:       sessionbackend.EventControl,
			ControlGen: p.controlGen,
			Controller: "",
		})
	}
	p.mu.Unlock()
}

func (p *managedPane) claimControl(clientID string) sessionbackend.ControlLease {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.controlGen++
	p.controller = clientID
	p.seq++
	p.broadcastLocked(sessionbackend.StreamEvent{
		Seq:        p.seq,
		PaneID:     p.id,
		PaneGen:    p.paneGen,
		Kind:       sessionbackend.EventControl,
		ControlGen: p.controlGen,
		Controller: p.controller,
	})
	return sessionbackend.ControlLease{
		PaneID:     p.id,
		Controller: p.controller,
		ControlGen: p.controlGen,
	}
}

func (p *managedPane) releaseControl(clientID string, controlGen uint64) error {
	p.mu.Lock()
	defer p.mu.Unlock()
	if controlGen != 0 && controlGen != p.controlGen {
		return sessionbackend.ErrStaleControl
	}
	if clientID != "" && p.controller != "" && p.controller != clientID {
		return sessionbackend.ErrStaleControl
	}
	p.controller = ""
	p.seq++
	p.broadcastLocked(sessionbackend.StreamEvent{
		Seq:        p.seq,
		PaneID:     p.id,
		PaneGen:    p.paneGen,
		Kind:       sessionbackend.EventControl,
		ControlGen: p.controlGen,
		Controller: "",
	})
	return nil
}

func (p *managedPane) checkControlLocked(controlGen uint64) error {
	if controlGen > 0 && controlGen != p.controlGen {
		return sessionbackend.ErrStaleControl
	}
	if p.controller != "" && controlGen == 0 {
		return sessionbackend.ErrStaleControl
	}
	return nil
}

func (p *managedPane) writeInput(controlGen uint64, data []byte) error {
	p.mu.Lock()
	if err := p.checkControlLocked(controlGen); err != nil {
		p.mu.Unlock()
		return err
	}
	p.lastInputAt = time.Now()
	p.mu.Unlock()

	p.inputMu.Lock()
	defer p.inputMu.Unlock()
	p.inputVersion++
	_, err := p.term.Write(data)
	return err
}

func (p *managedPane) submit(req sessionbackend.SubmitReq) (sessionbackend.SubmitReceipt, error) {
	p.inputMu.Lock()
	defer p.inputMu.Unlock()

	if req.RequestID != "" {
		if prev, ok := p.receipts[req.RequestID]; ok {
			prev.Duplicate = true
			return prev, nil
		}
	}
	if req.ExpectedInputVersion != nil && (req.ExpectedInputVersion.PaneGen != p.paneGen || req.ExpectedInputVersion.Sequence != p.inputVersion) {
		return sessionbackend.SubmitReceipt{}, sessionbackend.ErrInputChanged
	}

	payload := []byte(req.Payload)
	p.mu.Lock()
	usedBracketedPaste := req.BracketedPaste && p.vt.Mode().BracketedPaste
	if usedBracketedPaste {
		wrapped := make([]byte, 0, len(payload)+12)
		wrapped = append(wrapped, "\x1b[200~"...)
		wrapped = append(wrapped, payload...)
		wrapped = append(wrapped, "\x1b[201~"...)
		payload = wrapped
	}
	if req.RequireForegroundApplication && !terminal.HasForegroundApplication(p.term.PID(), p.processID) {
		p.mu.Unlock()
		return sessionbackend.SubmitReceipt{}, sessionbackend.ErrForegroundApplicationRequired
	}
	p.lastInputAt = time.Now()
	p.mu.Unlock()
	if len(req.Payload) != 0 || req.SubmitEnter {
		p.inputVersion++
	}
	if len(payload) > 0 {
		if _, err := p.term.Write(payload); err != nil {
			return sessionbackend.SubmitReceipt{}, err
		}
	}
	if req.SubmitEnter {
		if settle := sessionbackend.PasteSettleDelay(req.Payload, usedBracketedPaste); settle > 0 {
			if p.sleepUntilExited(settle) {
				return sessionbackend.SubmitReceipt{}, io.EOF
			}
		}
		if req.RequireForegroundApplication && !terminal.HasForegroundApplication(p.term.PID(), p.processID) {
			return sessionbackend.SubmitReceipt{}, sessionbackend.ErrForegroundApplicationRequired
		}
		var beforeScreen string
		verifyEnter := usedBracketedPaste && len(req.Payload) > 0
		if verifyEnter {
			beforeScreen = p.captureVisibleText(24)
		}
		if _, err := p.term.Write([]byte{'\r'}); err != nil {
			return sessionbackend.SubmitReceipt{}, err
		}
		if verifyEnter {
			p.confirmBracketedSubmitEnter(req, beforeScreen)
		}
	}

	receipt := sessionbackend.SubmitReceipt{
		RequestID:      req.RequestID,
		Accepted:       true,
		SubmitVerified: true,
		At:             time.Now(),
	}
	if req.RequestID != "" {
		p.receipts[req.RequestID] = receipt
	}
	return receipt, nil
}

func (p *managedPane) captureVisibleText(lines int) string {
	p.mu.Lock()
	defer p.mu.Unlock()
	return p.vt.CaptureText(lines, false)
}

func (p *managedPane) isExited() bool {
	p.mu.Lock()
	defer p.mu.Unlock()
	return p.exited
}

func (p *managedPane) sleepUntilExited(d time.Duration) bool {
	if d <= 0 {
		return p.isExited()
	}
	timer := time.NewTimer(d)
	defer timer.Stop()
	select {
	case <-p.doneCh:
		return true
	case <-timer.C:
		return p.isExited()
	}
}

// confirmBracketedSubmitEnter waits briefly after Enter for bracketed-paste TUI apps
// (Claude Code, Codex, MiniMax Code, Ink). Only if the pasted draft is still visibly
// unsubmitted in the input box does it send a follow-up Enter (up to 2 retries).
func (p *managedPane) confirmBracketedSubmitEnter(req sessionbackend.SubmitReq, beforeScreen string) {
	retryWaits := []time.Duration{250 * time.Millisecond, 350 * time.Millisecond}
	prevScreen := beforeScreen
	for _, wait := range retryWaits {
		deadline := time.Now().Add(wait)
		stillPending := false
		for {
			step := 50 * time.Millisecond
			if rem := time.Until(deadline); rem < step {
				step = rem
			}
			if step > 0 && p.sleepUntilExited(step) {
				return
			}
			if req.RequireForegroundApplication && !terminal.HasForegroundApplication(p.term.PID(), p.processID) {
				return
			}
			afterScreen := p.captureVisibleText(24)
			stillPending = sessionbackend.SubmitDraftStillPending(prevScreen, afterScreen, req.Payload)
			if !stillPending {
				return
			}
			if !time.Now().Before(deadline) {
				prevScreen = afterScreen
				break
			}
		}
		if !stillPending {
			return
		}
		if _, err := p.term.Write([]byte{'\r'}); err != nil {
			return
		}
		p.inputVersion++
		p.mu.Lock()
		p.lastInputAt = time.Now()
		p.mu.Unlock()
	}
}

func (p *managedPane) resize(controlGen uint64, cols, rows uint16) error {
	if cols < terminal.MinCols || rows < terminal.MinRows || cols > 1000 || rows > 500 {
		return nil // Guard against tiny/collapsed layouts, matching internal/terminal/pty.
	}
	p.mu.Lock()
	if err := p.checkControlLocked(controlGen); err != nil {
		p.mu.Unlock()
		return err
	}
	cur := p.vt.Mode()
	if cur.Cols == cols && cur.Rows == rows {
		p.mu.Unlock()
		return nil
	}
	if err := p.term.Resize(cols, rows); err != nil {
		p.mu.Unlock()
		return err
	}
	p.vt.Resize(cols, rows)
	next := p.vt.Mode()
	p.seq++
	p.broadcastLocked(sessionbackend.StreamEvent{
		Seq:     p.seq,
		PaneID:  p.id,
		PaneGen: p.paneGen,
		Kind:    sessionbackend.EventResized,
		Mode:    &next,
	})
	p.mu.Unlock()
	return nil
}

// moveCursor translates a clicked cell into horizontal arrow keys using the server VT's cursor,
// DECCKM mode, and dim/gray lastRealCol guard (preventing accidental prompt-suggestion acceptance).
func (p *managedPane) moveCursor(controlGen uint64, col, row int) error {
	if col < 0 || row < 0 {
		return nil
	}
	p.mu.Lock()
	if err := p.checkControlLocked(controlGen); err != nil {
		p.mu.Unlock()
		return err
	}
	mode := p.vt.Mode()
	dx, dy := col-mode.CursorX, row-mode.CursorY
	steps := 0
	if mode.AltScreen {
		if dy == 0 {
			if dx > 0 {
				last := p.vt.LastRealCol(mode.CursorY)
				if mode.CursorX+dx > last+1 {
					dx = last + 1 - mode.CursorX
				}
				if dx > 0 {
					steps = dx
				}
			} else {
				steps = dx
			}
		}
	} else if dy >= -3 && dy <= 3 {
		steps = dy*int(mode.Cols) + dx
	}
	decckm := mode.DECCKM
	if steps != 0 {
		p.lastInputAt = time.Now()
	}
	p.mu.Unlock()

	if steps == 0 {
		return nil
	}
	var seq string
	if steps > 0 {
		if decckm {
			seq = "\x1bOC"
		} else {
			seq = "\x1b[C"
		}
		seq = strings.Repeat(seq, steps)
	} else {
		if decckm {
			seq = "\x1bOD"
		} else {
			seq = "\x1b[D"
		}
		seq = strings.Repeat(seq, -steps)
	}
	p.inputMu.Lock()
	defer p.inputMu.Unlock()
	p.inputVersion++
	_, err := p.term.Write([]byte(seq))
	return err
}

func (p *managedPane) capture(opts sessionbackend.CaptureOpts) sessionbackend.CaptureResult {
	var version *sessionbackend.InputVersion
	if opts.IncludeInputVersion {
		p.inputMu.Lock()
		defer p.inputMu.Unlock()
		version = &sessionbackend.InputVersion{PaneGen: p.paneGen, Sequence: p.inputVersion}
	}
	p.mu.Lock()
	defer p.mu.Unlock()
	lines := opts.Lines
	if lines <= 0 {
		lines = 200
	}
	var text string
	if opts.IncludeStyles {
		text = p.vt.CaptureStyledText(lines, opts.IncludeHistory)
	} else {
		text = p.vt.CaptureText(lines, opts.IncludeHistory)
	}
	return sessionbackend.CaptureResult{
		Text:         text,
		PaneGen:      p.paneGen,
		Mode:         p.vt.Mode(),
		InputVersion: version,
	}
}

func (p *managedPane) cwd() string {
	p.mu.Lock()
	c := p.vt.Cwd()
	p.mu.Unlock()
	if c != "" {
		return c
	}
	return p.initialDir
}

func (p *managedPane) terminate(ctx context.Context) error {
	grace := p.terminateGrace
	if grace <= 0 {
		grace = 2 * time.Second
	}
	if err := p.term.Terminate(ctx, grace); err != nil {
		return err
	}
	_ = p.term.Close()
	p.finishClose()
	return nil
}

func (p *managedPane) status() (alive bool, exit terminal.ExitResult, attached int, lastAct time.Time) {
	p.mu.Lock()
	defer p.mu.Unlock()
	act := p.lastOutputAt
	if p.lastInputAt.After(act) {
		act = p.lastInputAt
	}
	for sub := range p.subs {
		if !sub.exitOnly {
			attached++
		}
	}
	return !p.exited, p.exitResult, attached, act
}

func (p *managedPane) logSummary() string {
	return fmt.Sprintf("pane=%s pid=%d seq=%d", p.id, p.term.PID(), p.seq)
}
