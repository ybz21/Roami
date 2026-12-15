package okr

import (
	"errors"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"sync"
	"testing"
)

func TestMemoryEditKeepsHistoryAndDoesNotRepeatAfterNewKnowledge(t *testing.T) {
	t.Parallel()
	s, project := fileStore(t)
	w, err := s.Save("project", testConfig())
	if err != nil {
		t.Fatal(err)
	}
	original := "# Team\r\nCurrent: old rule\r\nUnrelated verified fact.\n"
	w, err = s.WriteMemory("project", original, w.ProjectFiles.TeamMemorySha256)
	if err != nil {
		t.Fatal(err)
	}
	before := w.ProjectFiles.TeamMemorySha256
	edits := []MemoryEdit{{"old rule", "new rule"}, {"# Team", "# Current team"}}
	w, err = s.EditMemoryOnce("project", "rule-edit-1", before, edits)
	if err != nil {
		t.Fatal(err)
	}
	want := "# Current team\r\nCurrent: new rule\r\nUnrelated verified fact.\n"
	if w.ProjectFiles.TeamMemory != want || w.ProjectFiles.OperationReceipt.Kind != "memory_edit" || w.ProjectFiles.OperationReceipt.PreviousSHA256 != before || w.ProjectFiles.OperationReceipt.ResultSHA256 != hashText([]byte(want)) {
		t.Fatal("edit lost bytes or its real receipt", w.ProjectFiles)
	}
	receipt := *w.ProjectFiles.OperationReceipt
	prior, err := os.ReadFile(filepath.Join(project, bundleRoot, "memory/history", before+".md"))
	if err != nil || string(prior) != original {
		t.Fatal("original memory not retained", err)
	}
	w, err = s.AppendMemory("project", "Later verified fact.", w.ProjectFiles.TeamMemorySha256)
	if err != nil {
		t.Fatal(err)
	}
	newer := w.ProjectFiles.TeamMemory
	w, err = s.EditMemoryOnce("project", "rule-edit-1", w.ProjectFiles.TeamMemorySha256, edits)
	if err != nil || w.ProjectFiles.TeamMemory != newer || !reflect.DeepEqual(*w.ProjectFiles.OperationReceipt, receipt) {
		t.Fatal("replay changed later knowledge or the original receipt", err)
	}
	if _, err := s.EditMemoryOnce("project", "rule-edit-1", before, []MemoryEdit{{"old rule", "different"}}); !errors.Is(err, ErrConflict) {
		t.Fatal("same operation key accepted a different edit", err)
	}
}

func TestMemoryEditRejectsTheWholeBatchBeforeAnyWrite(t *testing.T) {
	t.Parallel()
	for name, edits := range map[string][]MemoryEdit{
		"missing":   {{"current", "changed"}, {"missing", "new"}},
		"ambiguous": {{"aa", "new"}},
		"overlap":   {{"current", "changed"}, {"urrent", "new"}},
		"empty":     {{"", "new"}},
		"no-change": {{"current", "current"}},
		"oversized": {{"current", strings.Repeat("x", maxMemory)}},
		"invalid":   {{"current", string([]byte{0xff})}},
	} {
		t.Run(name, func(t *testing.T) {
			s, project := fileStore(t)
			w, err := s.Save("project", testConfig())
			if err != nil {
				t.Fatal(err)
			}
			original := "current\naaa\nuntouched"
			w, err = s.WriteMemory("project", original, w.ProjectFiles.TeamMemorySha256)
			if err != nil {
				t.Fatal(err)
			}
			if _, err := s.EditMemoryOnce("project", "invalid-batch", w.ProjectFiles.TeamMemorySha256, edits); err == nil {
				t.Fatal("invalid batch succeeded")
			}
			body, err := os.ReadFile(filepath.Join(project, bundleRoot, "memory/team.md"))
			if err != nil || string(body) != original {
				t.Fatal("failed batch changed current memory", err)
			}
			var count int
			if err := s.db.QueryRow("SELECT count(*) FROM project_operations WHERE operation_key='invalid-batch'").Scan(&count); err != nil || count != 0 {
				t.Fatal("invalid batch prepared an operation", count, err)
			}
		})
	}
}

func TestMemoryEditConcurrentCASAcceptsOnlyOneWriter(t *testing.T) {
	t.Parallel()
	s, _ := fileStore(t)
	w, err := s.Save("project", testConfig())
	if err != nil {
		t.Fatal(err)
	}
	w, err = s.WriteMemory("project", "current rule", w.ProjectFiles.TeamMemorySha256)
	if err != nil {
		t.Fatal(err)
	}
	sha := w.ProjectFiles.TeamMemorySha256
	errorsFound := make(chan error, 2)
	var writers sync.WaitGroup
	for _, key := range []string{"edit-a", "edit-b"} {
		writers.Add(1)
		go func(key string) {
			defer writers.Done()
			_, err := s.EditMemoryOnce("project", key, sha, []MemoryEdit{{"current rule", key}})
			errorsFound <- err
		}(key)
	}
	writers.Wait()
	close(errorsFound)
	passed, conflicts := 0, 0
	for err := range errorsFound {
		if err == nil {
			passed++
		} else if errors.Is(err, ErrConflict) {
			conflicts++
		} else {
			t.Fatal(err)
		}
	}
	if passed != 1 || conflicts != 1 {
		t.Fatal(passed, conflicts)
	}
}

func TestMemoryEditPreparedRecoveryDoesNotRollBackLaterAppend(t *testing.T) {
	t.Parallel()
	s, project := fileStore(t)
	w, err := s.Save("project", testConfig())
	if err != nil {
		t.Fatal(err)
	}
	w, err = s.WriteMemory("project", "old rule", w.ProjectFiles.TeamMemorySha256)
	if err != nil {
		t.Fatal(err)
	}
	edits := []MemoryEdit{{"old rule", "new rule"}}
	digest, _ := operationDigest("recover-edit", "memory_edit", struct{ Edits []MemoryEdit }{edits})
	intent := &memoryEditIntent{Result: "new rule", PreviousSHA256: w.ProjectFiles.TeamMemorySha256, ResultSHA256: hashText([]byte("new rule"))}
	op := &projectOperation{Key: "recover-edit", Kind: "memory_edit", RequestSHA256: digest, Intent: projectOperationIntent{MemoryProtocol: 1, MemoryEdit: intent}}
	if err := s.prepareOperation("project", op); err != nil {
		t.Fatal(err)
	}
	root, err := os.OpenRoot(filepath.Join(project, bundleRoot))
	if err != nil {
		t.Fatal(err)
	}
	defer root.Close()
	if err := atomicFile(root, "memory/history/"+intent.PreviousSHA256+".md", []byte("old rule")); err != nil {
		t.Fatal(err)
	}
	if err := writeJSON(root, pendingMemoryWrite, memoryWrite{op.Key, op.RequestSHA256, intent.PreviousSHA256, intent.ResultSHA256}); err != nil {
		t.Fatal(err)
	}
	if err := atomicFile(root, "memory/team.md", []byte(intent.Result)); err != nil {
		t.Fatal(err)
	}
	w, err = s.AppendMemory("project", "Later fact", intent.ResultSHA256)
	if err != nil {
		t.Fatal(err)
	}
	current := w.ProjectFiles.TeamMemory
	w, err = s.EditMemoryOnce("project", "recover-edit", intent.PreviousSHA256, edits)
	if err != nil || w.ProjectFiles.TeamMemory != current || w.ProjectFiles.OperationReceipt.ResultSHA256 != intent.ResultSHA256 {
		t.Fatal("recovery lost subsequent knowledge", err)
	}
}

func TestMemoryEditRollRetainsUpdatedCurrentRulesAndEditedHistoricalSection(t *testing.T) {
	t.Parallel()
	s, project := fileStore(t)
	if _, err := s.Save("project", testConfig()); err != nil {
		t.Fatal(err)
	}
	current := "# Team\n\nCurrent: old rule.\n\n"
	historical := "## 2026-10-02 Execution log\n\n" + strings.Repeat("Archived evidence. ", 2700) + "\n\n"
	corrected := "## 2026-10-03 Evidence caption\n\nPreviously attributed to Bob.\n\n"
	recent := "## Latest decision\n\nContinue with the same provider."
	previous := current + historical + corrected + recent
	if err := os.WriteFile(filepath.Join(project, bundleRoot, "memory/team.md"), []byte(previous), 0600); err != nil {
		t.Fatal(err)
	}
	before := hashText([]byte(previous))
	newRule := "new rule. " + strings.Repeat("Retained requirement. ", 72)
	if len(previous) >= memoryArchiveThreshold || len(previous)+len(newRule)-len("old rule") < memoryArchiveThreshold {
		t.Fatal("fixture must cross the archive threshold through the edit")
	}
	edits := []MemoryEdit{{"old rule", newRule}, {"Previously attributed to Bob.", "Verified by Alice."}}
	w, err := s.EditMemoryOnce("project", "correct-current-rule", before, edits)
	expected := strings.Replace(current, "old rule", newRule, 1) +
		strings.Replace(corrected, "Previously attributed to Bob.", "Verified by Alice.", 1) + recent
	if err != nil || w.ProjectFiles.TeamMemory != expected {
		t.Fatalf("edited paragraphs were lost on rotation: %v", err)
	}
	receipt := *w.ProjectFiles.OperationReceipt
	w, err = s.AppendMemoryOnce("project", "append-later-decision", "Retain the confirmed outcome.", w.ProjectFiles.TeamMemorySha256)
	if err != nil {
		t.Fatal(err)
	}
	later := w.ProjectFiles.TeamMemory
	w, err = s.EditMemoryOnce("project", "correct-current-rule", before, edits)
	if err != nil || w.ProjectFiles.TeamMemory != later || !reflect.DeepEqual(*w.ProjectFiles.OperationReceipt, receipt) {
		t.Fatalf("retry changed the archive or a later decision: %v", err)
	}
	archive, err := os.ReadFile(filepath.Join(project, bundleRoot, "memory/archive", currentArchiveMonth()+".md"))
	if err != nil || strings.Count(string(archive), historical) != 1 ||
		strings.Contains(string(archive), "new rule") || strings.Contains(string(archive), "Verified by Alice.") {
		t.Fatalf("wrong sections archived: %v", err)
	}
}
