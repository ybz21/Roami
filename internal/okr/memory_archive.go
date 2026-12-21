package okr

import (
	"bytes"
	"errors"
	"io"
	"io/fs"
	"os"
	"regexp"
	"strings"
	"time"
	"unicode/utf8"
)

const memoryArchiveThreshold = maxMemory * 4 / 5

var archiveMonth = regexp.MustCompile(`^[0-9]{4}-(0[1-9]|1[0-2])$`)

type memoryRoll struct {
	Month   string `json:"month"`
	History string `json:"history"`
}

type memoryRange struct{ start, end int }

var (
	memoryDatedEntry     = regexp.MustCompile(`^(?:[-*+] +)?(?:\*\*)?20[0-9]{2}[-/][0-9]{2}[-/][0-9]{2}(?:[^0-9]|$)`)
	memoryHistoryHeading = regexp.MustCompile(`(?i)^(history|archive|historical records)(?:\s|[：:]|$)|^(历史|归档|旧记录|过往记录)`)
	memoryCurrentHeading = regexp.MustCompile(`(?i)^(?:20[0-9]{2}[-/][0-9]{2}[-/][0-9]{2}(?:\*\*)?\s+)?(?:current(?:\s|[：:]|$)|active rules(?:\s|[：:]|$)|当前|现行|长期规则|长期职责|长期约定|协作机制|口径更正|未决)`)
)

// Unmarked sections can contain active rules and are kept in the current document.
func memoryHistory(content []byte) []memoryRange {
	var history []memoryRange
	start, offset, historyLevel, currentLevel := 0, 0, 0, 0
	archivable, boundary := false, true
	var fence byte
	fenceLength := 0
	closeSection := func(end int) {
		if archivable && end > start {
			history = append(history, memoryRange{start, end})
		}
		start = end
	}
	for _, line := range bytes.SplitAfter(content, []byte("\n")) {
		mark := bytes.TrimSpace(line)
		position := offset
		offset += len(line)
		if len(mark) > 0 && (mark[0] == '`' || mark[0] == '~') {
			count := len(mark) - len(bytes.TrimLeft(mark, string(mark[0])))
			if fence == 0 && count >= 3 {
				fence, fenceLength = mark[0], count
				boundary = false
				continue
			}
			if mark[0] == fence && count >= fenceLength && len(mark) == count {
				fence = 0
				continue
			}
		}
		if fence != 0 {
			continue
		}
		text := string(mark)
		title := strings.TrimLeft(text, "#")
		level := len(text) - len(title)
		atHeading := level >= 1 && level <= 6 && strings.HasPrefix(title, " ") && len(line) > 0 && line[0] == '#'
		if atHeading {
			closeSection(position)
			title = strings.TrimSpace(title)
			if level <= currentLevel {
				currentLevel = 0
			}
			if level <= historyLevel {
				historyLevel = 0
			}
			if memoryCurrentHeading.MatchString(title) {
				currentLevel = level
			}
			if memoryHistoryHeading.MatchString(title) && currentLevel == 0 {
				historyLevel = level
				start = offset
			}
			archivable = currentLevel == 0 && (historyLevel != 0 || memoryDatedEntry.MatchString(title))
		} else if boundary {
			entry := strings.TrimLeft(text, "-*+ ")
			if memoryCurrentHeading.MatchString(entry) {
				closeSection(position)
				archivable = false
			} else if currentLevel == 0 && memoryDatedEntry.MatchString(entry) {
				closeSection(position)
				archivable = true
			}
		}
		boundary = len(mark) == 0
	}
	closeSection(len(content))
	return history
}

// Capacity-first fallback when dated H2 sections match memoryCurrentHeading and
// block normal rolling (archives rather than deletes). Returns all dated H2
// sections except the 3 most recent ones.
func memoryDatedH2Fallback(content []byte) []memoryRange {
	var sections []memoryRange
	start, offset := 0, 0
	inDatedH2 := false
	var fence byte
	fenceLength := 0
	closeSection := func(end int) {
		if inDatedH2 && end > start {
			sections = append(sections, memoryRange{start, end})
		}
		inDatedH2 = false
	}
	for _, line := range bytes.SplitAfter(content, []byte("\n")) {
		mark := bytes.TrimSpace(line)
		position := offset
		offset += len(line)
		if len(mark) > 0 && (mark[0] == '`' || mark[0] == '~') {
			count := len(mark) - len(bytes.TrimLeft(mark, string(mark[0])))
			if fence == 0 && count >= 3 {
				fence, fenceLength = mark[0], count
				continue
			}
			if mark[0] == fence && count >= fenceLength && len(mark) == count {
				fence = 0
				continue
			}
		}
		if fence != 0 {
			continue
		}
		text := string(mark)
		title := strings.TrimLeft(text, "#")
		level := len(text) - len(title)
		atHeading := level >= 1 && level <= 6 && strings.HasPrefix(title, " ") && len(line) > 0 && line[0] == '#'
		if atHeading && level <= 2 {
			closeSection(position)
			if level == 2 && memoryDatedEntry.MatchString(strings.TrimSpace(title)) {
				start = position
				inDatedH2 = true
			}
		}
	}
	closeSection(len(content))
	if len(sections) <= 3 {
		return nil
	}
	return sections[:len(sections)-3]
}

func rollMemoryRanges(result []byte, candidates []memoryRange, target int, protected []memoryRange) ([]byte, []byte, []memoryRange) {
	var current, archived bytes.Buffer
	var removed []memoryRange
	keptFrom, released := 0, 0
	for _, entry := range candidates {
		// Keep the latest section when this write supplies no later content.
		if entry.end == len(result) {
			break
		}
		touched := false
		for _, edit := range protected {
			if edit.start < entry.end && edit.end > entry.start {
				touched = true
				break
			}
		}
		if touched {
			continue
		}
		current.Write(result[keptFrom:entry.start])
		archived.Write(result[entry.start:entry.end])
		removed = append(removed, entry)
		keptFrom = entry.end
		released += entry.end - entry.start
		if len(result)-released <= target {
			break
		}
	}
	if archived.Len() == 0 {
		return result, nil, nil
	}
	current.Write(result[keptFrom:])
	return current.Bytes(), archived.Bytes(), removed
}

func shiftProtectedRanges(protected, removed []memoryRange) []memoryRange {
	if len(protected) == 0 || len(removed) == 0 {
		return protected
	}
	shifted := make([]memoryRange, len(protected))
	for i, p := range protected {
		delta := 0
		for _, r := range removed {
			if r.end <= p.start {
				delta += r.end - r.start
			}
		}
		shifted[i] = memoryRange{p.start - delta, p.end - delta}
	}
	return shifted
}

func rollMemory(result []byte, oldestBytes int, month string, protected ...memoryRange) ([]byte, *memoryRoll) {
	if len(result) < memoryArchiveThreshold || !utf8.Valid(result) || oldestBytes <= 0 {
		return result, nil
	}
	target := maxMemory * 3 / 5
	next, archived, removed := rollMemoryRanges(result, memoryHistory(result[:oldestBytes]), target, protected)
	if len(archived) == 0 || len(next) > maxMemory {
		nextOldest := oldestBytes - len(archived)
		if nextOldest > 0 {
			nextProtected := shiftProtectedRanges(protected, removed)
			fallbackNext, fallbackArchived, _ := rollMemoryRanges(next, memoryDatedH2Fallback(next[:nextOldest]), target, nextProtected)
			if len(fallbackArchived) > 0 {
				next = fallbackNext
				archived = append(archived, fallbackArchived...)
			}
		}
	}
	if len(archived) == 0 {
		return result, nil
	}
	return next, &memoryRoll{Month: month, History: string(archived)}
}

func readMemoryArchiveIn(root *os.Root, archiveDir string, roll *memoryRoll) (string, []byte, error) {
	if roll == nil || !archiveMonth.MatchString(roll.Month) || roll.History == "" || !utf8.ValidString(roll.History) {
		return "", nil, ErrInvalid
	}
	name := archiveDir + "/" + roll.Month + ".md"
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
	return writeMemoryArchiveIn(root, "memory/archive", previous, roll)
}

func writeMemoryArchiveIn(root *os.Root, archiveDir, previous string, roll *memoryRoll) error {
	if roll == nil {
		return nil
	}
	name, old, err := readMemoryArchiveIn(root, archiveDir, roll)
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
