package output

import (
	"bytes"
	"encoding/json"
	"strings"
	"sync"
	"testing"
)

func TestTailBoundsSanitizesAndResets(t *testing.T) {
	tail := Tail{Limit: 5}
	n, err := tail.Write([]byte("abc"))
	if err != nil || n != 3 {
		t.Fatalf("Write(abc) = (%d, %v), want (3, nil)", n, err)
	}
	if got := tail.String(); got != "abc" {
		t.Fatalf("String() = %q, want %q", got, "abc")
	}

	n, err = tail.Write([]byte("defgh"))
	if err != nil || n != 5 {
		t.Fatalf("Write(defgh) = (%d, %v), want (5, nil)", n, err)
	}
	if got := tail.String(); got != "defgh" {
		t.Fatalf("String() after overflow = %q, want %q", got, "defgh")
	}

	tail.Reset()
	if got := tail.String(); got != "" {
		t.Fatalf("String() after Reset = %q, want empty", got)
	}

	// Slicing a 3-byte UTF-8 rune mid-sequence must produce valid UTF-8 with replacement char.
	utf8Tail := Tail{Limit: 4}
	_, _ = utf8Tail.Write([]byte("你好")) // 6 bytes; last 4 bytes start mid-rune.
	if got := utf8Tail.String(); got != "\uFFFD好" {
		t.Fatalf("String() with sliced UTF-8 = %q, want %q", got, "\uFFFD好")
	}
}

func TestTailConcurrentAccess(t *testing.T) {
	tail := Tail{Limit: 64}
	var wg sync.WaitGroup
	for i := 0; i < 8; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for j := 0; j < 50; j++ {
				_, _ = tail.Write([]byte("0123456789abcdef"))
				_ = tail.String()
				if j%25 == 0 {
					tail.Reset()
				}
			}
		}()
	}
	wg.Wait()
}

func TestTruncateByRuneCount(t *testing.T) {
	tests := []struct {
		name string
		in   string
		n    int
		want string
	}{
		{name: "shorter than limit", in: "hello", n: 10, want: "hello"},
		{name: "exact limit", in: "hello", n: 5, want: "hello"},
		{name: "ascii truncated", in: "abcdef", n: 3, want: "abc"},
		{name: "multibyte runes", in: "你好世界！", n: 2, want: "你好"},
		{name: "zero limit", in: "abc", n: 0, want: ""},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			if got := Truncate(tc.in, tc.n); got != tc.want {
				t.Fatalf("Truncate(%q, %d) = %q, want %q", tc.in, tc.n, got, tc.want)
			}
		})
	}
}

func TestStreamSplitsChunksAndPreservesUnicodeSeparators(t *testing.T) {
	var lines []string
	stream := NewStream("", func(s *Stream, line []byte) {
		lines = append(lines, string(line))
		var ev NativeEvent
		if err := json.Unmarshal(line, &ev); err != nil {
			s.Invalid = true
			return
		}
		if ev.SessionID != "" {
			s.Bind(ev.SessionID)
		}
		if ev.Part.Text != "" {
			_, _ = s.Text.Write([]byte(ev.Part.Text))
		}
		if ev.Type == "done" {
			s.Complete = true
		}
	})

	if stream.Text.Limit != 32000 {
		t.Fatalf("NewStream Text.Limit = %d, want 32000", stream.Text.Limit)
	}

	line1 := "{\"type\":\"chunk\",\"sessionID\":\"sess-1\",\"part\":{\"text\":\"line\\u2028and\\u2029data\"}}"
	line2 := "{\"type\":\"done\",\"sessionID\":\"sess-1\",\"part\":{\"text\":\"!\"}}"
	payload := "   \n" + line1 + "\n\t \n" + line2

	// Feed in small irregular chunks, leaving line2 without trailing LF until Finish.
	for i := 0; i < len(payload); i += 7 {
		end := i + 7
		if end > len(payload) {
			end = len(payload)
		}
		n, err := stream.Write([]byte(payload[i:end]))
		if err != nil || n != end-i {
			t.Fatalf("Write chunk [%d:%d] = (%d, %v)", i, end, n, err)
		}
	}
	if len(lines) != 1 {
		t.Fatalf("lines before Finish = %d, want 1", len(lines))
	}

	stream.Finish()
	if len(lines) != 2 {
		t.Fatalf("lines after Finish = %d, want 2", len(lines))
	}
	if lines[0] != line1 || lines[1] != line2 {
		t.Fatalf("lines = %q, want [%q %q]", lines, line1, line2)
	}
	if err := stream.Validate(); err != nil {
		t.Fatalf("Validate() = %v, want nil", err)
	}
	if got := stream.Text.String(); got != "line\u2028and\u2029data!" {
		t.Fatalf("Text = %q, want unicode separators preserved", got)
	}
}

func TestStreamRejectsOversizedLinesAndPending(t *testing.T) {
	const maxLine = 4 * 1024 * 1024

	t.Run("oversized terminated line", func(t *testing.T) {
		var consumed []string
		stream := NewStream("prov-1", func(_ *Stream, line []byte) {
			consumed = append(consumed, string(line))
		})
		oversized := append(bytes.Repeat([]byte("a"), maxLine+1), '\n')
		if _, err := stream.Write(oversized); err != nil {
			t.Fatalf("Write() error = %v", err)
		}
		if !stream.Invalid {
			t.Fatalf("Invalid = false after >4MiB line, want true")
		}
		if len(consumed) != 0 {
			t.Fatalf("oversized line should not invoke consume, got %d calls", len(consumed))
		}
		_, _ = stream.Write([]byte("ok\n"))
		if len(consumed) != 1 || consumed[0] != "ok" {
			t.Fatalf("subsequent line after oversized line = %q, want [ok]", consumed)
		}
	})

	t.Run("oversized unterminated pending buffer", func(t *testing.T) {
		called := false
		stream := NewStream("prov-1", func(_ *Stream, _ []byte) { called = true })
		oversized := bytes.Repeat([]byte("b"), maxLine+1)
		if _, err := stream.Write(oversized); err != nil {
			t.Fatalf("Write() error = %v", err)
		}
		if !stream.Invalid {
			t.Fatalf("Invalid = false after >4MiB pending, want true")
		}
		stream.Finish()
		if called {
			t.Fatalf("consume should not be called after pending was discarded")
		}
	})
}

func TestStreamBindAndValidate(t *testing.T) {
	t.Run("bind rules", func(t *testing.T) {
		cases := []struct {
			name        string
			initial     string
			bindID      string
			wantInvalid bool
			wantProv    string
		}{
			{name: "bind empty stream", initial: "", bindID: "sess-1", wantInvalid: false, wantProv: "sess-1"},
			{name: "rebind identical", initial: "sess-1", bindID: "sess-1", wantInvalid: false, wantProv: "sess-1"},
			{name: "rebind conflicting", initial: "sess-1", bindID: "sess-2", wantInvalid: true, wantProv: "sess-1"},
			{name: "empty id", initial: "", bindID: "", wantInvalid: true, wantProv: ""},
			{name: "too long id", initial: "", bindID: strings.Repeat("x", 301), wantInvalid: true, wantProv: ""},
			{name: "nul byte", initial: "", bindID: "a\x00b", wantInvalid: true, wantProv: ""},
			{name: "carriage return", initial: "", bindID: "a\rb", wantInvalid: true, wantProv: ""},
			{name: "newline", initial: "", bindID: "a\nb", wantInvalid: true, wantProv: ""},
		}
		for _, tc := range cases {
			t.Run(tc.name, func(t *testing.T) {
				stream := NewStream(tc.initial, func(*Stream, []byte) {})
				stream.Bind(tc.bindID)
				if stream.Invalid != tc.wantInvalid || stream.Provider != tc.wantProv {
					t.Fatalf("Bind(%q) -> Invalid=%v Provider=%q, want Invalid=%v Provider=%q",
						tc.bindID, stream.Invalid, stream.Provider, tc.wantInvalid, tc.wantProv)
				}
			})
		}
	})

	t.Run("validate outcomes", func(t *testing.T) {
		valid := func() *Stream {
			s := NewStream("prov-1", func(*Stream, []byte) {})
			s.Complete = true
			_, _ = s.Text.Write([]byte("final answer"))
			return s
		}

		if err := valid().Validate(); err != nil {
			t.Fatalf("valid stream Validate() = %v, want nil", err)
		}

		invalid := valid()
		invalid.Invalid = true
		if err := invalid.Validate(); err == nil || err.Error() != "INVALID_EXECUTOR_EVENT_STREAM" {
			t.Fatalf("invalid stream Validate() = %v, want INVALID_EXECUTOR_EVENT_STREAM", err)
		}

		unbound := valid()
		unbound.Provider = ""
		if err := unbound.Validate(); err == nil || err.Error() != "INVALID_EXECUTOR_EVENT_STREAM" {
			t.Fatalf("unbound stream Validate() = %v, want INVALID_EXECUTOR_EVENT_STREAM", err)
		}

		failed := valid()
		failed.Failed = true
		if err := failed.Validate(); err == nil || err.Error() != "EXECUTOR_REPORTED_FAILURE" {
			t.Fatalf("failed stream Validate() = %v, want EXECUTOR_REPORTED_FAILURE", err)
		}

		incomplete := valid()
		incomplete.Complete = false
		if err := incomplete.Validate(); err == nil || err.Error() != "EXECUTOR_COMPLETION_UNCONFIRMED" {
			t.Fatalf("incomplete stream Validate() = %v, want EXECUTOR_COMPLETION_UNCONFIRMED", err)
		}

		activeTools := valid()
		activeTools.ActiveTools = true
		if err := activeTools.Validate(); err == nil || err.Error() != "EXECUTOR_COMPLETION_UNCONFIRMED" {
			t.Fatalf("activeTools stream Validate() = %v, want EXECUTOR_COMPLETION_UNCONFIRMED", err)
		}

		blankText := valid()
		blankText.Text.Reset()
		_, _ = blankText.Text.Write([]byte("  \n\t "))
		if err := blankText.Validate(); err == nil || err.Error() != "EXECUTOR_COMPLETION_UNCONFIRMED" {
			t.Fatalf("blankText stream Validate() = %v, want EXECUTOR_COMPLETION_UNCONFIRMED", err)
		}
	})
}

func TestNativeEventJSONEnvelope(t *testing.T) {
	raw := `{
		"type": "message_end",
		"id": "evt-1",
		"sessionID": "sess-42",
		"toolCallId": "tool-7",
		"aborted": true,
		"part": {"text": "hello", "reason": "stop"},
		"message": {"role": "assistant", "stopReason": "end_turn", "content": [{"type":"text","text":"hello"}]}
	}`
	var ev NativeEvent
	if err := json.Unmarshal([]byte(raw), &ev); err != nil {
		t.Fatalf("json.Unmarshal() error = %v", err)
	}
	if ev.Type != "message_end" || ev.ID != "evt-1" || ev.SessionID != "sess-42" || ev.ToolID != "tool-7" {
		t.Fatalf("unexpected envelope fields: %+v", ev)
	}
	if ev.Aborted == nil || !*ev.Aborted {
		t.Fatalf("Aborted = %v, want true", ev.Aborted)
	}
	if ev.Part.Text != "hello" || ev.Part.Reason != "stop" {
		t.Fatalf("unexpected Part: %+v", ev.Part)
	}
	if ev.Message.Role != "assistant" || ev.Message.StopReason != "end_turn" || len(ev.Message.Content) == 0 {
		t.Fatalf("unexpected Message: %+v", ev.Message)
	}
}
