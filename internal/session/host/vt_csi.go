package sessionhost

import (
	"fmt"
	"strconv"
	"strings"
)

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
			e.cur.scrollback.clear()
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
			e.penFlags, e.fg, e.bg = 0, vtColorDefault, vtColorDefault
		case n == 1:
			e.penFlags |= vtFlagBold
		case n == 2:
			e.penFlags |= vtFlagDim
		case n == 7:
			e.penFlags |= vtFlagInv
		case n == 22:
			e.penFlags &^= vtFlagDim | vtFlagBold
		case n == 27:
			e.penFlags &^= vtFlagInv
		case n == 39:
			e.fg = vtColorDefault
			e.penFlags &^= vtFlagGray
		case n == 49:
			e.bg = vtColorDefault
		case n == 90:
			e.fg = makeANSIColor(90)
			e.penFlags |= vtFlagGray
		case (n >= 30 && n <= 37) || (n >= 91 && n <= 97):
			e.fg = makeANSIColor(n)
			e.penFlags &^= vtFlagGray
		case (n >= 40 && n <= 47) || (n >= 100 && n <= 107):
			e.bg = makeANSIColor(n)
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
	var color vtColor
	var gray bool
	if mode == 5 {
		c := clampInt(values[0], 0, 255)
		color = make256Color(c)
		gray = c == 8 || (c >= 232 && c <= 250)
	} else {
		r := clampInt(values[0], 0, 255)
		g := clampInt(values[1], 0, 255)
		b := clampInt(values[2], 0, 255)
		color = makeRGBColor(r, g, b)
		gray = r == g && g == b && r <= 0xa0
	}
	if code == 38 {
		e.fg = color
		if gray {
			e.penFlags |= vtFlagGray
		} else {
			e.penFlags &^= vtFlagGray
		}
	} else {
		e.bg = color
	}
	return count + 1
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
