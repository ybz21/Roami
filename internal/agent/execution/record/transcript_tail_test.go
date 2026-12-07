package record

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestReadTranscriptTailOnlyReturnsRecentAssistantText(t *testing.T) {
	path := filepath.Join(t.TempDir(), "transcript.jsonl")
	prefix := "assistant: old\n" + strings.Repeat("x", 260<<10) + "\n"
	suffix := "assistant: retained\ntool: hidden\nassistant: latest\n"
	data := prefix + suffix
	if err := os.WriteFile(path, []byte(data), 0600); err != nil {
		t.Fatal(err)
	}
	info, err := os.Stat(path)
	if err != nil {
		t.Fatal(err)
	}
	assistantText := func(line []byte) string {
		text, matched := strings.CutPrefix(string(line), "assistant: ")
		if !matched {
			return ""
		}
		return text
	}
	tail, err := ReadTranscriptTail(path, info, assistantText)
	if err != nil || tail.Start != int64(len(prefix)) || tail.End != int64(len(data)) ||
		tail.Text != "retained\n\nlatest" || tail.SHA256 != Hash(suffix) {
		t.Fatalf("unexpected tail: %+v, %v", tail, err)
	}
	if err = os.WriteFile(path, []byte(data+"unfinished"), 0600); err != nil {
		t.Fatal(err)
	}
	if _, err = ReadTranscriptTail(path, info, assistantText); err == nil {
		t.Fatal("changed file was accepted")
	}
	current, err := os.Stat(path)
	if err != nil {
		t.Fatal(err)
	}
	if _, err = ReadTranscriptTail(path, current, assistantText); err == nil {
		t.Fatal("partial record was accepted")
	}
}
