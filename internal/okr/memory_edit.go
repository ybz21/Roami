package okr

import (
	"sort"
	"strings"
	"unicode/utf8"
)

type MemoryEdit struct {
	OldText string `json:"oldText"`
	NewText string `json:"newText"`
}

func validMemoryEdits(edits []MemoryEdit) bool {
	if len(edits) == 0 || len(edits) > 16 {
		return false
	}
	size := 0
	for _, edit := range edits {
		size += len(edit.OldText) + len(edit.NewText)
		if edit.OldText == "" || edit.OldText == edit.NewText || size > maxMemory || !utf8.ValidString(edit.OldText) || !utf8.ValidString(edit.NewText) {
			return false
		}
	}
	return true
}

func editedMemory(current []byte, edits []MemoryEdit) ([]byte, []memoryRange, error) {
	if !validMemoryEdits(edits) || !utf8.Valid(current) {
		return nil, nil, ErrInvalid
	}
	type replacement struct {
		start, end int
		text       string
	}
	original := string(current)
	changes := make([]replacement, 0, len(edits))
	for _, edit := range edits {
		start := strings.Index(original, edit.OldText)
		if start < 0 || start != strings.LastIndex(original, edit.OldText) {
			return nil, nil, ErrConflict
		}
		changes = append(changes, replacement{start, start + len(edit.OldText), edit.NewText})
	}
	sort.Slice(changes, func(i, j int) bool { return changes[i].start < changes[j].start })
	for i := 1; i < len(changes); i++ {
		if changes[i].start < changes[i-1].end {
			return nil, nil, ErrConflict
		}
	}
	var result strings.Builder
	protected := make([]memoryRange, 0, len(changes))
	end := 0
	for _, change := range changes {
		result.WriteString(original[end:change.start])
		start := result.Len()
		result.WriteString(change.text)
		if change.text == "" {
			// A deletion can join the paragraphs on either side of the edit.
			protected = append(protected, memoryRange{start - 1, start + 1})
		} else {
			protected = append(protected, memoryRange{start, result.Len()})
		}
		end = change.end
	}
	result.WriteString(original[end:])
	return []byte(result.String()), protected, nil
}

func (s *Store) EditMemoryOnce(projectID, key, expectedSHA256 string, edits []MemoryEdit, revision ...int64) (*Workspace, error) {
	if !validDigest(expectedSHA256) || !validMemoryEdits(edits) {
		return nil, ErrInvalid
	}
	digest, err := operationDigest(key, "memory_edit", struct{ Edits []MemoryEdit }{edits})
	if err != nil {
		return nil, err
	}
	root, close, err := s.operationRoot(projectID)
	if err != nil {
		return nil, err
	}
	defer close()
	op, err := s.readOperation(projectID, key, "memory_edit", digest)
	if err != nil {
		return nil, err
	}
	if op != nil && op.Receipt != nil {
		return s.operationWorkspace(root, projectID, op.Receipt)
	}
	if op == nil {
		if err := checkMemoryRevision(root, revision); err != nil {
			return nil, err
		}
	}
	target, err := s.openMemoryTarget(projectID, root)
	if err != nil {
		return nil, err
	}
	defer target.Close()
	unlockMemory := s.lockMemoryTarget(projectID, target)
	defer unlockMemory()
	current, err := target.readCurrent(root)
	if err != nil {
		return nil, err
	}
	if err := settleMemoryWrite(root, hashText(current)); err != nil {
		return nil, err
	}
	if op == nil {
		if hashText(current) != expectedSHA256 {
			return nil, ErrConflict
		}
		result, protected, err := editedMemory(current, edits)
		if err != nil {
			return nil, err
		}
		result, archive := rollMemory(result, len(result), currentArchiveMonth(), protected...)
		if len(result) > maxMemory {
			return nil, memoryCapacity(len(current), len(result))
		}
		op = &projectOperation{Key: key, Kind: "memory_edit", RequestSHA256: digest, Intent: projectOperationIntent{MemoryProtocol: 1, MemoryEdit: &memoryEditIntent{Archive: archive, Result: string(result), PreviousSHA256: expectedSHA256, ResultSHA256: hashText(result)}}}
		if err := s.prepareOperation(projectID, op); err != nil {
			return nil, err
		}
	}
	intent := op.Intent.MemoryEdit
	if intent == nil || !validDigest(intent.PreviousSHA256) || !validDigest(intent.ResultSHA256) || len(intent.Result) > maxMemory || !utf8.ValidString(intent.Result) || hashText([]byte(intent.Result)) != intent.ResultSHA256 {
		return nil, ErrInvalid
	}
	return s.applyMemoryOperation(root, target, projectID, op, current, intent.PreviousSHA256, intent.ResultSHA256, []byte(intent.Result), intent.Archive)
}
