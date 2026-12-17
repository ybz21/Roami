package claude

import (
	"regexp"
	"strings"

	"github.com/ybz21/Roami/internal/agent/execution/record"
)

var claudePastedInput = regexp.MustCompile(`(?s)^(?:\n\n)?<pasted_content id="([A-Za-z0-9_-]{1,64})">\n(.*)\n</pasted_content id="([A-Za-z0-9_-]{1,64})">\n?$`)
var claudePastedID = regexp.MustCompile(`^[A-Za-z0-9_-]{1,64}$`)

// Claude can wrap a long bracketed paste; only the exact expected payload qualifies.
func ClaudeInputHash(input, expected string) string {
	raw := record.Hash(input)
	if raw == expected {
		return raw
	}
	match := claudePastedInput.FindStringSubmatch(input)
	if len(match) == 4 && match[1] == match[3] {
		// Claude's paste wrapper can consume one final newline from the submitted text.
		if record.Hash(match[2]) == expected || record.Hash(match[2]+"\n") == expected {
			return expected
		}
	}
	return raw
}

// claudeContainsPastedInput reports whether input contains the exact expected payload inside
// a <pasted_content id="..."> block alongside additional text (changed continuation input).
func claudeContainsPastedInput(input, expected string) bool {
	if expected == "" || ClaudeInputHash(input, expected) == expected {
		return false
	}
	const openPrefix = `<pasted_content id="`
	for rest := input; ; {
		start := strings.Index(rest, openPrefix)
		if start < 0 {
			return false
		}
		afterPrefix := rest[start+len(openPrefix):]
		endTag := strings.Index(afterPrefix, "\">\n")
		if endTag <= 0 || endTag > 64 {
			rest = afterPrefix
			continue
		}
		id := afterPrefix[:endTag]
		if !claudePastedID.MatchString(id) {
			rest = afterPrefix
			continue
		}
		bodyStart := afterPrefix[endTag+3:]
		closeTag := "\n</pasted_content id=\"" + id + "\">"
		if closeIdx := strings.Index(bodyStart, closeTag); closeIdx >= 0 {
			inner := bodyStart[:closeIdx]
			if record.Hash(inner) == expected || record.Hash(inner+"\n") == expected {
				return true
			}
		}
		rest = afterPrefix
	}
}
