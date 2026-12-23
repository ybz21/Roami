package okr

import "bytes"

func appendedMemory(previous []byte, content string) []byte {
	if len(previous) == 0 {
		return []byte(content)
	}
	if content == "" {
		return bytes.Clone(previous)
	}
	separator := "\n\n"
	if bytes.HasSuffix(previous, []byte("\n\n")) {
		separator = ""
	} else if bytes.HasSuffix(previous, []byte("\n")) {
		separator = "\n"
	}
	return []byte(string(previous) + separator + content)
}

func (s *Store) AppendMemoryOnce(projectID, key, content, expectedSHA256 string, revision ...int64) (*Workspace, error) {
	if !validMemoryInput(content) || !validDigest(expectedSHA256) {
		return nil, ErrInvalid
	}
	digest, err := operationDigest(key, "memory_append", struct{ Content string }{content})
	if err != nil {
		return nil, err
	}
	root, close, err := s.operationRoot(projectID)
	if err != nil {
		return nil, err
	}
	defer close()
	op, err := s.readOperation(projectID, key, "memory_append", digest)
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
		result := appendedMemory(current, content)
		month := currentArchiveMonth()
		result, archive := rollMemory(result, len(result)-len(content), month)
		if archive == nil {
			month = ""
		}
		if len(result) > maxMemory {
			return nil, memoryCapacity(len(current), len(result))
		}
		op = &projectOperation{Key: key, Kind: "memory_append", RequestSHA256: digest, Intent: projectOperationIntent{MemoryProtocol: 1, Memory: &memoryAppendIntent{ArchiveMonth: month, Content: content, PreviousSHA256: expectedSHA256, ResultSHA256: hashText(result)}}}
		if err := s.prepareOperation(projectID, op); err != nil {
			return nil, err
		}
	}
	intent := op.Intent.Memory
	if intent == nil || !validMemoryInput(intent.Content) || !validDigest(intent.PreviousSHA256) || !validDigest(intent.ResultSHA256) {
		return nil, ErrInvalid
	}
	result := appendedMemory(current, intent.Content)
	var archive *memoryRoll
	if intent.ArchiveMonth != "" && hashText(current) == intent.PreviousSHA256 {
		result, archive = rollMemory(result, len(result)-len(intent.Content), intent.ArchiveMonth)
	}
	return s.applyMemoryOperation(root, target, projectID, op, current, intent.PreviousSHA256, intent.ResultSHA256, result, archive)
}
