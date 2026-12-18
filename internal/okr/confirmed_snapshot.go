package okr

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"log"
	"os"
	"path"
	"slices"
	"strconv"
	"strings"

	"github.com/ybz21/Roami/internal/id"
)

const (
	currentRevisionFile = "state/current.json"
	confirmedRevisions  = "state/confirmed-revisions"
	retainedRevisions   = 8
)

type confirmedPointer struct {
	SchemaVersion int    `json:"schemaVersion"`
	Revision      int64  `json:"revision"`
	Snapshot      string `json:"snapshot"`
}

type confirmedSnapshot struct {
	DashboardBundle  string            `json:"dashboardBundle,omitempty"`
	Workspace        Workspace         `json:"workspace"`
	EvidenceSHA256   map[string]string `json:"evidenceSha256"`
	ReferenceSources map[string]string `json:"referenceSources,omitempty"`
	legacyEvidence   map[string]Workspace
}

func (p confirmedPointer) valid() bool {
	return p.SchemaVersion == 1 && p.Revision > 0 && fs.ValidPath(p.Snapshot) && path.Dir(p.Snapshot) == confirmedRevisions
}

func loadSnapshot(root *os.Root) (*confirmedSnapshot, error) {
	for range retainedRevisions {
		var pointer confirmedPointer
		if err := decodeFile(root, currentRevisionFile, &pointer); err != nil {
			return nil, err
		}
		if !pointer.valid() {
			return nil, ErrInvalid
		}
		var stored struct {
			confirmedSnapshot
			Evidence map[string]Workspace `json:"evidence"`
		}
		err := decodeFile(root, pointer.Snapshot, &stored)
		if errors.Is(err, fs.ErrNotExist) {
			// Read-only consumers can race pruning after reading an old pointer.
			var current confirmedPointer
			if e := decodeFile(root, currentRevisionFile, &current); e == nil && current != pointer {
				continue
			}
			return nil, fmt.Errorf("%w: missing snapshot %s", ErrInvalid, pointer.Snapshot)
		}
		if err != nil {
			return nil, err
		}
		snapshot := &stored.confirmedSnapshot
		snapshot.legacyEvidence = stored.Evidence
		if snapshot.Workspace.Revision != pointer.Revision {
			return nil, ErrInvalid
		}
		if err := snapshot.validateEvidenceIndex(); err != nil {
			return nil, err
		}
		if err := validate(&snapshot.Workspace.Config); err != nil {
			return nil, err
		}
		return snapshot, nil
	}
	return nil, ErrConflict
}

func evidenceFile(reviewID string) string { return "evidence/" + reviewID + ".json" }

func (s *confirmedSnapshot) validateEvidenceIndex() error {
	legacy := s.legacyEvidence != nil
	if (s.EvidenceSHA256 == nil) != legacy {
		return ErrInvalid
	}
	if !legacy && len(s.EvidenceSHA256) != len(s.Workspace.Reviews) {
		return ErrInvalid
	}
	seen := make(map[string]bool, len(s.Workspace.Reviews))
	for _, review := range s.Workspace.Reviews {
		name := evidenceFile(review.ID)
		if review.ID == "" || !fs.ValidPath(name) || path.Dir(name) != "evidence" || strings.Contains(review.ID, "\\") ||
			seen[review.ID] || review.EvidenceRevision < 1 || review.EvidenceRevision >= s.Workspace.Revision ||
			(!legacy && !validDigest(s.EvidenceSHA256[review.ID])) {
			return ErrInvalid
		}
		if legacy {
			evidence, ok := s.legacyEvidence[review.ID]
			if !ok || evidence.Revision != review.EvidenceRevision {
				return ErrInvalid
			}
		}
		seen[review.ID] = true
	}
	return nil
}

func parseReviewEvidence(body []byte, review Review) (*Workspace, error) {
	var evidence Workspace
	if err := decodeProjectJSON(body, evidenceFile(review.ID), &evidence); err != nil {
		return nil, err
	}
	if evidence.Revision != review.EvidenceRevision || evidence.ProjectFiles != nil {
		return nil, ErrInvalid
	}
	return &evidence, nil
}

func (s *confirmedSnapshot) reviewEvidence(root *os.Root, review Review) (*Workspace, error) {
	if s.legacyEvidence != nil {
		evidence := s.legacyEvidence[review.ID]
		if _, err := verifiedEvidenceBytes(root, review, evidence); err != nil && !errors.Is(err, fs.ErrNotExist) {
			return nil, err
		}
		return &evidence, nil
	}
	name := evidenceFile(review.ID)
	body, err := readFile(root, name, maxProjectJSON)
	if err != nil {
		return nil, fmt.Errorf("%w: review evidence %s: %v", ErrInvalid, review.ID, err)
	}
	if hashText(body) != s.EvidenceSHA256[review.ID] {
		return nil, fmt.Errorf("%w: review evidence digest %s", ErrInvalid, review.ID)
	}
	return parseReviewEvidence(body, review)
}

type projectOutput struct {
	name string
	body []byte
}

func boundedJSON(value any) ([]byte, error) {
	body, err := json.Marshal(value)
	if err != nil {
		return nil, err
	}
	if len(body) >= maxProjectJSON {
		return nil, ErrInvalid
	}
	return append(body, '\n'), nil
}

func validRebindableProjectID(value string) bool {
	if len(value) < 8 || len(value) > 64 {
		return false
	}
	for i := 0; i < len(value); i++ {
		c := value[i]
		isAlphaNum := (c >= 'a' && c <= 'z') || (c >= 'A' && c <= 'Z') || (c >= '0' && c <= '9')
		if !isAlphaNum && c != '-' && c != '_' {
			return false
		}
	}
	return true
}

// evidenceMatchesReboundProject returns true when stored and expected bytes are identical,
// or differ strictly by a bijective project-ID rebinding across a migrated legacy snapshot.
func evidenceMatchesReboundProject(stored, evidence Workspace, actual, expected []byte) bool {
	if bytes.Equal(actual, expected) {
		return true
	}
	if stored.ProjectID == "" || evidence.ProjectID == "" || stored.ProjectID == evidence.ProjectID {
		return false
	}
	if !validRebindableProjectID(stored.ProjectID) || !validRebindableProjectID(evidence.ProjectID) {
		return false
	}
	oldID := []byte(stored.ProjectID)
	newID := []byte(evidence.ProjectID)
	if bytes.Contains(actual, newID) {
		return false
	}
	return bytes.Equal(bytes.ReplaceAll(actual, oldID, newID), expected)
}

func verifiedEvidenceBytes(root *os.Root, review Review, evidence Workspace) ([]byte, error) {
	body, err := readFile(root, evidenceFile(review.ID), maxProjectJSON)
	if err != nil {
		return nil, err
	}
	stored, err := parseReviewEvidence(body, review)
	if err != nil {
		return nil, err
	}
	actual, err := boundedJSON(stored)
	if err != nil {
		return nil, err
	}
	expected, err := boundedJSON(evidence)
	if err != nil || !evidenceMatchesReboundProject(*stored, evidence, actual, expected) {
		return nil, fmt.Errorf("%w: existing review evidence %s differs", ErrInvalid, review.ID)
	}
	return body, nil
}

func prepareReviewEvidence(root *os.Root, snapshot *confirmedSnapshot, additions map[string]Workspace) ([]projectOutput, error) {
	if snapshot.EvidenceSHA256 == nil {
		snapshot.EvidenceSHA256 = make(map[string]string, len(snapshot.Workspace.Reviews))
	}
	var outputs []projectOutput
	for _, review := range snapshot.Workspace.Reviews {
		if _, exists := snapshot.EvidenceSHA256[review.ID]; exists {
			continue
		}
		name := evidenceFile(review.ID)
		if review.ID == "" || !fs.ValidPath(name) || path.Dir(name) != "evidence" || strings.Contains(review.ID, "\\") {
			return nil, ErrInvalid
		}
		evidence, ok := additions[review.ID]
		if !ok {
			evidence = snapshot.legacyEvidence[review.ID]
		}
		if evidence.Revision != review.EvidenceRevision || evidence.ProjectFiles != nil {
			return nil, ErrInvalid
		}
		body, err := verifiedEvidenceBytes(root, review, evidence)
		if errors.Is(err, fs.ErrNotExist) {
			body, err = boundedJSON(evidence)
			if err == nil {
				outputs = append(outputs, projectOutput{name, body})
			}
		}
		if err != nil {
			return nil, err
		}
		snapshot.EvidenceSHA256[review.ID] = hashText(body)
	}
	snapshot.legacyEvidence = nil
	return outputs, snapshot.validateEvidenceIndex()
}

func pruneConfirmedRevisions(root *os.Root, pointer confirmedPointer) {
	dir, err := root.OpenRoot(confirmedRevisions)
	if err != nil {
		log.Printf("project OKR snapshot retention: %v", err)
		return
	}
	defer dir.Close()
	entries, err := fs.ReadDir(dir.FS(), ".")
	if err != nil {
		log.Printf("project OKR snapshot retention: %v", err)
		return
	}
	type historical struct {
		name     string
		revision int64
	}
	var history []historical
	for _, entry := range entries {
		name := entry.Name()
		version, suffix, _ := strings.Cut(strings.TrimSuffix(name, ".json"), "-")
		revision, err := strconv.ParseInt(version, 10, 64)
		if !entry.Type().IsRegular() || !strings.HasSuffix(name, ".json") || !id.Valid(suffix) || err != nil || name == path.Base(pointer.Snapshot) {
			continue
		}
		history = append(history, historical{name, revision})
	}
	slices.SortFunc(history, func(a, b historical) int {
		if a.revision == b.revision {
			return strings.Compare(b.name, a.name)
		}
		if a.revision > b.revision {
			return -1
		}
		return 1
	})
	kept := 1
	for _, previous := range history {
		if previous.revision < pointer.Revision && kept < retainedRevisions {
			kept++
			continue
		}
		if err := dir.Remove(previous.name); err != nil && !errors.Is(err, fs.ErrNotExist) {
			log.Printf("project OKR snapshot retention: %v", err)
		}
	}
}
