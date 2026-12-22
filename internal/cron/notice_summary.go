package cron

import (
	"encoding/json"
	"fmt"
	"strings"
	"unicode/utf8"
)

const maxJSONSummaryDepth = 4

var (
	noticeMessageKeys = []string{
		"error", "message", "reason", "detail", "summary",
		"description", "msg", "err", "stderr", "title",
	}
	noticeCodeKeys = []string{
		"errorCode", "error_code", "code",
	}
	noticeStatusKeys = []string{
		"status", "state", "stage", "phase",
	}
	noticeNestedKeys = []string{
		"error", "data", "result", "detail", "details", "meta",
	}
)

func notificationBody(run Run, tail string) string {
	var parts []string
	errSummary := summarizeNoticeText(run.Error)
	if errSummary != "" {
		parts = append(parts, errSummary)
	}
	if run.Artifact != "" {
		artifact := run.Artifact
		if run.ArtifactSize >= 0 {
			artifact = fmt.Sprintf("%s (%d B)", artifact, run.ArtifactSize)
		}
		parts = append(parts, artifact)
	}
	content := tail
	if content == "" {
		content = run.Output
	}
	contentSummary := summarizeNoticeText(content)
	if contentSummary != "" && contentSummary != errSummary {
		parts = append(parts, contentSummary)
	}
	if !run.OK && errSummary == "" && contentSummary == "" {
		if run.Exit != nil && *run.Exit != 0 {
			parts = append(parts, fmt.Sprintf("exit code %d", *run.Exit))
		} else {
			parts = append(parts, "run failed")
		}
	}
	return strings.ToValidUTF8(strings.Join(parts, "\n"), "")
}

func summarizeNoticeText(raw string) string {
	text := strings.TrimSpace(strings.ToValidUTF8(raw, ""))
	if text == "" {
		return ""
	}
	if summary, ok := summarizeJSONPayload(text, 0); ok {
		return clipNoticeHead(summary, artifactLimit)
	}
	if idx := strings.IndexByte(text, '{'); idx > 0 {
		if summary, ok := summarizeJSONPayload(text[idx:], 0); ok {
			return clipNoticeTail(joinNoticePrefix(text[:idx], summary), artifactLimit)
		}
	}
	var kept []string
	matchedJSON := false
	for _, rawLine := range strings.Split(text, "\n") {
		line := strings.TrimSpace(rawLine)
		if line == "" {
			continue
		}
		if summary, ok := summarizeJSONPayload(line, 0); ok {
			matchedJSON = true
			if summary != "" {
				kept = append(kept, summary)
			}
			continue
		}
		if idx := strings.IndexByte(line, '{'); idx > 0 {
			if summary, ok := summarizeJSONPayload(line[idx:], 0); ok {
				matchedJSON = true
				if combined := joinNoticePrefix(line[:idx], summary); combined != "" {
					kept = append(kept, combined)
				}
				continue
			}
		}
		kept = append(kept, line)
	}
	if !matchedJSON {
		return clipNoticeTail(text, artifactLimit)
	}
	return clipNoticeTail(strings.Join(kept, "\n"), artifactLimit)
}

func joinNoticePrefix(rawPrefix, summary string) string {
	prefix := strings.TrimRight(strings.TrimSpace(rawPrefix), ":- ")
	switch {
	case prefix != "" && summary != "":
		if strings.Contains(prefix, "\n") {
			return prefix + "\n" + summary
		}
		return prefix + ": " + summary
	case summary != "":
		return summary
	default:
		return prefix
	}
}

func summarizeJSONPayload(raw string, depth int) (string, bool) {
	trimmed := strings.TrimSpace(raw)
	if len(trimmed) < 2 || (trimmed[0] != '{' && trimmed[0] != '[') {
		return "", false
	}
	var parsed any
	if err := json.Unmarshal([]byte(trimmed), &parsed); err != nil {
		return "", false
	}
	if depth > maxJSONSummaryDepth {
		return "", true
	}
	switch v := parsed.(type) {
	case map[string]any:
		return extractReadableJSONObject(v, depth), true
	case []any:
		return extractReadableJSONArray(v, depth), true
	default:
		return "", false
	}
}

func extractReadableJSONObject(obj map[string]any, depth int) string {
	if depth > maxJSONSummaryDepth || len(obj) == 0 {
		return ""
	}
	var msg string
	for _, key := range noticeMessageKeys {
		val, exists := obj[key]
		if !exists || val == nil {
			continue
		}
		if extracted := extractReadableValue(val, depth+1); extracted != "" {
			msg = extracted
			break
		}
	}
	if msg == "" {
		for _, key := range noticeNestedKeys {
			val, exists := obj[key]
			if !exists || val == nil {
				continue
			}
			if extracted := extractReadableValue(val, depth+1); extracted != "" {
				msg = extracted
				break
			}
		}
	}
	var code string
	for _, key := range noticeCodeKeys {
		if s := nonEmptyScalarString(obj[key]); s != "" {
			code = s
			break
		}
	}
	if msg != "" {
		if code != "" && !strings.Contains(msg, code) {
			return code + ": " + msg
		}
		return msg
	}
	if code != "" {
		return code
	}
	for _, key := range noticeStatusKeys {
		if s := nonEmptyScalarString(obj[key]); s != "" {
			lower := strings.ToLower(s)
			if lower == "ok" || lower == "success" || lower == "succeeded" {
				continue
			}
			return key + ": " + s
		}
	}
	return ""
}

func extractReadableJSONArray(items []any, depth int) string {
	if depth > maxJSONSummaryDepth {
		return ""
	}
	for i := len(items) - 1; i >= 0; i-- {
		if extracted := extractReadableValue(items[i], depth+1); extracted != "" {
			return extracted
		}
	}
	return ""
}

func extractReadableValue(val any, depth int) string {
	if depth > maxJSONSummaryDepth {
		return ""
	}
	switch v := val.(type) {
	case string:
		s := strings.TrimSpace(v)
		if s == "" {
			return ""
		}
		if nested, ok := summarizeJSONPayload(s, depth); ok {
			return nested
		}
		return s
	case map[string]any:
		return extractReadableJSONObject(v, depth)
	case []any:
		return extractReadableJSONArray(v, depth)
	default:
		return ""
	}
}

func nonEmptyScalarString(val any) string {
	s, ok := val.(string)
	if !ok {
		return ""
	}
	return strings.TrimSpace(s)
}

func clipNoticeHead(text string, limit int) string {
	if len(text) <= limit || limit <= 0 {
		return text
	}
	cut := limit
	for cut > 0 && !utf8.RuneStart(text[cut]) {
		cut--
	}
	return strings.TrimSpace(text[:cut]) + "…"
}

func clipNoticeTail(text string, limit int) string {
	if len(text) <= limit || limit <= 0 {
		return text
	}
	start := len(text) - limit
	for start < len(text) && !utf8.RuneStart(text[start]) {
		start++
	}
	return "…" + strings.TrimSpace(text[start:])
}
