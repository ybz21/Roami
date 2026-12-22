package cron

import (
	"encoding/json"
	"fmt"
	"strings"
	"unicode/utf8"
)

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
	if summary, ok := summarizeJSONPayload(text); ok {
		return clipNoticeText(summary, artifactLimit)
	}
	var kept []string
	for _, rawLine := range strings.Split(text, "\n") {
		line := strings.TrimSpace(rawLine)
		if line == "" {
			continue
		}
		if summary, ok := summarizeJSONPayload(line); ok {
			if summary != "" {
				kept = append(kept, summary)
			}
			continue
		}
		if idx := strings.IndexByte(line, '{'); idx > 0 {
			if summary, ok := summarizeJSONPayload(strings.TrimSpace(line[idx:])); ok {
				prefix := strings.TrimRight(strings.TrimSpace(line[:idx]), ":- ")
				switch {
				case prefix != "" && summary != "":
					kept = append(kept, prefix+": "+summary)
				case summary != "":
					kept = append(kept, summary)
				case prefix != "":
					kept = append(kept, prefix)
				}
				continue
			}
		}
		kept = append(kept, line)
	}
	return clipNoticeText(strings.Join(kept, "\n"), artifactLimit)
}

func summarizeJSONPayload(raw string) (string, bool) {
	trimmed := strings.TrimSpace(raw)
	if len(trimmed) < 2 || (trimmed[0] != '{' && trimmed[0] != '[') {
		return "", false
	}
	var parsed any
	if err := json.Unmarshal([]byte(trimmed), &parsed); err != nil {
		return "", false
	}
	switch v := parsed.(type) {
	case map[string]any:
		return extractReadableJSONObject(v, 0), true
	case []any:
		return extractReadableJSONArray(v, 0), true
	default:
		return "", false
	}
}

func extractReadableJSONObject(obj map[string]any, depth int) string {
	if depth > 4 || len(obj) == 0 {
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
	if depth > 4 {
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
	switch v := val.(type) {
	case string:
		s := strings.TrimSpace(v)
		if s == "" {
			return ""
		}
		if nested, ok := summarizeJSONPayload(s); ok {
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

func clipNoticeText(text string, limit int) string {
	if len(text) <= limit || limit <= 0 {
		return text
	}
	// Trim cleanly at a UTF-8 rune boundary.
	cut := limit
	for cut > 0 && !utf8.RuneStart(text[cut]) {
		cut--
	}
	return strings.TrimSpace(text[:cut]) + "…"
}
