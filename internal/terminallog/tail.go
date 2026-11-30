package terminallog

import (
	"bytes"
	"fmt"
	"io"
	"os"
)

const maxTailBytes = 16 << 20

// OpenSegment opens a regular log, leaving unknown directory entries alone.
func OpenSegment(path string) (*os.File, error) {
	st, err := os.Lstat(path)
	if err != nil {
		return nil, err
	}
	if !st.Mode().IsRegular() {
		return nil, fmt.Errorf("terminal log is not a regular file")
	}
	return os.Open(path)
}

// Tail reads the most recent lines across both segments, including the current
// partial line. Backward reads avoid loading a legacy multi-GB file into memory.
func Tail(path string, lines int) ([]byte, error) {
	if lines <= 0 {
		return nil, fmt.Errorf("line count must be positive")
	}
	current, err := OpenSegment(path)
	if err != nil && !os.IsNotExist(err) {
		return nil, err
	}
	if current != nil {
		defer current.Close()
	}
	previous, err := OpenSegment(path + ".1")
	if err != nil && current == nil {
		return nil, err
	}
	if previous != nil {
		defer previous.Close()
	}

	var newest, older []byte
	var currentInfo os.FileInfo
	if current != nil {
		currentInfo, err = current.Stat()
		if err != nil {
			return nil, err
		}
		newest, lines, err = readSuffix(current, currentInfo, lines, maxTailBytes)
		if err != nil || lines == 0 || len(newest) == maxTailBytes {
			return newest, err
		}
	}
	if previous != nil {
		info, err := previous.Stat()
		if err != nil {
			return nil, err
		}
		// During rotation both names can briefly refer to the same inode.
		// An archive newer than the current fd belongs to a later rotation.
		if currentInfo == nil || (!os.SameFile(info, currentInfo) && !info.ModTime().After(currentInfo.ModTime())) {
			older, _, err = readSuffix(previous, info, lines, maxTailBytes-len(newest))
			if err != nil {
				return nil, err
			}
		}
	}
	return append(older, newest...), nil
}

func readSuffix(file *os.File, info os.FileInfo, lines, limit int) ([]byte, int, error) {
	if !info.Mode().IsRegular() {
		return nil, 0, fmt.Errorf("terminal log is not a regular file")
	}
	end := info.Size()
	start := end
	minOffset := max(0, end-int64(limit))
	block := make([]byte, min(32<<10, end-minOffset))
	for start > minOffset && lines > 0 {
		n := min(int64(len(block)), start-minOffset)
		start -= n
		if _, err := file.ReadAt(block[:n], start); err != nil {
			return nil, 0, err
		}
		part := block[:n]
		for lines > 0 {
			i := bytes.LastIndexByte(part, '\n')
			if i < 0 {
				break
			}
			lines--
			if lines == 0 {
				start += int64(i + 1)
			}
			part = part[:i]
		}
	}
	b, err := io.ReadAll(io.NewSectionReader(file, start, end-start))
	return b, lines, err
}
