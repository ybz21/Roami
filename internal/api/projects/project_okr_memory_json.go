package projects

import (
	"strconv"
	"unicode/utf8"
)

// encoding/json replaces invalid UTF-8 and unpaired surrogate escapes with U+FFFD.
func validMemoryJSONUnicode(body []byte) bool {
	if !utf8.Valid(body) {
		return false
	}
	for i := 0; i+1 < len(body); i++ {
		if body[i] != '\\' {
			continue
		}
		i++
		if body[i] != 'u' || i+4 >= len(body) {
			continue
		}
		code, err := strconv.ParseUint(string(body[i+1:i+5]), 16, 16)
		if err != nil || code < 0xd800 || code > 0xdfff {
			continue
		}
		if code >= 0xdc00 || i+10 >= len(body) || string(body[i+5:i+7]) != `\u` {
			return false
		}
		low, err := strconv.ParseUint(string(body[i+7:i+11]), 16, 16)
		if err != nil || low < 0xdc00 || low > 0xdfff {
			return false
		}
		i += 10
	}
	return true
}
