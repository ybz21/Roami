package cron

import (
	"context"
	"strings"
	"testing"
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
}
