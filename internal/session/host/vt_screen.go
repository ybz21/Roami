package sessionhost

// vtColor packs terminal foreground/background color into 4 pointer-free bytes:
// high 2 bits select the encoding; low 24 bits hold the color payload.
type vtColor uint32

const (
	vtColorDefault vtColor = 0 << 30
	vtColorANSI    vtColor = 1 << 30 // low 8 bits = SGR code (30-37, 90-97, 40-47, 100-107)
	vtColor256     vtColor = 2 << 30 // low 8 bits = 256-color index (0-255)
	vtColorRGB     vtColor = 3 << 30 // low 24 bits = (r<<16)|(g<<8)|b

	vtColorKindMask vtColor = 3 << 30
)

func makeANSIColor(code int) vtColor {
	return vtColorANSI | vtColor(code&0xff)
}

func make256Color(idx int) vtColor {
	return vtColor256 | vtColor(idx&0xff)
}

func makeRGBColor(r, g, b int) vtColor {
	return vtColorRGB | (vtColor(r&0xff) << 16) | (vtColor(g&0xff) << 8) | vtColor(b&0xff)
}

type vtCellFlags uint8

const (
	vtFlagDim vtCellFlags = 1 << iota
	vtFlagGray
	vtFlagBold
	vtFlagInv
	vtFlagWrapPad // synthetic blank left at right margin when a wide char wrapped early

	vtStyleFlagMask = vtFlagBold | vtFlagDim | vtFlagInv
)

// vtCell is kept pointer-free and 16 bytes so Go allocates cell rows in noscan spans.
type vtCell struct {
	ch    rune
	fg    vtColor
	bg    vtColor
	width uint8 // 1 normal, 2 wide lead, 0 wide trail
	flags vtCellFlags
}

type scrollbackRow struct {
	cells   []vtCell
	wrapped bool
}

// vtScrollback is a bounded ring buffer that overwrites evicted slots in place
// so old row slices are never retained in a resliced backing array.
type vtScrollback struct {
	rows  []scrollbackRow
	head  int
	count int
}

func (sb *vtScrollback) len() int { return sb.count }

func (sb *vtScrollback) at(i int) scrollbackRow {
	return sb.rows[(sb.head+i)%len(sb.rows)]
}

func (sb *vtScrollback) clear() {
	sb.rows = nil
	sb.head = 0
	sb.count = 0
}

func (sb *vtScrollback) append(row []vtCell, wrapped bool, maxScroll int) {
	if maxScroll <= 0 {
		return
	}
	saved := make([]vtCell, len(row))
	copy(saved, row)

	if sb.count < len(sb.rows) {
		idx := (sb.head + sb.count) % len(sb.rows)
		sb.rows[idx] = scrollbackRow{cells: saved, wrapped: wrapped}
		sb.count++
		return
	}
	if len(sb.rows) < maxScroll {
		if sb.head != 0 {
			sb.linearize(len(sb.rows))
		}
		if len(sb.rows) == cap(sb.rows) {
			newCap := cap(sb.rows) * 2
			if newCap < 32 {
				newCap = 32
			}
			if newCap > maxScroll {
				newCap = maxScroll
			}
			grown := make([]scrollbackRow, len(sb.rows), newCap)
			copy(grown, sb.rows)
			sb.rows = grown
		}
		sb.rows = append(sb.rows, scrollbackRow{cells: saved, wrapped: wrapped})
		sb.count++
		return
	}
	// Ring is full: overwrite oldest slot directly so its row slice can be GC'd immediately.
	sb.rows[sb.head] = scrollbackRow{cells: saved, wrapped: wrapped}
	sb.head = (sb.head + 1) % len(sb.rows)
}

func (sb *vtScrollback) linearize(capHint int) {
	if sb.count == 0 {
		sb.clear()
		return
	}
	if capHint < sb.count {
		capHint = sb.count
	}
	out := make([]scrollbackRow, sb.count, capHint)
	for i := 0; i < sb.count; i++ {
		out[i] = sb.at(i)
	}
	sb.rows = out
	sb.head = 0
}

func (sb *vtScrollback) replace(rows [][]vtCell, wrapped []bool, maxScroll int) {
	if maxScroll <= 0 || len(rows) == 0 {
		sb.clear()
		return
	}
	start := 0
	if len(rows) > maxScroll {
		start = len(rows) - maxScroll
	}
	n := len(rows) - start
	out := make([]scrollbackRow, n)
	for i := 0; i < n; i++ {
		w := false
		if start+i < len(wrapped) {
			w = wrapped[start+i]
		}
		out[i] = scrollbackRow{cells: rows[start+i], wrapped: w}
	}
	sb.rows = out
	sb.head = 0
	sb.count = n
}

func (sb *vtScrollback) shrink(limit int) {
	if limit <= 0 {
		sb.clear()
		return
	}
	if sb.count == 0 {
		sb.clear()
		return
	}
	keep := sb.count
	start := 0
	if keep > limit {
		start = keep - limit
		keep = limit
	}
	if keep == sb.count && cap(sb.rows) <= limit {
		return
	}
	out := make([]scrollbackRow, keep)
	for i := 0; i < keep; i++ {
		out[i] = sb.at(start + i)
	}
	sb.rows = out
	sb.head = 0
	sb.count = keep
}

type vtScreen struct {
	cols, rows  int
	grid        [][]vtCell
	gridWrapped []bool
	scrollback  vtScrollback
	maxScroll   int
	cx, cy      int
	savedX      int
	savedY      int
	scrollTop   int
	scrollBot   int
	pendingWrap bool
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
	return c.width == 1 && (c.ch == 0 || c.ch == ' ') && (c.flags&(vtFlagDim|vtFlagGray|vtFlagBold|vtFlagInv)) == 0 && c.fg == vtColorDefault && c.bg == vtColorDefault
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
	s.scrollback.append(row, wrapped, s.maxScroll)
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
	sbLen := s.scrollback.len()
	totalSrc := sbLen + usedRows
	srcRows := make([][]vtCell, 0, totalSrc)
	srcWrapped := make([]bool, 0, totalSrc)
	for i := 0; i < sbLen; i++ {
		r := s.scrollback.at(i)
		srcRows = append(srcRows, r.cells)
		srcWrapped = append(srcWrapped, r.wrapped)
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

	curSrcRow := sbLen + clampInt(s.cy, 0, max(0, usedRows-1))
	savedSrcRow := sbLen + clampInt(s.savedY, 0, max(0, usedRows-1))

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
				for rowLen > 0 && row[rowLen-1].flags&vtFlagWrapPad != 0 {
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
					curRow[p] = vtCell{ch: ' ', width: 1, flags: vtFlagWrapPad}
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
			c.flags &^= vtFlagWrapPad
			curRow[x] = c
			if w == 2 && x+1 < cols {
				curRow[x+1] = vtCell{ch: 0, width: 0, flags: c.flags, fg: c.fg, bg: c.bg}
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
		s.scrollback.replace(outRows[:drop], outWrapped[:drop], s.maxScroll)
		s.grid = make([][]vtCell, rows)
		copy(s.grid, outRows[drop:drop+rows])
		s.gridWrapped = make([]bool, rows)
		copy(s.gridWrapped, outWrapped[drop:drop+rows])
		s.cy = clampInt(newCurRow-drop, 0, rows-1)
		s.savedY = clampInt(newSavedRow-drop, 0, rows-1)
	} else {
		s.scrollback.clear()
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
