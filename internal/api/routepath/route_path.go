package routepath

import (
	"net/url"
	"strings"
)

func EscapeSegment(s string) string {
	return strings.ReplaceAll(url.PathEscape(s), "%2F", "_")
}
