package sessionhost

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
