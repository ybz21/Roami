package sessionhost

import (
	"bytes"
	"fmt"
	"strconv"
	"strings"
)

type vtStyle struct {
	flags vtCellFlags
	fg    vtColor
	bg    vtColor
}

func cellStyleOf(c vtCell) vtStyle {
	return vtStyle{
		flags: c.flags & vtStyleFlagMask,
		fg:    c.fg,
		bg:    c.bg,
	}
}

// CaptureText returns trimmed plain text lines from the current screen (and optional scrollback).
func (e *Emulator) CaptureText(lines int, includeHistory bool) string {
	sbLen := 0
	if includeHistory && !e.altOn {
		sbLen = e.normal.scrollback.len()
	}
	all := make([][]vtCell, 0, sbLen+len(e.cur.grid))
	for i := 0; i < sbLen; i++ {
		all = append(all, e.normal.scrollback.at(i).cells)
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
	sbLen := 0
	if includeHistory && !e.altOn {
		sbLen = e.normal.scrollback.len()
	}
	all := make([][]vtCell, 0, sbLen+len(e.cur.grid))
	for i := 0; i < sbLen; i++ {
		all = append(all, e.normal.scrollback.at(i).cells)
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
	var lastStyle vtStyle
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
		style := cellStyleOf(c)
		if style != lastStyle {
			writeStyleANSI(&b, style)
			lastStyle = style
		}
		if c.ch == 0 {
			b.WriteByte(' ')
		} else {
			b.WriteRune(c.ch)
		}
		written += w
	}
	if lastStyle != (vtStyle{}) {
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
		for i := 0; i < e.normal.scrollback.len(); i++ {
			writeRowANSI(&b, e.normal.scrollback.at(i).cells)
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
		if style := cellStyleOf(c); style != (vtStyle{}) {
			writeStyleANSI(&b, style)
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
	if activeStyle := (vtStyle{flags: e.penFlags & vtStyleFlagMask, fg: e.fg, bg: e.bg}); activeStyle != (vtStyle{}) {
		writeStyleANSI(&b, activeStyle)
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
	var lastStyle vtStyle
	for x := 0; x <= end; x++ {
		c := row[x]
		if c.width == 0 {
			continue
		}
		style := cellStyleOf(c)
		if style != lastStyle {
			writeStyleANSI(b, style)
			lastStyle = style
		}
		if c.ch == 0 {
			b.WriteByte(' ')
		} else {
			b.WriteRune(c.ch)
		}
	}
	if lastStyle != (vtStyle{}) {
		b.WriteString("\x1b[0m")
	}
}

func writeStyleANSI(b *bytes.Buffer, s vtStyle) {
	if s == (vtStyle{}) {
		b.WriteString("\x1b[0m")
		return
	}
	b.WriteString("\x1b[0")
	if s.flags&vtFlagBold != 0 {
		b.WriteString(";1")
	}
	if s.flags&vtFlagDim != 0 {
		b.WriteString(";2")
	}
	if s.flags&vtFlagInv != 0 {
		b.WriteString(";7")
	}
	if s.fg != vtColorDefault {
		b.WriteByte(';')
		writeColorANSI(b, s.fg, false)
	}
	if s.bg != vtColorDefault {
		b.WriteByte(';')
		writeColorANSI(b, s.bg, true)
	}
	b.WriteByte('m')
}

func writeColorANSI(b *bytes.Buffer, c vtColor, bg bool) {
	var numBuf [16]byte
	switch c & vtColorKindMask {
	case vtColorANSI:
		b.Write(strconv.AppendInt(numBuf[:0], int64(c&0xff), 10))
	case vtColor256:
		if bg {
			b.WriteString("48;5;")
		} else {
			b.WriteString("38;5;")
		}
		b.Write(strconv.AppendInt(numBuf[:0], int64(c&0xff), 10))
	case vtColorRGB:
		if bg {
			b.WriteString("48;2;")
		} else {
			b.WriteString("38;2;")
		}
		b.Write(strconv.AppendInt(numBuf[:0], int64((c>>16)&0xff), 10))
		b.WriteByte(';')
		b.Write(strconv.AppendInt(numBuf[:0], int64((c>>8)&0xff), 10))
		b.WriteByte(';')
		b.Write(strconv.AppendInt(numBuf[:0], int64(c&0xff), 10))
	}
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
