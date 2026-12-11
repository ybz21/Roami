package agentstartup

import (
	"errors"
	"io"
	"sync"
	"time"

	"github.com/ybz21/Roami/internal/terminal"
)

const (
	// Reset terminal modes left behind when a hung TUI/child is force-terminated.
	terminalModeResetSeq = "\x1b[?1049l\x1b[?25h\x1b[?2004l\x1b[?1000l\x1b[?1002l\x1b[?1003l\x1b[?1006l\x1b[?1l\x1b[<u\x1b[>4m\x1b[0m"

	cookedIntrResetGap       = 4 * time.Second
	cookedIntrMinSpan        = 500 * time.Millisecond
	cookedIntrThreshold      = 3
	cookedIntrBurstThreshold = 5
)

var errRelayInputStopped = errors.New("relay input stopped")

type relaySuspendResult int

const (
	relaySuspendUnhandled relaySuspendResult = iota
	relaySuspendResumed
	relaySuspendCanceled
)

// relayInputEscape guards a nested PTY relay against a hung child that restored
// cooked mode and ignores SIGINT or cannot receive tty-generated SIGTSTP because
// its nested PTY session is an orphaned process group.
type relayInputEscape struct {
	dst        io.Writer
	inspect    func() (terminal.LineDisciplineState, bool)
	now        func() time.Time
	canSuspend func() bool
	onSuspend  func() relaySuspendResult
	onForce    func()

	resetGap       time.Duration
	minSpan        time.Duration
	threshold      int
	burstThreshold int

	mu          sync.Mutex
	intrCount   int
	firstIntrAt time.Time
	lastIntrAt  time.Time
	forced      bool
}

func newRelayInputEscape(dst io.Writer, term terminal.Terminal, canSuspend func() bool, onSuspend func() relaySuspendResult, onForce func()) *relayInputEscape {
	inspect := func() (terminal.LineDisciplineState, bool) {
		if inspector, ok := term.(terminal.LineDisciplineInspector); ok {
			return inspector.LineDiscipline()
		}
		return terminal.LineDisciplineState{}, false
	}
	return &relayInputEscape{
		dst:            dst,
		inspect:        inspect,
		now:            time.Now,
		canSuspend:     canSuspend,
		onSuspend:      onSuspend,
		onForce:        onForce,
		resetGap:       cookedIntrResetGap,
		minSpan:        cookedIntrMinSpan,
		threshold:      cookedIntrThreshold,
		burstThreshold: cookedIntrBurstThreshold,
	}
}

func (r *relayInputEscape) Write(data []byte) (int, error) {
	if len(data) == 0 {
		return 0, nil
	}
	state, ok := r.inspect()
	if !ok || !state.Signals {
		r.resetIntr()
		return r.dst.Write(data)
	}
	if !state.Canonical {
		r.resetIntr()
	}

	start := 0
	for i, b := range data {
		if state.SuspChar != 0 && b == state.SuspChar && r.canSuspend != nil && r.canSuspend() && r.onSuspend != nil {
			if i > start {
				if _, err := r.dst.Write(data[start:i]); err != nil {
					return i, err
				}
			}
			switch r.onSuspend() {
			case relaySuspendCanceled:
				r.resetIntr()
				return i, errRelayInputStopped
			case relaySuspendResumed:
				r.resetIntr()
				start = i + 1
				continue
			default:
				start = i
				continue
			}
		}
		if state.Canonical && state.IntrChar != 0 && b == state.IntrChar {
			if _, err := r.dst.Write(data[start : i+1]); err != nil {
				return i, err
			}
			start = i + 1
			if r.recordCookedIntr() {
				if r.onForce != nil {
					r.onForce()
				}
				return len(data), nil
			}
			continue
		}
		if state.Canonical && b >= 0x20 && b != 0x7f {
			r.resetIntr()
		}
	}
	if start < len(data) {
		if _, err := r.dst.Write(data[start:]); err != nil {
			return start, err
		}
	}
	return len(data), nil
}

func (r *relayInputEscape) resetIntr() {
	r.mu.Lock()
	r.intrCount = 0
	r.firstIntrAt = time.Time{}
	r.lastIntrAt = time.Time{}
	r.mu.Unlock()
}

func (r *relayInputEscape) recordCookedIntr() bool {
	now := r.now()
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.forced {
		return false
	}
	resetGap := r.resetGap
	if resetGap <= 0 {
		resetGap = cookedIntrResetGap
	}
	minSpan := r.minSpan
	if minSpan <= 0 {
		minSpan = cookedIntrMinSpan
	}
	threshold := r.threshold
	if threshold <= 0 {
		threshold = cookedIntrThreshold
	}
	burst := r.burstThreshold
	if burst <= 0 {
		burst = cookedIntrBurstThreshold
	}
	if r.intrCount == 0 || now.Sub(r.lastIntrAt) > resetGap {
		r.intrCount = 1
		r.firstIntrAt = now
		r.lastIntrAt = now
		return false
	}
	r.intrCount++
	r.lastIntrAt = now
	if (r.intrCount >= threshold && now.Sub(r.firstIntrAt) >= minSpan) || r.intrCount >= burst {
		r.forced = true
		return true
	}
	return false
}
