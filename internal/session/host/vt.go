package sessionhost

import (
	"bytes"
	"fmt"
	"net/url"
	"strconv"
	"strings"
	"unicode/utf8"

	"github.com/ybz21/Roami/internal/session/backend"
)

const DefaultScrollback = 5000

type vtCell struct {
	ch      rune
	width   uint8 // 1 normal, 2 wide lead, 0 wide trail
	dim     bool
	gray    bool
	bold    bool
	inv     bool
	wrapPad bool   // synthetic blank left at right margin when a wide char wrapped early
	fg      string // raw SGR fg fragment, empty = default
	bg      string // raw SGR bg fragment, empty = default
}

type vtScreen struct {
	cols, rows    int
	grid          [][]vtCell
	gridWrapped   []bool
	scrollback    [][]vtCell
	scrollWrapped []bool
	maxScroll     int
	cx, cy        int
	savedX        int
	savedY        int
	scrollTop     int
	scrollBot     int
	pendingWrap   bool
}

func newVTScreen(cols, rows, maxScroll int) *vtScreen {
	s := &vtScreen{
		cols:        cols,
		rows:        rows,
		maxScroll:   maxScroll,
		scrollTop:   0,
		scrollBot:   rows - 1,
		gridWrapped: make([]bool, rows),
	}
	s.grid = makeGrid(cols, rows)
	return s
}

func makeRow(cols int) []vtCell {
	row := make([]vtCell, cols)
	for i := range row {
		row[i] = vtCell{ch: ' ', width: 1}
	}
	return row
}

func makeGrid(cols, rows int) [][]vtCell {
	g := make([][]vtCell, rows)
	for y := 0; y < rows; y++ {
		g[y] = makeRow(cols)
	}
	return g
}

func isPlainBlank(c vtCell) bool {
	return c.width == 1 && (c.ch == 0 || c.ch == ' ') && !c.dim && !c.gray && !c.bold && !c.inv && c.fg == "" && c.bg == ""
}

func rowBlank(row []vtCell) bool {
	for _, c := range row {
		if !isPlainBlank(c) {
			return false
		}
	}
	return true
}

// clearWideBoundary blanks any orphaned wide-character half split by modifying [start, end).
func clearWideBoundary(row []vtCell, start, end int) {
	if start >= end {
		return
	}
	if start > 0 && start < len(row) && row[start].width == 0 && row[start-1].width == 2 {
		row[start-1] = vtCell{ch: ' ', width: 1}
	}
	if end > 0 && end < len(row) && row[end].width == 0 && row[end-1].width == 2 {
		row[end] = vtCell{ch: ' ', width: 1}
	}
}

func (s *vtScreen) lastUsedRow() int {
	last := s.cy
	for y := len(s.grid) - 1; y > last; y-- {
		if !rowBlank(s.grid[y]) {
			return y
		}
	}
	return last
}

func (s *vtScreen) appendScrollback(row []vtCell, wrapped bool) {
	if s.maxScroll <= 0 {
		return
	}
	saved := make([]vtCell, len(row))
	copy(saved, row)
	s.scrollback = append(s.scrollback, saved)
	s.scrollWrapped = append(s.scrollWrapped, wrapped)
	if len(s.scrollback) > s.maxScroll {
		drop := len(s.scrollback) - s.maxScroll
		s.scrollback = s.scrollback[drop:]
		s.scrollWrapped = s.scrollWrapped[drop:]
	}
}

func (s *vtScreen) resize(cols, rows int, keepHistory bool) {
	if cols < 1 {
		cols = 1
	}
	if rows < 1 {
		rows = 1
	}
	oldRows := len(s.grid)
	if !keepHistory {
		next := makeGrid(cols, rows)
		copyRows := rows
		if oldRows < copyRows {
			copyRows = oldRows
		}
		for y := 0; y < copyRows; y++ {
			n := cols
			if len(s.grid[y]) < n {
				n = len(s.grid[y])
			}
			copy(next[y][:n], s.grid[y][:n])
		}
		s.grid = next
		s.gridWrapped = make([]bool, rows)
		s.cols, s.rows = cols, rows
		s.scrollTop, s.scrollBot = 0, rows-1
		s.pendingWrap = false
		s.cy = clampInt(s.cy, 0, rows-1)
		s.cx = clampInt(s.cx, 0, cols-1)
		s.savedY = clampInt(s.savedY, 0, rows-1)
		s.savedX = clampInt(s.savedX, 0, cols-1)
		return
	}

	// Reflow logical lines across scrollback + used visible rows so shrinking and re-widening
	// never permanently truncates pulled scrollback or wrapped content, while keeping the bottom visible.
	usedRows := s.lastUsedRow() + 1
	if usedRows > oldRows {
		usedRows = oldRows
	}
	totalSrc := len(s.scrollback) + usedRows
	srcRows := make([][]vtCell, 0, totalSrc)
	srcWrapped := make([]bool, 0, totalSrc)
	srcRows = append(srcRows, s.scrollback...)
	for i := range s.scrollback {
		w := false
		if i < len(s.scrollWrapped) {
			w = s.scrollWrapped[i]
		}
		srcWrapped = append(srcWrapped, w)
	}
	srcRows = append(srcRows, s.grid[:usedRows]...)
	for i := 0; i < usedRows; i++ {
		w := false
		if i < len(s.gridWrapped) {
			w = s.gridWrapped[i]
		}
		srcWrapped = append(srcWrapped, w)
	}
	if len(srcWrapped) > 0 {
		srcWrapped[len(srcWrapped)-1] = false
	}

	curSrcRow := len(s.scrollback) + clampInt(s.cy, 0, max(0, usedRows-1))
	savedSrcRow := len(s.scrollback) + clampInt(s.savedY, 0, max(0, usedRows-1))

	var outRows [][]vtCell
	var outWrapped []bool
	newCurRow, newCurCol, newPending := 0, 0, false
	newSavedRow, newSavedCol := 0, 0

	for i := 0; i < len(srcRows); {
		end := i
		for end+1 < len(srcRows) && srcWrapped[end] {
			end++
		}
		var logical []vtCell
		hasCur, curLogCol := false, 0
		hasSaved, savedLogCol := false, 0

		for r := i; r <= end; r++ {
			row := srcRows[r]
			rowLen := len(row)
			// Strip only synthetic padding cells created by an early wide-character wrap.
			if r < end {
				for rowLen > 0 && row[rowLen-1].wrapPad {
					rowLen--
				}
			}
			if r == curSrcRow {
				hasCur = true
				if s.pendingWrap {
					curLogCol = len(logical) + rowLen
				} else {
					curLogCol = len(logical) + clampInt(s.cx, 0, rowLen)
				}
			}
			if r == savedSrcRow {
				hasSaved = true
				savedLogCol = len(logical) + clampInt(s.savedX, 0, rowLen)
			}
			logical = append(logical, row[:rowLen]...)
		}
		for len(logical) > 0 && isPlainBlank(logical[len(logical)-1]) {
			logical = logical[:len(logical)-1]
		}

		curRow := makeRow(cols)
		x := 0
		curPlaced := false
		savedPlaced := false
		for k := 0; k < len(logical); k++ {
			c := logical[k]
			if c.width == 0 {
				continue
			}
			w := int(c.width)
			if w < 1 {
				w = 1
			}
			if w > cols {
				w = cols
			}
			if x+w > cols {
				for p := x; p < cols; p++ {
					curRow[p] = vtCell{ch: ' ', width: 1, wrapPad: true}
				}
				outRows = append(outRows, curRow)
				outWrapped = append(outWrapped, true)
				curRow = makeRow(cols)
				x = 0
			}
			if hasCur && !curPlaced && (curLogCol == k || (w == 2 && curLogCol == k+1)) {
				newCurRow, newCurCol, newPending = len(outRows), x, false
				curPlaced = true
			}
			if hasSaved && !savedPlaced && (savedLogCol == k || (w == 2 && savedLogCol == k+1)) {
				newSavedRow, newSavedCol = len(outRows), x
				savedPlaced = true
			}
			c.width = uint8(w)
			c.wrapPad = false
			curRow[x] = c
			if w == 2 && x+1 < cols {
				curRow[x+1] = vtCell{ch: 0, width: 0, dim: c.dim, gray: c.gray, bold: c.bold, inv: c.inv, fg: c.fg, bg: c.bg}
			}
			x += w
		}
		outRows = append(outRows, curRow)
		outWrapped = append(outWrapped, false)

		lastIdx := len(outRows) - 1
		if hasCur && !curPlaced {
			extra := max(0, curLogCol-len(logical))
			if x+extra < cols {
				newCurRow, newCurCol, newPending = lastIdx, x+extra, false
			} else if x+extra == cols && (s.pendingWrap || (curLogCol == len(logical) && x == cols)) {
				newCurRow, newCurCol, newPending = lastIdx, cols-1, true
			} else {
				newCurRow, newCurCol, newPending = lastIdx, cols-1, false
			}
		}
		if hasSaved && !savedPlaced {
			extra := max(0, savedLogCol-len(logical))
			newSavedRow = lastIdx
			newSavedCol = clampInt(x+extra, 0, cols-1)
		}

		i = end + 1
	}

	if len(outRows) > rows {
		// Pin the bottom when the cursor is near/at the bottom, but never scroll the cursor's own row off-screen.
		drop := len(outRows) - rows
		if drop > newCurRow {
			drop = newCurRow
		}
		sb, sbW := outRows[:drop], outWrapped[:drop]
		if s.maxScroll <= 0 {
			sb, sbW = nil, nil
		} else if len(sb) > s.maxScroll {
			trim := len(sb) - s.maxScroll
			sb, sbW = sb[trim:], sbW[trim:]
		}
		s.scrollback = sb
		s.scrollWrapped = sbW
		s.grid = outRows[drop : drop+rows]
		s.gridWrapped = outWrapped[drop : drop+rows]
		s.cy = clampInt(newCurRow-drop, 0, rows-1)
		s.savedY = clampInt(newSavedRow-drop, 0, rows-1)
	} else {
		s.scrollback = nil
		s.scrollWrapped = nil
		s.grid = makeGrid(cols, rows)
		s.gridWrapped = make([]bool, rows)
		copy(s.grid, outRows)
		copy(s.gridWrapped, outWrapped)
		s.cy = clampInt(newCurRow, 0, rows-1)
		s.savedY = clampInt(newSavedRow, 0, rows-1)
	}
	s.cols, s.rows = cols, rows
	s.scrollTop, s.scrollBot = 0, rows-1
	s.cx = clampInt(newCurCol, 0, cols-1)
	s.savedX = clampInt(newSavedCol, 0, cols-1)
	s.pendingWrap = newPending
}

func (s *vtScreen) scrollUp(n int, keepHistory bool) {
	if n <= 0 {
		return
	}
	top, bot := s.scrollTop, s.scrollBot
	if top < 0 {
		top = 0
	}
	if bot >= s.rows {
		bot = s.rows - 1
	}
	if top > bot {
		return
	}
	if n > bot-top+1 {
		n = bot - top + 1
	}
	for k := 0; k < n; k++ {
		if keepHistory && top == 0 && s.maxScroll > 0 {
			s.appendScrollback(s.grid[top], s.gridWrapped[top])
		}
		for y := top; y < bot; y++ {
			s.grid[y] = s.grid[y+1]
			s.gridWrapped[y] = s.gridWrapped[y+1]
		}
		s.grid[bot] = makeRow(s.cols)
		s.gridWrapped[bot] = false
	}
}

func (s *vtScreen) scrollDown(n int) {
	if n <= 0 {
		return
	}
	top, bot := s.scrollTop, s.scrollBot
	if top < 0 || bot >= s.rows || top > bot {
		return
	}
	if n > bot-top+1 {
		n = bot - top + 1
	}
	for k := 0; k < n; k++ {
		for y := bot; y > top; y-- {
			s.grid[y] = s.grid[y-1]
			s.gridWrapped[y] = s.gridWrapped[y-1]
		}
		s.grid[top] = makeRow(s.cols)
		s.gridWrapped[top] = false
	}
}

type vtParseState uint8

const (
	vtGround vtParseState = iota
	vtEsc
	vtCSI
	vtOSC
	vtOSCEsc
	vtCharset
)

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
	dim  bool
	gray bool
	bold bool
	inv  bool
	fg   string
	bg   string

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

// Feed processes raw PTY output bytes, updating screen state and returning any terminal query replies
// (DA1/DA2/DSR) that the host should immediately write back to the PTY.
func (e *Emulator) Feed(data []byte) (replies [][]byte, modeChanged bool) {
	before := e.Mode()
	for i := 0; i < len(data); i++ {
		b := data[i]
		switch e.state {
		case vtGround:
			if len(e.utf8Buf) > 0 {
				if b&0xc0 == 0x80 {
					e.utf8Buf = append(e.utf8Buf, b)
					if utf8.FullRune(e.utf8Buf) {
						r, _ := utf8.DecodeRune(e.utf8Buf)
						e.utf8Buf = e.utf8Buf[:0]
						e.putRune(r)
					}
					continue
				}
				e.utf8Buf = e.utf8Buf[:0]
			}
			if b >= 0x80 {
				e.utf8Buf = append(e.utf8Buf[:0], b)
				if utf8.FullRune(e.utf8Buf) {
					r, _ := utf8.DecodeRune(e.utf8Buf)
					e.utf8Buf = e.utf8Buf[:0]
					e.putRune(r)
				}
				continue
			}
			switch b {
			case 0x1b:
				e.state = vtEsc
			case '\r':
				e.cur.cx = 0
				e.cur.pendingWrap = false
			case '\n', '\v', '\f':
				e.cur.pendingWrap = false
				e.lineFeed()
			case '\b':
				e.cur.pendingWrap = false
				if e.cur.cx > 0 {
					e.cur.cx--
				}
			case '\t':
				e.cur.pendingWrap = false
				next := (e.cur.cx/8 + 1) * 8
				if next >= e.cur.cols {
					next = e.cur.cols - 1
				}
				e.cur.cx = next
			case 0x07, 0x00:
				// BEL / NUL ignored
			default:
				if b >= 0x20 {
					e.putRune(rune(b))
				}
			}
		case vtEsc:
			switch b {
			case '[':
				e.csiBuf = e.csiBuf[:0]
				e.state = vtCSI
			case ']':
				e.oscBuf = e.oscBuf[:0]
				e.state = vtOSC
			case '(', ')', '*', '+':
				e.state = vtCharset
			case '7':
				e.cur.savedX, e.cur.savedY = e.cur.cx, e.cur.cy
				e.state = vtGround
			case '8':
				e.cur.cx, e.cur.cy = clampInt(e.cur.savedX, 0, e.cur.cols-1), clampInt(e.cur.savedY, 0, e.cur.rows-1)
				e.cur.pendingWrap = false
				e.state = vtGround
			case 'M': // Reverse index
				e.cur.pendingWrap = false
				if e.cur.cy == e.cur.scrollTop {
					e.cur.scrollDown(1)
				} else if e.cur.cy > 0 {
					e.cur.cy--
				}
				e.state = vtGround
			case 'D': // Index
				e.cur.pendingWrap = false
				e.lineFeed()
				e.state = vtGround
			case 'c': // RIS full reset
				e.reset()
				e.state = vtGround
			default:
				e.state = vtGround
			}
		case vtCharset:
			e.state = vtGround
		case vtCSI:
			if b >= 0x40 && b <= 0x7e {
				if reply := e.execCSI(string(e.csiBuf), b); len(reply) > 0 {
					replies = append(replies, reply)
				}
				e.state = vtGround
			} else if len(e.csiBuf) < 256 {
				e.csiBuf = append(e.csiBuf, b)
			} else {
				e.state = vtGround
			}
		case vtOSC:
			if b == 0x07 {
				e.execOSC(string(e.oscBuf))
				e.state = vtGround
			} else if b == 0x1b {
				e.state = vtOSCEsc
			} else if len(e.oscBuf) < 4096 {
				e.oscBuf = append(e.oscBuf, b)
			} else {
				e.state = vtGround
			}
		case vtOSCEsc:
			if b == '\\' {
				e.execOSC(string(e.oscBuf))
			}
			e.state = vtGround
		}
	}
	after := e.Mode()
	modeChanged = before.AltScreen != after.AltScreen ||
		before.MouseOn != after.MouseOn ||
		before.MouseSGR != after.MouseSGR ||
		before.DECCKM != after.DECCKM ||
		before.BracketedPaste != after.BracketedPaste
	return replies, modeChanged
}

func (e *Emulator) reset() {
	cols, rows, maxScroll := e.normal.cols, e.normal.rows, e.normal.maxScroll
	e.normal = newVTScreen(cols, rows, maxScroll)
	e.alt = newVTScreen(cols, rows, 0)
	e.cur = e.normal
	e.altOn, e.autoWrap, e.mouseOn, e.mouseSGR, e.decckm, e.bracketedPaste, e.syncOutput = false, true, false, false, false, false, false
	e.dim, e.gray, e.bold, e.inv, e.fg, e.bg = false, false, false, false, "", ""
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
					e.cur.grid[e.cur.cy][p] = vtCell{ch: ' ', width: 1, wrapPad: true}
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
			ch: r, width: uint8(w), dim: e.dim, gray: e.gray, bold: e.bold, inv: e.inv, fg: e.fg, bg: e.bg,
		}
		if w == 2 && e.cur.cx+1 < e.cur.cols {
			e.cur.grid[e.cur.cy][e.cur.cx+1] = vtCell{ch: 0, width: 0, dim: e.dim, gray: e.gray, bold: e.bold, inv: e.inv, fg: e.fg, bg: e.bg}
		}
	}
	if e.cur.cx+w >= e.cur.cols {
		e.cur.cx = e.cur.cols - 1
		e.cur.pendingWrap = true
	} else {
		e.cur.cx += w
	}
}

func (e *Emulator) execCSI(raw string, final byte) []byte {
	private := byte(0)
	if len(raw) > 0 && (raw[0] == '?' || raw[0] == '>' || raw[0] == '<' || raw[0] == '=') {
		private = raw[0]
		raw = raw[1:]
	}
	if final == 'm' && private == 0 {
		e.applySGR(raw)
		return nil
	}
	params := parseCSIParams(raw)
	arg := func(idx, def int) int {
		if idx < len(params) && params[idx] > 0 {
			return params[idx]
		}
		return def
	}

	if private == '?' {
		if final == 'h' || final == 'l' {
			on := final == 'h'
			for _, p := range params {
				switch p {
				case 1:
					e.decckm = on
				case 7:
					e.autoWrap = on
					if !on {
						e.cur.pendingWrap = false
					}
				case 47, 1047, 1049:
					if on && !e.altOn {
						e.normal.savedX, e.normal.savedY = e.normal.cx, e.normal.cy
						e.alt = newVTScreen(e.normal.cols, e.normal.rows, 0)
						e.cur = e.alt
						e.altOn = true
					} else if !on && e.altOn {
						e.cur = e.normal
						e.altOn = false
						if p == 1049 {
							e.normal.cx = clampInt(e.normal.savedX, 0, e.normal.cols-1)
							e.normal.cy = clampInt(e.normal.savedY, 0, e.normal.rows-1)
						}
						e.normal.pendingWrap = false
					}
				case 1000, 1001, 1002, 1003:
					e.mouseOn = on
				case 1006:
					e.mouseSGR = on
				case 2004:
					e.bracketedPaste = on
				case 2026:
					e.syncOutput = on
				}
			}
			return nil
		}
		if final == 'p' && strings.HasSuffix(raw, "$") {
			modeNum, err := strconv.Atoi(strings.TrimSuffix(raw, "$"))
			if err != nil {
				return nil
			}
			return []byte(fmt.Sprintf("\x1b[?%d;%d$y", modeNum, e.decPrivateModeStatus(modeNum)))
		}
		return nil
	}

	if private == '>' {
		if final == 'c' {
			return []byte("\x1b[>0;10;1c")
		}
		return nil
	}

	// Ignore Kitty keyboard protocol (<u) and other private CSI prefixes so they never hit DECRC (u).
	if private != 0 {
		return nil
	}

	switch final {
	case 'c': // Primary DA1 query
		if len(params) == 0 || params[0] == 0 {
			return []byte("\x1b[?62;c")
		}
	case 'n': // DSR query (crucial for Windows ConPTY / PSReadLine ESC[6n)
		if len(params) > 0 && params[0] == 5 {
			return []byte("\x1b[0n")
		}
		if len(params) > 0 && params[0] == 6 {
			return []byte(fmt.Sprintf("\x1b[%d;%dR", e.cur.cy+1, e.cur.cx+1))
		}
	case 'A':
		n := clampInt(arg(0, 1), 0, e.cur.rows)
		e.cur.cy = clampInt(e.cur.cy-n, 0, e.cur.rows-1)
		e.cur.pendingWrap = false
	case 'B':
		n := clampInt(arg(0, 1), 0, e.cur.rows)
		e.cur.cy = clampInt(e.cur.cy+n, 0, e.cur.rows-1)
		e.cur.pendingWrap = false
	case 'C':
		n := clampInt(arg(0, 1), 0, e.cur.cols)
		e.cur.cx = clampInt(e.cur.cx+n, 0, e.cur.cols-1)
		e.cur.pendingWrap = false
	case 'D':
		n := clampInt(arg(0, 1), 0, e.cur.cols)
		e.cur.cx = clampInt(e.cur.cx-n, 0, e.cur.cols-1)
		e.cur.pendingWrap = false
	case 'E':
		n := clampInt(arg(0, 1), 0, e.cur.rows)
		e.cur.cy = clampInt(e.cur.cy+n, 0, e.cur.rows-1)
		e.cur.cx = 0
		e.cur.pendingWrap = false
	case 'F':
		n := clampInt(arg(0, 1), 0, e.cur.rows)
		e.cur.cy = clampInt(e.cur.cy-n, 0, e.cur.rows-1)
		e.cur.cx = 0
		e.cur.pendingWrap = false
	case 'G':
		e.cur.cx = clampInt(arg(0, 1)-1, 0, e.cur.cols-1)
		e.cur.pendingWrap = false
	case 'd':
		e.cur.cy = clampInt(arg(0, 1)-1, 0, e.cur.rows-1)
		e.cur.pendingWrap = false
	case 'H', 'f':
		e.cur.cy = clampInt(arg(0, 1)-1, 0, e.cur.rows-1)
		e.cur.cx = clampInt(arg(1, 1)-1, 0, e.cur.cols-1)
		e.cur.pendingWrap = false
	case 'J':
		mode := 0
		if len(params) > 0 {
			mode = params[0]
		}
		e.cur.pendingWrap = false
		switch mode {
		case 0:
			clearWideBoundary(e.cur.grid[e.cur.cy], e.cur.cx, e.cur.cols)
			for x := e.cur.cx; x < e.cur.cols; x++ {
				e.cur.grid[e.cur.cy][x] = vtCell{ch: ' ', width: 1}
			}
			e.cur.gridWrapped[e.cur.cy] = false
			for y := e.cur.cy + 1; y < e.cur.rows; y++ {
				e.cur.grid[y] = makeRow(e.cur.cols)
				e.cur.gridWrapped[y] = false
			}
		case 1:
			for y := 0; y < e.cur.cy; y++ {
				e.cur.grid[y] = makeRow(e.cur.cols)
				e.cur.gridWrapped[y] = false
			}
			end := min(e.cur.cols, e.cur.cx+1)
			clearWideBoundary(e.cur.grid[e.cur.cy], 0, end)
			for x := 0; x < end; x++ {
				e.cur.grid[e.cur.cy][x] = vtCell{ch: ' ', width: 1}
			}
		case 2:
			for y := 0; y < e.cur.rows; y++ {
				e.cur.grid[y] = makeRow(e.cur.cols)
				e.cur.gridWrapped[y] = false
			}
		case 3:
			e.cur.scrollback = nil
			e.cur.scrollWrapped = nil
		}
	case 'K':
		mode := 0
		if len(params) > 0 {
			mode = params[0]
		}
		e.cur.pendingWrap = false
		switch mode {
		case 0:
			clearWideBoundary(e.cur.grid[e.cur.cy], e.cur.cx, e.cur.cols)
			for x := e.cur.cx; x < e.cur.cols; x++ {
				e.cur.grid[e.cur.cy][x] = vtCell{ch: ' ', width: 1}
			}
			e.cur.gridWrapped[e.cur.cy] = false
		case 1:
			end := min(e.cur.cols, e.cur.cx+1)
			clearWideBoundary(e.cur.grid[e.cur.cy], 0, end)
			for x := 0; x < end; x++ {
				e.cur.grid[e.cur.cy][x] = vtCell{ch: ' ', width: 1}
			}
		case 2:
			e.cur.grid[e.cur.cy] = makeRow(e.cur.cols)
			e.cur.gridWrapped[e.cur.cy] = false
		}
	case 'X':
		rem := e.cur.cols - e.cur.cx
		n := clampInt(arg(0, 1), 0, rem)
		e.cur.pendingWrap = false
		row := e.cur.grid[e.cur.cy]
		clearWideBoundary(row, e.cur.cx, e.cur.cx+n)
		for x := e.cur.cx; x < e.cur.cx+n; x++ {
			row[x] = vtCell{ch: ' ', width: 1}
		}
	case 'P':
		rem := e.cur.cols - e.cur.cx
		n := clampInt(arg(0, 1), 0, rem)
		e.cur.pendingWrap = false
		e.cur.gridWrapped[e.cur.cy] = false
		row := e.cur.grid[e.cur.cy]
		clearWideBoundary(row, e.cur.cx, e.cur.cx+n)
		if n < rem {
			copy(row[e.cur.cx:], row[e.cur.cx+n:])
			for x := e.cur.cols - n; x < e.cur.cols; x++ {
				row[x] = vtCell{ch: ' ', width: 1}
			}
		} else {
			for x := e.cur.cx; x < e.cur.cols; x++ {
				row[x] = vtCell{ch: ' ', width: 1}
			}
		}
	case 'S':
		e.cur.scrollUp(arg(0, 1), !e.altOn)
	case 'T':
		e.cur.scrollDown(arg(0, 1))
	case 'r':
		top := arg(0, 1) - 1
		bot := arg(1, e.cur.rows) - 1
		if top >= 0 && bot < e.cur.rows && top < bot {
			e.cur.scrollTop, e.cur.scrollBot = top, bot
		} else {
			e.cur.scrollTop, e.cur.scrollBot = 0, e.cur.rows-1
		}
		e.cur.cx, e.cur.cy = 0, 0
		e.cur.pendingWrap = false
	case 's':
		e.cur.savedX, e.cur.savedY = e.cur.cx, e.cur.cy
	case 'u':
		e.cur.cx, e.cur.cy = clampInt(e.cur.savedX, 0, e.cur.cols-1), clampInt(e.cur.savedY, 0, e.cur.rows-1)
		e.cur.pendingWrap = false
	}
	return nil
}

func (e *Emulator) decPrivateModeStatus(mode int) int {
	boolStatus := func(on bool) int {
		if on {
			return 1
		}
		return 2
	}
	switch mode {
	case 1:
		return boolStatus(e.decckm)
	case 7:
		return boolStatus(e.autoWrap)
	case 47, 1047, 1049:
		return boolStatus(e.altOn)
	case 1000, 1001, 1002, 1003:
		return boolStatus(e.mouseOn)
	case 1006:
		return boolStatus(e.mouseSGR)
	case 2004:
		return boolStatus(e.bracketedPaste)
	case 2026:
		return boolStatus(e.syncOutput)
	default:
		return 0
	}
}

func (e *Emulator) applySGR(raw string) {
	params := strings.Split(raw, ";")
	for i := 0; i < len(params); i++ {
		code, subparams, grouped := strings.Cut(params[i], ":")
		n, _ := strconv.Atoi(code)
		if n == 38 || n == 48 {
			if grouped {
				e.applySGRColor(n, strings.Split(subparams, ":"), true)
			} else {
				i += e.applySGRColor(n, params[i+1:], false)
			}
			continue
		}
		if grouped {
			continue
		}
		switch {
		case n == 0:
			e.dim, e.gray, e.bold, e.inv, e.fg, e.bg = false, false, false, false, "", ""
		case n == 1:
			e.bold = true
		case n == 2:
			e.dim = true
		case n == 7:
			e.inv = true
		case n == 22:
			e.dim, e.bold = false, false
		case n == 27:
			e.inv = false
		case n == 39:
			e.fg, e.gray = "", false
		case n == 49:
			e.bg = ""
		case n == 90:
			e.fg, e.gray = "90", true
		case (n >= 30 && n <= 37) || (n >= 91 && n <= 97):
			e.fg, e.gray = strconv.Itoa(n), false
		case (n >= 40 && n <= 47) || (n >= 100 && n <= 107):
			e.bg = strconv.Itoa(n)
		}
	}
}

func (e *Emulator) applySGRColor(code int, args []string, grouped bool) int {
	if len(args) == 0 {
		return 0
	}
	mode, _ := strconv.Atoi(args[0])
	components := args[1:]
	var count int
	switch mode {
	case 5:
		count = 1
	case 2:
		count = 3
		if grouped && len(components) == 4 {
			components = components[1:] // Optional color space ID.
		}
	default:
		return 0
	}
	if len(components) < count || (grouped && len(components) != count) {
		return 0
	}
	var values [3]int
	for i, component := range components[:count] {
		if component == "" && !grouped {
			continue
		}
		value, err := strconv.Atoi(component)
		if err != nil {
			return 0
		}
		values[i] = value
	}
	var color string
	var gray bool
	if mode == 5 {
		c := values[0]
		color = fmt.Sprintf("%d;5;%d", code, c)
		gray = c == 8 || (c >= 232 && c <= 250)
	} else {
		r, g, b := values[0], values[1], values[2]
		color = fmt.Sprintf("%d;2;%d;%d;%d", code, r, g, b)
		gray = r == g && g == b && r <= 0xa0
	}
	if code == 38 {
		e.fg, e.gray = color, gray
	} else {
		e.bg = color
	}
	return count + 1
}

func (e *Emulator) execOSC(raw string) {
	code, val, ok := strings.Cut(raw, ";")
	if !ok {
		return
	}
	if code == "7" {
		if u, err := url.Parse(strings.TrimSpace(val)); err == nil && u.Scheme == "file" && u.Path != "" {
			e.cwd = u.Path
		}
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
		if c.width == 0 || c.ch == 0 || c.ch == ' ' || c.dim || c.gray {
			continue
		}
		last = col + int(c.width) - 1
	}
	return last
}

// CaptureText returns trimmed plain text lines from the current screen (and optional scrollback).
func (e *Emulator) CaptureText(lines int, includeHistory bool) string {
	var all [][]vtCell
	if includeHistory && !e.altOn && len(e.normal.scrollback) > 0 {
		all = append(all, e.normal.scrollback...)
	}
	all = append(all, e.cur.grid...)
	out := make([]string, 0, len(all))
	for _, row := range all {
		out = append(out, rowPlainText(row))
	}
	// Trim trailing blank lines.
	for len(out) > 0 && out[len(out)-1] == "" {
		out = out[:len(out)-1]
	}
	if lines > 0 && len(out) > lines {
		out = out[len(out)-lines:]
	}
	return strings.Join(out, "\n")
}

// CaptureStyledText returns the visible screen (and optional scrollback) with ANSI SGR styles preserved.
func (e *Emulator) CaptureStyledText(lines int, includeHistory bool) string {
	var all [][]vtCell
	if includeHistory && !e.altOn && len(e.normal.scrollback) > 0 {
		all = append(all, e.normal.scrollback...)
	}
	all = append(all, e.cur.grid...)
	for len(all) > 0 && rowPlainText(all[len(all)-1]) == "" {
		all = all[:len(all)-1]
	}
	if lines > 0 && len(all) > lines {
		all = all[len(all)-lines:]
	}
	out := make([]string, 0, len(all))
	var b bytes.Buffer
	for _, row := range all {
		b.Reset()
		writeRowANSI(&b, row)
		out = append(out, b.String())
	}
	return strings.Join(out, "\n")
}

// RenderRowFixed serializes exactly e.cur.cols display cells of rowIdx with ANSI styles
// and trailing spaces (no trailing newline or erase-to-EOL) for side-by-side pane compositing.
func (e *Emulator) RenderRowFixed(rowIdx int) string {
	if rowIdx < 0 || rowIdx >= e.cur.rows {
		return strings.Repeat(" ", e.cur.cols)
	}
	row := e.cur.grid[rowIdx]
	var b bytes.Buffer
	var lastStyle string
	written := 0
	for x := 0; x < len(row); x++ {
		c := row[x]
		if c.width == 0 {
			continue
		}
		w := int(c.width)
		if w == 0 {
			w = 1
		}
		if written+w > e.cur.cols {
			break
		}
		style := cellStyle(c)
		if style != lastStyle {
			if style == "" {
				b.WriteString("\x1b[0m")
			} else {
				b.WriteString("\x1b[0;")
				b.WriteString(style)
				b.WriteByte('m')
			}
			lastStyle = style
		}
		if c.ch == 0 {
			b.WriteByte(' ')
		} else {
			b.WriteRune(c.ch)
		}
		written += w
	}
	if lastStyle != "" {
		b.WriteString("\x1b[0m")
	}
	for written < e.cur.cols {
		b.WriteByte(' ')
		written++
	}
	return b.String()
}

// SnapshotANSI serializes scrollback + active screen + cursor + modes so a reconnecting
// xterm.js client reproduces the host terminal cleanly at an exact sequence boundary.
func (e *Emulator) SnapshotANSI() []byte {
	var b bytes.Buffer
	b.WriteString("\x1b[0m\x1b[?25h")
	// Disable auto-wrap while painting snapshot rows so writing the right-most column never scrolls.
	if e.altOn {
		b.WriteString("\x1b[?1049h\x1b[?7l\x1b[2J\x1b[H")
		writeGridANSI(&b, e.alt.grid)
	} else {
		b.WriteString("\x1b[?1049l\x1b[?7l\x1b[3J\x1b[2J\x1b[H")
		for _, row := range e.normal.scrollback {
			writeRowANSI(&b, row)
			b.WriteString("\r\n")
		}
		writeGridANSI(&b, e.normal.grid)
	}
	b.WriteString("\x1b[0m")
	if e.decckm {
		b.WriteString("\x1b[?1h")
	} else {
		b.WriteString("\x1b[?1l")
	}
	if e.bracketedPaste {
		b.WriteString("\x1b[?2004h")
	} else {
		b.WriteString("\x1b[?2004l")
	}
	if e.mouseOn {
		b.WriteString("\x1b[?1000h")
	} else {
		b.WriteString("\x1b[?1000l")
	}
	if e.mouseSGR {
		b.WriteString("\x1b[?1006h")
	} else {
		b.WriteString("\x1b[?1006l")
	}
	if e.autoWrap {
		b.WriteString("\x1b[?7h")
	} else {
		b.WriteString("\x1b[?7l")
	}
	if e.autoWrap && e.cur.pendingWrap && e.cur.cy >= 0 && e.cur.cy < e.cur.rows && e.cur.cols > 0 {
		// Re-emit the right-most cell under DECAWM so clients re-enter delayed-wrap state cleanly.
		row := e.cur.grid[e.cur.cy]
		col := e.cur.cols - 1
		if row[col].width == 0 && col > 0 && row[col-1].width == 2 {
			col--
		}
		c := row[col]
		fmt.Fprintf(&b, "\x1b[%d;%dH", e.cur.cy+1, col+1)
		if style := cellStyle(c); style != "" {
			b.WriteString("\x1b[0;")
			b.WriteString(style)
			b.WriteByte('m')
		}
		if c.ch == 0 {
			b.WriteByte(' ')
		} else {
			b.WriteRune(c.ch)
		}
		b.WriteString("\x1b[0m")
	} else {
		fmt.Fprintf(&b, "\x1b[%d;%dH", e.cur.cy+1, e.cur.cx+1)
	}
	if activeStyle := cellStyle(vtCell{bold: e.bold, dim: e.dim, inv: e.inv, fg: e.fg, bg: e.bg}); activeStyle != "" {
		b.WriteString("\x1b[0;")
		b.WriteString(activeStyle)
		b.WriteByte('m')
	}
	return b.Bytes()
}

func writeGridANSI(b *bytes.Buffer, grid [][]vtCell) {
	for y, row := range grid {
		writeRowANSI(b, row)
		if y < len(grid)-1 {
			b.WriteString("\r\n")
		}
	}
}

func writeRowANSI(b *bytes.Buffer, row []vtCell) {
	end := len(row) - 1
	for end >= 0 && isPlainBlank(row[end]) {
		end--
	}
	var lastStyle string
	for x := 0; x <= end; x++ {
		c := row[x]
		if c.width == 0 {
			continue
		}
		style := cellStyle(c)
		if style != lastStyle {
			if style == "" {
				b.WriteString("\x1b[0m")
			} else {
				b.WriteString("\x1b[0;")
				b.WriteString(style)
				b.WriteByte('m')
			}
			lastStyle = style
		}
		if c.ch == 0 {
			b.WriteByte(' ')
		} else {
			b.WriteRune(c.ch)
		}
	}
	if lastStyle != "" {
		b.WriteString("\x1b[0m")
	}
}

func cellStyle(c vtCell) string {
	var parts []string
	if c.bold {
		parts = append(parts, "1")
	}
	if c.dim {
		parts = append(parts, "2")
	}
	if c.inv {
		parts = append(parts, "7")
	}
	if c.fg != "" {
		parts = append(parts, c.fg)
	}
	if c.bg != "" {
		parts = append(parts, c.bg)
	}
	return strings.Join(parts, ";")
}

func rowPlainText(row []vtCell) string {
	var b strings.Builder
	for _, c := range row {
		if c.width == 0 {
			continue
		}
		if c.ch == 0 {
			b.WriteByte(' ')
		} else {
			b.WriteRune(c.ch)
		}
	}
	return strings.TrimRight(b.String(), " ")
}

func parseCSIParams(raw string) []int {
	if raw == "" {
		return nil
	}
	parts := strings.Split(raw, ";")
	out := make([]int, 0, len(parts))
	for _, p := range parts {
		if p == "" {
			out = append(out, 0)
			continue
		}
		n, _ := strconv.Atoi(p)
		out = append(out, n)
	}
	return out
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
