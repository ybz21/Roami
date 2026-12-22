package okr

import (
	"bytes"
	"errors"
	"io/fs"
	"os"
	"unicode/utf8"
)

const pendingMemoryWrite = "memory/operations/pending.json"

func validMemoryInput(content string) bool {
	return len(content) <= maxMemory && utf8.ValidString(content)
}

// An admitted receipt can reconcile independently of later configuration revisions.
func checkMemoryRevision(root *os.Root, revision []int64) error {
	if len(revision) == 0 {
		return nil
	}
	if len(revision) != 1 || revision[0] < 0 {
		return ErrInvalid
	}
	snapshot, err := loadSnapshot(root)
	if err != nil {
		return err
	}
	if snapshot.Workspace.Revision != revision[0] {
		return ErrConflict
	}
	return nil
}

type memoryWrite struct {
	Key            string `json:"key"`
	RequestSHA256  string `json:"requestSha256"`
	PreviousSHA256 string `json:"previousSha256"`
	ResultSHA256   string `json:"resultSha256"`
}

func (m memoryWrite) proofName() string {
	return hashText([]byte(m.Key)) + ".json"
}

// Settle the interrupted rename before another writer can reuse either digest.
func settleMemoryWrite(root *os.Root, currentSHA256 string) error {
	var pending memoryWrite
	if err := decodeFile(root, pendingMemoryWrite, &pending); err != nil {
		if errors.Is(err, fs.ErrNotExist) {
			return nil
		}
		return err
	}
	if pending.Key == "" || !validDigest(pending.RequestSHA256) || !validDigest(pending.PreviousSHA256) || !validDigest(pending.ResultSHA256) {
		return ErrInvalid
	}
	dir, err := root.OpenRoot("memory/operations")
	if err != nil {
		return err
	}
	defer dir.Close()
	switch currentSHA256 {
	case pending.ResultSHA256:
		return renameInDir(dir, "pending.json", pending.proofName())
	case pending.PreviousSHA256:
		if err := renameInDir(dir, "pending.json", ".aborted"); err != nil {
			return err
		}
		_ = dir.Remove(".aborted")
		return nil
	default:
		return ErrOperationReconcile
	}
}

func (s *Store) applyMemoryOperation(root *os.Root, target *memoryTarget, projectID string, op *projectOperation, current []byte, previousSHA256, resultSHA256 string, result []byte, archive *memoryRoll) (*Workspace, error) {
	change := memoryWrite{op.Key, op.RequestSHA256, previousSHA256, resultSHA256}
	proof := "memory/operations/" + change.proofName()
	var applied memoryWrite
	err := decodeFile(root, proof, &applied)
	switch {
	case err == nil:
		if applied != change {
			return nil, ErrOperationReconcile
		}
	case errors.Is(err, fs.ErrNotExist):
		if op.Intent.MemoryProtocol != 1 {
			return nil, ErrOperationReconcile
		}
		if hashText(current) != previousSHA256 {
			return nil, s.expireOperation(projectID, op)
		}
		if len(result) > maxMemory || !utf8.Valid(result) || hashText(result) != resultSHA256 {
			return nil, ErrOperationReconcile
		}
		if !target.activeTeam && !bytes.Equal(current, result) {
			if err := atomicFile(root, "memory/history/"+previousSHA256+".md", current); err != nil {
				return nil, err
			}
		}
		if err := target.writeArchive(previousSHA256, archive); err != nil {
			return nil, err
		}
		if err := writeJSON(root, pendingMemoryWrite, change); err != nil {
			return nil, err
		}
		if !bytes.Equal(current, result) {
			if err := target.writeMemory(result); err != nil {
				return nil, err
			}
		}
		if err := settleMemoryWrite(root, resultSHA256); err != nil {
			return nil, err
		}
	default:
		return nil, err
	}
	w, err := s.finishOperation(root, projectID, op)
	if err == nil {
		_ = root.Remove(proof)
	}
	return w, err
}
