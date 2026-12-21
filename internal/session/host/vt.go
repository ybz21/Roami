package sessionhost

import (
	"github.com/ybz21/Roami/internal/session/backend"
)

const DefaultScrollback = 2000

// Emulator is a server-side VT100/xterm terminal state machine that tracks normal/alt screens,
// scrollback, SGR dim/gray attributes, DEC private modes, OSC 7 cwd, and answers DA/DSR queries.
type Emulator struct {
	normal *vtScreen
	alt    *vtScreen
	cur    *vtScreen

	altOn          bool
	autoWrap       bool
	mouseOn        bool
	mouseSGR       bool
	decckm         bool
	bracketedPaste bool
	syncOutput     bool
	cwd            string

	// Current pen style.
	penFlags vtCellFlags
	fg       vtColor
	bg       vtColor

	// Incremental parser state (handles UTF-8 and escape sequences split across reads).
	state   vtParseState
	utf8Buf []byte
	csiBuf  []byte
	oscBuf  []byte
}

func NewEmulator(cols, rows uint16, maxScrollback int) *Emulator {
	if cols == 0 {
		cols = 100
	}
	if rows == 0 {
		rows = 30
	}
	if maxScrollback <= 0 {
		maxScrollback = DefaultScrollback
	}
	norm := newVTScreen(int(cols), int(rows), maxScrollback)
	alt := newVTScreen(int(cols), int(rows), 0)
	return &Emulator{
		normal:   norm,
		alt:      alt,
		cur:      norm,
		autoWrap: true,
	}
}

func (e *Emulator) Mode() sessionbackend.TerminalMode {
	return sessionbackend.TerminalMode{
		AltScreen:      e.altOn,
		MouseOn:        e.mouseOn,
		MouseSGR:       e.mouseSGR,
		DECCKM:         e.decckm,
		BracketedPaste: e.bracketedPaste,
		CursorX:        e.cur.cx,
		CursorY:        e.cur.cy,
		Cols:           uint16(e.cur.cols),
		Rows:           uint16(e.cur.rows),
	}
}

func (e *Emulator) Cwd() string { return e.cwd }

func (e *Emulator) Resize(cols, rows uint16) {
	if cols < 1 || rows < 1 {
		return
	}
	e.normal.resize(int(cols), int(rows), true)
	e.alt.resize(int(cols), int(rows), false)
	if !e.autoWrap {
		e.normal.pendingWrap = false
		e.alt.pendingWrap = false
	}
}

func (e *Emulator) ScrollbackLen() int {
	return e.normal.scrollback.len()
}

// ShrinkScrollback trims retained normal-screen scrollback to at most maxLines
// and compacts the backing slice without lowering the emulator's maxScroll cap.
func (e *Emulator) ShrinkScrollback(maxLines int) {
	e.normal.scrollback.shrink(maxLines)
}

func (e *Emulator) reset() {
	cols, rows, maxScroll := e.normal.cols, e.normal.rows, e.normal.maxScroll
	e.normal = newVTScreen(cols, rows, maxScroll)
	e.alt = newVTScreen(cols, rows, 0)
	e.cur = e.normal
	e.altOn, e.autoWrap, e.mouseOn, e.mouseSGR, e.decckm, e.bracketedPaste, e.syncOutput = false, true, false, false, false, false, false
	e.penFlags, e.fg, e.bg = 0, vtColorDefault, vtColorDefault
}

func (e *Emulator) lineFeed() {
	if e.cur.cy == e.cur.scrollBot {
		e.cur.scrollUp(1, !e.altOn)
		return
	}
	if e.cur.cy < e.cur.rows-1 {
		e.cur.cy++
	}
}

func (e *Emulator) putRune(r rune) {
	w := runeCellWidth(r)
	if w == 0 {
		return
	}
	if e.cur.pendingWrap {
		if e.autoWrap {
			if e.cur.cy >= 0 && e.cur.cy < len(e.cur.gridWrapped) {
				e.cur.gridWrapped[e.cur.cy] = true
			}
			e.cur.cx = 0
			e.lineFeed()
		}
		e.cur.pendingWrap = false
	}
	if e.cur.cx+w > e.cur.cols {
		if e.autoWrap && w <= e.cur.cols {
			if e.cur.cy >= 0 && e.cur.cy < len(e.cur.grid) {
				clearWideBoundary(e.cur.grid[e.cur.cy], e.cur.cx, e.cur.cols)
				for p := e.cur.cx; p < e.cur.cols; p++ {
					e.cur.grid[e.cur.cy][p] = vtCell{ch: ' ', width: 1, flags: vtFlagWrapPad}
				}
			}
			if e.cur.cy >= 0 && e.cur.cy < len(e.cur.gridWrapped) {
				e.cur.gridWrapped[e.cur.cy] = true
			}
			e.cur.cx = 0
			e.lineFeed()
		} else {
			e.cur.cx = max(0, e.cur.cols-w)
		}
	}
	if e.cur.cy >= 0 && e.cur.cy < e.cur.rows && e.cur.cx >= 0 && e.cur.cx < e.cur.cols {
		clearWideBoundary(e.cur.grid[e.cur.cy], e.cur.cx, min(e.cur.cols, e.cur.cx+w))
		e.cur.grid[e.cur.cy][e.cur.cx] = vtCell{
			ch: r, width: uint8(w), flags: e.penFlags, fg: e.fg, bg: e.bg,
		}
		if w == 2 && e.cur.cx+1 < e.cur.cols {
			e.cur.grid[e.cur.cy][e.cur.cx+1] = vtCell{ch: 0, width: 0, flags: e.penFlags, fg: e.fg, bg: e.bg}
		}
	}
	if e.cur.cx+w >= e.cur.cols {
		e.cur.cx = e.cur.cols - 1
		e.cur.pendingWrap = true
	} else {
		e.cur.cx += w
	}
}

// LastRealCol returns the last column on row containing a non-dim, non-gray, non-space rune,
// matching internal/terminal/pty's Claude Code suggestion-guard semantics for move-cursor.
func (e *Emulator) LastRealCol(row int) int {
	if row < 0 || row >= e.cur.rows {
		return -1
	}
	last := -1
	line := e.cur.grid[row]
	for col := 0; col < len(line); col++ {
		c := line[col]
		if c.width == 0 || c.ch == 0 || c.ch == ' ' || c.flags&(vtFlagDim|vtFlagGray) != 0 {
			continue
		}
		last = col + int(c.width) - 1
	}
	return last
}

func clampInt(v, lo, hi int) int {
	if v < lo {
		return lo
	}
	if v > hi {
		return hi
	}
	return v
}

func runeCellWidth(r rune) int {
	switch {
	case r == 0:
		return 0
	case r < 0x300:
		return 1
	case r >= 0x300 && r <= 0x36f, r >= 0x200b && r <= 0x200f:
		return 0
	case r >= 0x1100 && r <= 0x115f, r >= 0x2e80 && r <= 0xa4cf, r >= 0xac00 && r <= 0xd7a3,
		r >= 0xf900 && r <= 0xfaff, r >= 0xfe30 && r <= 0xfe4f, r >= 0xff00 && r <= 0xff60,
		r >= 0xffe0 && r <= 0xffe6, r >= 0x1f300 && r <= 0x1f64f, r >= 0x1f900 && r <= 0x1f9ff,
		r >= 0x20000 && r <= 0x3fffd:
		return 2
	}
	return 1
}
