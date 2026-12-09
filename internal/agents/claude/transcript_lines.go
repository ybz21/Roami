package claude

import (
	"bufio"
	"bytes"
	"errors"
	"io"
	"os"
)

var errPartialTranscriptLine = errors.New("incomplete Claude transcript line")

// Keep a bound on each JSONL record and retain its newline for byte-exact digests.
func transcriptLines(reader io.Reader) *bufio.Scanner {
	scanner := bufio.NewScanner(reader)
	scanner.Buffer(make([]byte, 64<<10), 64<<20)
	scanner.Split(func(data []byte, atEOF bool) (int, []byte, error) {
		if end := bytes.IndexByte(data, '\n'); end >= 0 {
			return end + 1, data[:end+1], nil
		}
		if atEOF && len(data) != 0 {
			return 0, nil, errPartialTranscriptLine
		}
		return 0, nil, nil
	})
	return scanner
}

func stableClaudeTranscript(path string, file *os.File, original os.FileInfo) bool {
	after, err := file.Stat()
	current, pathErr := os.Lstat(path)
	return err == nil && pathErr == nil && sameClaudeInputFile(original, after) &&
		sameClaudeInputFile(original, current) && current.Mode().IsRegular() && current.Mode().Perm()&0022 == 0
}
