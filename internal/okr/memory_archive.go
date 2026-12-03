package okr

import (
	"bytes"
	"errors"
	"io"
	"io/fs"
	"os"
	"regexp"
	"time"
	"unicode/utf8"
)

const memoryArchiveThreshold = maxMemory * 4 / 5

var archiveMonth = regexp.MustCompile(`^[0-9]{4}-(0[1-9]|1[0-2])$`)

type memoryRoll struct {
	Month   string `json:"month"`
	History string `json:"history"`
}

func rollMemory(result []byte, oldestBytes int, month string) ([]byte, *memoryRoll) {
	if len(result) < memoryArchiveThreshold || !utf8.Valid(result) {
		return result, nil
	}
	target := maxMemory * 3 / 5
	cut, offset := 0, 0
	var fence byte
	for _, line := range bytes.SplitAfter(result, []byte("\n")) {
		offset += len(line)
		mark := bytes.TrimSpace(line)
		if bytes.HasPrefix(mark, []byte("```")) || bytes.HasPrefix(mark, []byte("~~~")) {
			if fence == 0 {
				fence = mark[0]
			} else if mark[0] == fence {
				fence = 0
			}
		}
		if len(mark) != 0 || fence != 0 || offset > oldestBytes || offset == len(result) {
			continue
		}
		cut = offset
		if len(result)-cut <= target {
			break
		}
	}
	if cut == 0 {
		return result, nil
	}
	return result[cut:], &memoryRoll{Month: month, History: string(result[:cut])}
}

func readMemoryArchive(root *os.Root, roll *memoryRoll) (string, []byte, error) {
	if roll == nil || !archiveMonth.MatchString(roll.Month) || roll.History == "" || !utf8.ValidString(roll.History) {
		return "", nil, ErrInvalid
	}
	name := "memory/archive/" + roll.Month + ".md"
	f, err := openNoFollowRead(root, name)
	if errors.Is(err, fs.ErrNotExist) {
		return name, nil, nil
	}
	if err != nil {
		return "", nil, err
	}
	defer f.Close()
	info, err := f.Stat()
	if err != nil {
		return "", nil, err
	}
	if !info.Mode().IsRegular() {
		return "", nil, ErrInvalid
	}
	body, err := io.ReadAll(f)
	return name, body, err
}

func archiveRecord(previous string, roll *memoryRoll) []byte {
	return []byte("<!-- team-memory:" + previous + ":" + hashText([]byte(roll.History)) + " -->\n" + roll.History + "\n\n")
}

func writeMemoryArchive(root *os.Root, previous string, roll *memoryRoll) error {
	if roll == nil {
		return nil
	}
	name, old, err := readMemoryArchive(root, roll)
	if err != nil {
		return err
	}
	record := archiveRecord(previous, roll)
	if bytes.Contains(old, record) {
		return nil
	}
	return atomicFile(root, name, append(old, record...))
}

func currentArchiveMonth() string { return time.Now().UTC().Format("2006-01") }
