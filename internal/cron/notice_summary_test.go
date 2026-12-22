package cron

import (
	"context"
	"strings"
	"testing"
	"unicode/utf8"
)

func TestCronFailureInboxBodySummarizesRawJSON(t *testing.T) {
	t.Run("extracts readable message and strips internal IDs from JSON output", func(t *testing.T) {
		s := openTest(t, t.TempDir())
		rawJSON := `{"projectId":"proj-123","conversationId":"conv-456","sessionId":"sess-789","error":{"code":"UPSTREAM_TIMEOUT","message":"model gateway timed out"}}`
		job, err := s.AddOrUpdate(Config{
			Name:    "json-error-job",
			Cron:    "0 0 * * *",
			Action:  "exec",
			Command: "printf '%s' '" + rawJSON + "'; exit 1",
			Workdir: t.TempDir(),
			Notify:  true,
		}, WriteOptions{})
		if err != nil {
			t.Fatal(err)
		}
		run, err := s.RunNow(context.Background(), job.Name)
		if err != nil || run.OK {
			t.Fatalf("expected failed run, got %+v %v", run, err)
		}
		// Full raw output stays preserved in run history.
		if run.Output != rawJSON {
			t.Fatalf("run output should preserve raw JSON, got %q", run.Output)
		}
		var body string
		if err := s.db.QueryRow("SELECT body FROM plugin_notifications WHERE source='roam.web' AND type='cron.error' AND title=?", job.Name).Scan(&body); err != nil {
			t.Fatal(err)
		}
		if body != "UPSTREAM_TIMEOUT: model gateway timed out" {
			t.Fatalf("unexpected inbox body: %q", body)
		}
		for _, leaked := range []string{"projectId", "conversationId", "sessionId", "{"} {
			if strings.Contains(body, leaked) {
				t.Fatalf("inbox body leaked raw JSON token %q: %q", leaked, body)
			}
		}
	})

	t.Run("falls back to exit code when JSON only contains internal IDs", func(t *testing.T) {
		s := openTest(t, t.TempDir())
		rawJSON := `{"projectId":"proj-123","conversationId":"conv-456","turnId":"turn-789"}`
		job, err := s.AddOrUpdate(Config{
			Name:    "json-ids-only-job",
			Cron:    "0 0 * * *",
			Action:  "exec",
			Command: "printf '%s' '" + rawJSON + "'; exit 2",
			Workdir: t.TempDir(),
			Notify:  true,
		}, WriteOptions{})
		if err != nil {
			t.Fatal(err)
		}
		run, err := s.RunNow(context.Background(), job.Name)
		if err != nil || run.OK {
			t.Fatalf("expected failed run, got %+v %v", run, err)
		}
		var body string
		if err := s.db.QueryRow("SELECT body FROM plugin_notifications WHERE source='roam.web' AND type='cron.error' AND title=?", job.Name).Scan(&body); err != nil {
			t.Fatal(err)
		}
		if body != "exit code 2" {
			t.Fatalf("expected exit code fallback, got %q", body)
		}
	})

	t.Run("extracts readable reason from prefixed error JSON and multiline output", func(t *testing.T) {
		exitOne := 1
		body := notificationBody(Run{
			OK:    false,
			Exit:  &exitOne,
			Error: `dispatch failed: {"projectId":"p1","conversationId":"c1","reason":"quota exceeded"}`,
		}, "")
		if body != "dispatch failed: quota exceeded" {
			t.Fatalf("unexpected error summary: %q", body)
		}

		multiline := notificationBody(Run{
			OK:     false,
			Exit:   &exitOne,
			Output: "step 1 ok\n{\"projectId\":\"p1\",\"conversationId\":\"c1\"}\n{\"status\":\"failed\",\"message\":\"connection refused\"}",
		}, "")
		if multiline != "step 1 ok\nconnection refused" {
			t.Fatalf("unexpected multiline summary: %q", multiline)
		}
	})

	t.Run("handles prefixed multiline pretty JSON", func(t *testing.T) {
		exitOne := 1
		pretty := "http 502: {\n  \"projectId\": \"p1\",\n  \"conversationId\": \"c1\",\n  \"error\": {\n    \"code\": \"BAD_GATEWAY\",\n    \"message\": \"upstream reset\"\n  }\n}"
		body := notificationBody(Run{OK: false, Exit: &exitOne, Output: pretty}, "")
		if body != "http 502: BAD_GATEWAY: upstream reset" {
			t.Fatalf("unexpected pretty JSON summary: %q", body)
		}
	})

	t.Run("handles nested JSON strings and respects recursion depth", func(t *testing.T) {
		exitOne := 1
		nested := `{"projectId":"p1","error":"{\"detail\":\"{\\\"message\\\":\\\"disk full\\\"}\"}"}`
		body := notificationBody(Run{OK: false, Exit: &exitOne, Output: nested}, "")
		if body != "disk full" {
			t.Fatalf("unexpected nested JSON summary: %q", body)
		}

		deep := `{"error":"{\"error\":\"{\\\"error\\\":\\\"{\\\\\\\"error\\\\\\\":\\\\\\\"{\\\\\\\\\\\\\\\"message\\\\\\\\\\\\\\\":\\\\\\\\\\\\\\\"too deep\\\\\\\\\\\\\\\"}\\\\\\\"}\\\"}\"}"}`
		deepBody := notificationBody(Run{OK: false, Exit: &exitOne, Output: deep}, "")
		if deepBody != "exit code 1" {
			t.Fatalf("expected depth-capped fallback to exit code, got %q", deepBody)
		}
	})

	t.Run("handles empty text, plain text, and preserves tail on long UTF-8 logs", func(t *testing.T) {
		if got := notificationBody(Run{OK: true}, ""); got != "" {
			t.Fatalf("expected empty body for ok run without output, got %q", got)
		}
		if got := notificationBody(Run{OK: false}, ""); got != "run failed" {
			t.Fatalf("expected generic failure fallback, got %q", got)
		}
		if got := notificationBody(Run{OK: false, Output: "plain failure reason"}, ""); got != "plain failure reason" {
			t.Fatalf("plain text should stay intact, got %q", got)
		}

		// Long non-JSON UTF-8 log: tail clipping must keep the trailing ERROR line and stay valid UTF-8.
		prefix := strings.Repeat("日志信息-", 200)
		longLog := prefix + "\nERROR: final root cause"
		exitOne := 1
		got := notificationBody(Run{OK: false, Exit: &exitOne, Output: longLog}, "")
		if !strings.HasPrefix(got, "…") {
			t.Fatalf("expected tail-clipped prefix ellipsis, got %q", got)
		}
		if !strings.HasSuffix(got, "ERROR: final root cause") {
			t.Fatalf("tail clipping dropped trailing error line: %q", got)
		}
		if !utf8.ValidString(got) {
			t.Fatalf("tail clipping produced invalid UTF-8: %q", got)
		}
		if len(got) > artifactLimit+len("…") {
			t.Fatalf("tail-clipped body exceeded bound: %d > %d", len(got), artifactLimit+len("…"))
		}
	})
}
