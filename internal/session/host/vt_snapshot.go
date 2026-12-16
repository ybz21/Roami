package sessionhost

import (
	"bytes"
	"fmt"
	"strings"
)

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
