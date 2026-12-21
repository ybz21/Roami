package sessionhost

import (
	"bytes"
	"context"
	"io"
	"strings"
	"sync"
	"testing"
	"time"

	sessionbackend "github.com/ybz21/Roami/internal/session/backend"
	"github.com/ybz21/Roami/internal/terminal"
)

type fakeTUITerm struct {
	mu           sync.Mutex
	outR         *io.PipeReader
	outW         *io.PipeWriter
	doneCh       chan struct{}
	enterCount   int
	acceptOnTurn int // 1 = accept 1st Enter, 2 = swallow 1st Enter and accept 2nd
	showPerm     bool
}

func newFakeTUITerm(acceptOnTurn int, showPerm bool) *fakeTUITerm {
	r, w := io.Pipe()
	return &fakeTUITerm{
		outR:         r,
		outW:         w,
		doneCh:       make(chan struct{}),
		acceptOnTurn: acceptOnTurn,
		showPerm:     showPerm,
	}
}

func (f *fakeTUITerm) emit(s string) {
	_, _ = f.outW.Write([]byte(s))
}

func (f *fakeTUITerm) Read(p []byte) (int, error) { return f.outR.Read(p) }

func (f *fakeTUITerm) Write(p []byte) (int, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if bytes.Contains(p, []byte("\x1b[200~")) {
		// Render a mcode/Ink-style collapsed multi-line paste sitting in the input box.
		f.emit("\x1b[2J\x1b[HLong draft · Ctrl+G edit · Enter send\r\n" +
			"────────────────────────────────────────\r\n" +
			"> [paste #1 +3 lines] first line of task\r\n" +
			"second line of task\r\n" +
			"────────────────────────────────────────\r\n")
		return len(p), nil
	}
	if bytes.Equal(p, []byte{'\r'}) {
		f.enterCount++
		if f.enterCount >= f.acceptOnTurn {
			if f.showPerm {
				f.emit("\x1b[2J\x1b[H> first line of task\r\nAllow tool Bash?\r\n  1. Yes\r\n  2. No\r\n")
			} else {
				f.emit("\x1b[2J\x1b[H> [paste #1 +3 lines] first line of task\r\n● Thinking... (esc to interrupt)\r\n────────────────────────────────────────\r\n> \r\n────────────────────────────────────────\r\n")
			}
		}
	}
	return len(p), nil
}

func (f *fakeTUITerm) Close() error {
	select {
	case <-f.doneCh:
	default:
		close(f.doneCh)
	}
	_ = f.outW.Close()
	return f.outR.Close()
}

func (f *fakeTUITerm) PID() int                                       { return 99999 }
func (f *fakeTUITerm) Resize(uint16, uint16) error                    { return nil }
func (f *fakeTUITerm) Terminate(context.Context, time.Duration) error { return f.Close() }
func (f *fakeTUITerm) Wait() (terminal.ExitResult, error) {
	<-f.doneCh
	return terminal.ExitResult{Exited: true}, nil
}

func (f *fakeTUITerm) enters() int {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.enterCount
}

func TestManagedPaneSubmitRetriesSwallowedEnterAndStopsOnceSubmitted(t *testing.T) {
	term := newFakeTUITerm(2, false)
	pane := newManagedPane("s1", "p1", 1, term, "pid-1", t.TempDir(), nil, 80, 24, nil)
	defer term.Close()

	// Enable bracketed paste mode on the server VT.
	term.emit("\x1b[?2004h")
	deadline := time.Now().Add(time.Second)
	for time.Now().Before(deadline) {
		if pane.capture(sessionbackend.CaptureOpts{Lines: 5}).Mode.BracketedPaste {
			break
		}
		time.Sleep(10 * time.Millisecond)
	}

	rec, err := pane.submit(sessionbackend.SubmitReq{
		RequestID:      "req-retry-enter",
		Payload:        "first line of task\nsecond line of task\nthird line",
		BracketedPaste: true,
		SubmitEnter:    true,
	})
	if err != nil || !rec.Accepted || !rec.SubmitVerified {
		t.Fatalf("submit = %+v err=%v", rec, err)
	}
	if got := term.enters(); got != 2 {
		t.Fatalf("expected exactly 2 Enters (1 swallowed + 1 retry), got %d", got)
	}
}

func TestManagedPaneSubmitSendsSingleEnterWhenAcceptedOrPermissionPromptAppears(t *testing.T) {
	for _, tc := range []struct {
		name     string
		showPerm bool
	}{
		{name: "normal_submit", showPerm: false},
		{name: "permission_prompt", showPerm: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			term := newFakeTUITerm(1, tc.showPerm)
			pane := newManagedPane("s1", "p1", 1, term, "pid-1", t.TempDir(), nil, 80, 24, nil)
			defer term.Close()

			term.emit("\x1b[?2004h")
			deadline := time.Now().Add(time.Second)
			for time.Now().Before(deadline) {
				if pane.capture(sessionbackend.CaptureOpts{Lines: 5}).Mode.BracketedPaste {
					break
				}
				time.Sleep(10 * time.Millisecond)
			}

			rec, err := pane.submit(sessionbackend.SubmitReq{
				RequestID:      "req-" + tc.name,
				Payload:        strings.Repeat("first line of task\n", 3),
				BracketedPaste: true,
				SubmitEnter:    true,
			})
			if err != nil || !rec.Accepted || !rec.SubmitVerified {
				t.Fatalf("submit = %+v err=%v", rec, err)
			}
			if got := term.enters(); got != 1 {
				t.Fatalf("expected exactly 1 Enter when 1st Enter succeeded, got %d", got)
			}
		})
	}
}
