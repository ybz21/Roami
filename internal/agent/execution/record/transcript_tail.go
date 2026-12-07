package record

import (
	"bytes"
	"fmt"
	"os"
	"strings"

	"github.com/ybz21/Roami/internal/agent/execution/output"
)

type TranscriptTail struct {
	SHA256 string `json:"sha256"`
	Start  int64  `json:"start"`
	End    int64  `json:"end"`
	Text   string `json:"text"`
}

func ReadTranscriptTail(path string, info os.FileInfo, assistantText func([]byte) string) (TranscriptTail, error) {
	unavailable := fmt.Errorf("ROLLOVER_TRANSCRIPT_UNAVAILABLE")
	if info == nil || info.Size() == 0 {
		return TranscriptTail{}, unavailable
	}
	file, err := os.Open(path)
	if err != nil {
		return TranscriptTail{}, unavailable
	}
	defer file.Close()
	opened, err := file.Stat()
	if err != nil || !os.SameFile(info, opened) {
		return TranscriptTail{}, unavailable
	}
	end := info.Size()
	start := max(int64(0), end-(256<<10))
	data := make([]byte, end-start)
	if _, err := file.ReadAt(data, start); err != nil || data[len(data)-1] != '\n' {
		return TranscriptTail{}, unavailable
	}
	if start > 0 {
		cut := bytes.IndexByte(data, '\n') + 1
		start += int64(cut)
		data = data[cut:]
	}
	current, err := os.Lstat(path)
	if err != nil || !os.SameFile(info, current) || current.Size() != end || !current.ModTime().Equal(info.ModTime()) {
		return TranscriptTail{}, unavailable
	}
	lines := bytes.Split(data, []byte{'\n'})
	var excerpts []string
	for i := len(lines) - 1; i >= 0 && len(excerpts) < 6; i-- {
		if text := strings.TrimSpace(assistantText(lines[i])); text != "" {
			excerpts = append(excerpts, output.Truncate(text, 550))
		}
	}
	if len(excerpts) == 0 {
		return TranscriptTail{}, unavailable
	}
	for i, j := 0, len(excerpts)-1; i < j; i, j = i+1, j-1 {
		excerpts[i], excerpts[j] = excerpts[j], excerpts[i]
	}
	return TranscriptTail{SHA256: Hash(string(data)), Start: start, End: end, Text: strings.Join(excerpts, "\n\n")}, nil
}
