package sessionhost

import (
	"net/url"
	"strings"
	"unicode/utf8"
)

type vtParseState uint8

const (
	vtGround vtParseState = iota
	vtEsc
	vtCSI
	vtOSC
	vtOSCEsc
	vtCharset
)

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
