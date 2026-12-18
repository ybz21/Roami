package okr

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io/fs"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestMemoryCanReturnToHistoricalContentsWithNewOperationKey(t *testing.T) {
	t.Parallel()
	for _, kind := range []string{"edit", "append"} {
		t.Run(kind, func(t *testing.T) {
			s, dir := fileStore(t)
			w, err := s.Save("project", testConfig())
			if err != nil {
				t.Fatal(err)
			}
			a, b := "first", "first\n\nsecond"
			w, err = s.WriteMemory("project", b, w.ProjectFiles.TeamMemorySha256)
			if err != nil {
				t.Fatal(err)
			}
			w, err = s.EditMemoryOnce("project", "remove-second", w.ProjectFiles.TeamMemorySha256, []MemoryEdit{{"\n\nsecond", ""}})
			if err != nil || w.ProjectFiles.TeamMemory != a {
				t.Fatal(w, err)
			}
			change := func(sha string) (*Workspace, error) {
				if kind == "edit" {
					return s.EditMemoryOnce("project", "restore-second", sha, []MemoryEdit{{a, b}})
				}
				return s.AppendMemoryOnce("project", "restore-second", "second", sha)
			}
			w, err = change(w.ProjectFiles.TeamMemorySha256)
			if err != nil {
				t.Fatal(err)
			}
			receipt := *w.ProjectFiles.OperationReceipt
			if disk, err := os.ReadFile(filepath.Join(dir, bundleRoot, "memory/team.md")); err != nil || string(disk) != b || w.ProjectFiles.TeamMemory != b {
				t.Fatal("return to historical content did not persist", string(disk), err)
			}
			w, err = change(w.ProjectFiles.TeamMemorySha256)
			if err != nil || w.ProjectFiles.TeamMemory != b || *w.ProjectFiles.OperationReceipt != receipt {
				t.Fatal("replay lost its original receipt", w, err)
			}
		})
	}
}

func TestPreparedMemoryRequiresEvidenceForItsOwnWrite(t *testing.T) {
	t.Parallel()
	for _, protocol := range []int{0, 1} {
		s, dir := fileStore(t)
		w, err := s.Save("project", testConfig())
		if err != nil {
			t.Fatal(err)
		}
		w, err = s.WriteMemory("project", "B", w.ProjectFiles.TeamMemorySha256)
		if err != nil {
			t.Fatal(err)
		}
		w, err = s.WriteMemory("project", "A", w.ProjectFiles.TeamMemorySha256)
		if err != nil {
			t.Fatal(err)
		}
		root, err := os.OpenRoot(filepath.Join(dir, bundleRoot))
		if err != nil {
			t.Fatal(err)
		}
		defer root.Close()
		edits := []MemoryEdit{{"A", "B"}}
		digest, _ := operationDigest("key", "memory_edit", struct{ Edits []MemoryEdit }{edits})
		intent := &memoryEditIntent{Result: "B", PreviousSHA256: hashText([]byte("A")), ResultSHA256: hashText([]byte("B"))}
		op := &projectOperation{Key: "key", Kind: "memory_edit", RequestSHA256: digest, Intent: projectOperationIntent{MemoryProtocol: protocol, MemoryEdit: intent}}
		if err := s.prepareOperation("project", op); err != nil {
			t.Fatal(err)
		}
		if protocol == 1 {
			// A crash before the replacement leaves a journal with the previous digest.
			pending := memoryWrite{op.Key, op.RequestSHA256, intent.PreviousSHA256, intent.ResultSHA256}
			if err := writeJSON(root, pendingMemoryWrite, pending); err != nil {
				t.Fatal(err)
			}
		}
		w, err = s.WriteMemory("project", "B", w.ProjectFiles.TeamMemorySha256)
		if err != nil {
			t.Fatal(err)
		}
		want := ErrOperationReconcile
		if protocol == 1 {
			want = ErrOperationExpired
		}
		if _, err := s.EditMemoryOnce("project", "key", w.ProjectFiles.TeamMemorySha256, edits); !errors.Is(err, want) {
			t.Fatalf("protocol %d: current and historical digests cannot prove the prepared write: %v", protocol, err)
		}
	}
}

func readOKRTestFile(t *testing.T, dir, name string) []byte {
	t.Helper()
	body, err := os.ReadFile(filepath.Join(dir, bundleRoot, name))
	if err != nil {
		t.Fatal(err)
	}
	return body
}

func TestOversizeSnapshotPreservesAllPublishedFiles(t *testing.T) {
	t.Parallel()
	s, dir := fileStore(t)
	w, err := s.Save("project", testConfig())
	if err != nil {
		t.Fatal(err)
	}
	files := append(projectionFiles[:len(projectionFiles):len(projectionFiles)], currentRevisionFile)
	originals := map[string][]byte{}
	for _, name := range files {
		originals[name] = readOKRTestFile(t, dir, name)
	}
	_, err = s.Observe("project", w.Revision, "users", "2026-11-02", 1, strings.Repeat("n", maxProjectJSON-250))
	if !errors.Is(err, ErrInvalid) {
		t.Fatal("snapshot must overflow before the observation export", err)
	}
	for _, name := range files {
		if got := readOKRTestFile(t, dir, name); !bytes.Equal(got, originals[name]) {
			t.Fatalf("failed publication changed %s (%d bytes)", name, len(got))
		}
	}
	if _, err := s.Observe("project", w.Revision, "users", "2026-11-02", 2, "valid retry"); err != nil {
		t.Fatal(err)
	}
}

func TestPublicationRecoversExportsAfterInterruptedPointerUpdate(t *testing.T) {
	t.Parallel()
	s, dir := fileStore(t)
	w, err := s.Save("project", testConfig())
	if err != nil {
		t.Fatal(err)
	}
	root, err := os.OpenRoot(filepath.Join(dir, bundleRoot))
	if err != nil {
		t.Fatal(err)
	}
	defer root.Close()
	oldPointer := readOKRTestFile(t, dir, currentRevisionFile)
	next := confirmedPointer{SchemaVersion: 1, Revision: w.Revision + 1, Snapshot: "state/confirmed-revisions/2-2026-1203-1200-next.json"}
	projections := [...][]byte{[]byte("{\"value\": 7}\n"), []byte("{\"id\": \"new\"}\n"), []byte{}}
	pending, err := stagePublication(root, next, projections)
	if err != nil {
		t.Fatal(err)
	}
	if err := writeJSON(root, publicationFile, pending); err != nil {
		t.Fatal(err)
	}
	if err := root.Remove(stagedOutput(currentRevisionFile, "next")); err != nil {
		t.Fatal(err)
	}
	if err := applyPublication(root, pending); !errors.Is(err, fs.ErrNotExist) {
		t.Fatal("expected pointer rename failure after updating the projections", err)
	}
	if got := readOKRTestFile(t, dir, projectionFiles[0]); !bytes.Equal(got, projections[0]) {
		t.Fatal("test did not reach the interrupted state")
	}
	recovered, err := s.Get("project")
	if err != nil || recovered.Revision != w.Revision {
		t.Fatal(recovered, err)
	}
	for _, name := range projectionFiles {
		if body := readOKRTestFile(t, dir, name); len(body) != 0 {
			t.Fatal("journal did not restore", name, string(body))
		}
	}
	if !bytes.Equal(oldPointer, readOKRTestFile(t, dir, currentRevisionFile)) {
		t.Fatal("uncommitted pointer changed")
	}
	if _, err := root.Lstat(publicationFile); !errors.Is(err, fs.ErrNotExist) {
		t.Fatal("journal was not cleared", err)
	}
}

func TestLegacySnapshotUpgradesToVerifiedEvidenceWithBoundedRetention(t *testing.T) {
	t.Parallel()
	s, dir := fileStore(t)
	w, err := s.Save("project", testConfig())
	if err != nil {
		t.Fatal(err)
	}
	w, err = s.Review("project", w.Revision, "review", "")
	if err != nil {
		t.Fatal(err)
	}
	review := w.Reviews[0]
	evidence, err := s.Evidence("project", review.ID)
	if err != nil {
		t.Fatal(err)
	}
	var legacyPointer confirmedPointer
	if err := json.Unmarshal(readOKRTestFile(t, dir, currentRevisionFile), &legacyPointer); err != nil {
		t.Fatal(err)
	}
	editJSON(t, filepath.Join(dir, bundleRoot, legacyPointer.Snapshot), func(v map[string]any) {
		delete(v, "evidenceSha256")
		v["evidence"] = map[string]Workspace{review.ID: *evidence}
	})
	name := filepath.Join(dir, bundleRoot, evidenceFile(review.ID))
	if err := os.Remove(name); err != nil {
		t.Fatal(err)
	}
	if legacy, err := s.Evidence("project", review.ID); err != nil || legacy.Revision != evidence.Revision {
		t.Fatal("legacy embedded evidence unavailable", legacy, err)
	}
	for range retainedRevisions + 1 {
		w, err = s.Observe("project", w.Revision, "users", "2026-11-02", 5, "")
		if err != nil {
			t.Fatal(err)
		}
	}
	if _, err := os.Stat(filepath.Join(dir, bundleRoot, legacyPointer.Snapshot)); !errors.Is(err, fs.ErrNotExist) {
		t.Fatal("old confirmed snapshot was retained", err)
	}
	entries, err := os.ReadDir(filepath.Join(dir, bundleRoot, confirmedRevisions))
	if err != nil || len(entries) != retainedRevisions {
		t.Fatal("unexpected retention", len(entries), err)
	}
	var current confirmedPointer
	if err := json.Unmarshal(readOKRTestFile(t, dir, currentRevisionFile), &current); err != nil {
		t.Fatal(err)
	}
	if body := readOKRTestFile(t, dir, current.Snapshot); bytes.Contains(body, []byte(`"evidence":`)) {
		t.Fatal("current snapshot still embeds evidence workspaces")
	}
	if actual, err := s.Evidence("project", review.ID); err != nil || actual.Revision != evidence.Revision {
		t.Fatal("retention lost referenced evidence", actual, err)
	}
	editJSON(t, name, func(v map[string]any) { v["updatedAt"] = "unexpected" })
	if _, err := s.Get("project"); err != nil {
		t.Fatal("GET should load only the confirmed evidence index", err)
	}
	if _, err := s.Evidence("project", review.ID); !errors.Is(err, ErrInvalid) {
		t.Fatal("same-revision evidence tampering was accepted", err)
	}
}

func TestCollectDueIsolatesProjectWithOversizedSnapshot(t *testing.T) {
	t.Parallel()
	s, corrupt := fileStore(t)
	healthy := t.TempDir()
	s.SetProjects(func() map[string]string { return map[string]string{"a-corrupt": corrupt, "z-healthy": healthy} })
	for _, projectID := range []string{"a-corrupt", "z-healthy"} {
		c := githubConfig()
		c.AutoCollect = true
		if _, err := s.Save(projectID, c); err != nil {
			t.Fatal(err)
		}
	}
	var pointer confirmedPointer
	if err := json.Unmarshal(readOKRTestFile(t, corrupt, currentRevisionFile), &pointer); err != nil {
		t.Fatal(err)
	}
	if err := os.Truncate(filepath.Join(corrupt, bundleRoot, pointer.Snapshot), maxProjectJSON+1); err != nil {
		t.Fatal(err)
	}
	calls := 0
	github := GitHub{Client: &http.Client{Transport: roundTrip(func(*http.Request) (*http.Response, error) {
		calls++
		return githubResponse(http.StatusOK, `{"id":42,"full_name":"owner/project","private":false,"stargazers_count":24,"forks_count":3}`), nil
	})}}
	if err := s.CollectDue(context.Background(), github, nil); !errors.Is(err, ErrInvalid) || !strings.Contains(err.Error(), "a-corrupt") {
		t.Fatal("corrupt project was not reported separately", err)
	}
	w, err := s.Get("z-healthy")
	if err != nil || calls != 1 || len(w.Observations) != 1 || w.Observations[0].Value != 24 {
		t.Fatal("healthy collection was blocked", calls, w, err)
	}
}

func TestFailedFirstSaveLeavesNoOKRBundle(t *testing.T) {
	t.Parallel()
	s, project := fileStore(t)
	rejected := errors.New("effective config rejected")
	if _, err := s.SaveValidated("project", testConfig(), func(*Config) error { return rejected }); !errors.Is(err, rejected) {
		t.Fatal(err)
	}
	if _, err := os.Stat(filepath.Join(project, bundleRoot)); !errors.Is(err, fs.ErrNotExist) {
		t.Fatal("failed save left an OKR bundle", err)
	}
	if _, err := s.Save("project", testConfig()); err != nil {
		t.Fatal("failed save prevented retry", err)
	}
}

func TestSaveRechecksRevisionAfterExternalValidation(t *testing.T) {
	t.Parallel()
	s, _ := fileStore(t)
	w, err := s.Save("project", testConfig())
	if err != nil {
		t.Fatal(err)
	}
	config := w.Config
	config.Objective = "Save with team validation"
	_, err = s.SaveValidated("project", config, func(*Config) error {
		_, err := s.Review("project", w.Revision, "Review while team is queried", "")
		return err
	})
	if !errors.Is(err, ErrConflict) {
		t.Fatal(err)
	}
	current, err := s.Get("project")
	if err != nil || current.Objective != w.Objective || len(current.Reviews) != 1 {
		t.Fatal(current, err)
	}
}

func TestReviewEvidenceDoesNotPushConfirmedSnapshotPastSizeLimit(t *testing.T) {
	t.Parallel()
	s, dir := fileStore(t)
	w, err := s.Save("project", testConfig())
	if err != nil {
		t.Fatal(err)
	}
	note := strings.Repeat("n", 4<<20)
	w, err = s.Observe("project", w.Revision, "users", "2026-11-02", 1, note)
	if err != nil {
		t.Fatal(err)
	}
	for range 8 {
		w, err = s.Review("project", w.Revision, "review", "")
		if err != nil {
			t.Fatal(err)
		}
	}
	totalEvidence := int64(0)
	for _, review := range w.Reviews {
		info, err := os.Stat(filepath.Join(dir, bundleRoot, evidenceFile(review.ID)))
		if err != nil {
			t.Fatal(err)
		}
		totalEvidence += info.Size()
	}
	if totalEvidence <= maxProjectJSON {
		t.Fatal("fixture did not cross the former embedded evidence limit", totalEvidence)
	}
	var current confirmedPointer
	if err := json.Unmarshal(readOKRTestFile(t, dir, currentRevisionFile), &current); err != nil {
		t.Fatal(err)
	}
	if info, err := os.Stat(filepath.Join(dir, bundleRoot, current.Snapshot)); err != nil || info.Size() >= 5<<20 {
		t.Fatal("current snapshot contains data beyond its current workspace and evidence index", info, err)
	}
}

func TestLegacyOversizedExportIsReplacedByConfirmedFacts(t *testing.T) {
	t.Parallel()
	s, dir := fileStore(t)
	w, err := s.Save("project", testConfig())
	if err != nil {
		t.Fatal(err)
	}
	legacyFile := filepath.Join(dir, bundleRoot, projectionFiles[0])
	if err := os.Truncate(legacyFile, maxProjectJSON+1); err != nil {
		t.Fatal(err)
	}
	w, err = s.Observe("project", w.Revision, "users", "2026-11-02", 2, "verified")
	if err != nil {
		t.Fatal(err)
	}
	var actual Observation
	body := readOKRTestFile(t, dir, projectionFiles[0])
	if err := json.Unmarshal(body, &actual); err != nil || actual != w.Observations[0] {
		t.Fatal("legacy export was not replaced", err)
	}
}

func TestLegacySnapshotReconcilesReboundProjectEvidence(t *testing.T) {
	t.Parallel()
	const originalID = "2026-1103-1155-3q0c"
	const reboundID = "2026-1204-0824-fd0y"
	s, dir := fileStore(t)
	s.SetProjects(func() map[string]string { return map[string]string{originalID: dir} })

	w, err := s.Save(originalID, testConfig())
	if err != nil {
		t.Fatal(err)
	}
	w, err = s.Review(originalID, w.Revision, "review for "+originalID, "keep tracking")
	if err != nil {
		t.Fatal(err)
	}
	review := w.Reviews[0]
	evidence, err := s.Evidence(originalID, review.ID)
	if err != nil {
		t.Fatal(err)
	}

	// Simulate a legacy snapshot whose project ID references were rewritten to reboundID
	// while the existing evidence/<reviewID>.json file on disk retains originalID.
	rawEvidence, err := json.Marshal(evidence)
	if err != nil {
		t.Fatal(err)
	}
	var reboundEvidence Workspace
	if err := json.Unmarshal(bytes.ReplaceAll(rawEvidence, []byte(originalID), []byte(reboundID)), &reboundEvidence); err != nil {
		t.Fatal(err)
	}

	var pointer confirmedPointer
	if err := json.Unmarshal(readOKRTestFile(t, dir, currentRevisionFile), &pointer); err != nil {
		t.Fatal(err)
	}
	editJSON(t, filepath.Join(dir, bundleRoot, pointer.Snapshot), func(v map[string]any) {
		delete(v, "evidenceSha256")
		ws := v["workspace"].(map[string]any)
		ws["projectId"] = reboundID
		v["evidence"] = map[string]Workspace{review.ID: reboundEvidence}
	})

	// Reading existing review evidence must succeed under originalID.
	gotEvidence, err := s.Evidence(originalID, review.ID)
	if err != nil || gotEvidence.Revision != evidence.Revision || gotEvidence.ProjectID != originalID {
		t.Fatalf("expected rebound legacy evidence to resolve, got %+v err=%v", gotEvidence, err)
	}

	// Writing a new metric observation must reconcile and upgrade the snapshot to evidenceSha256.
	rec, err := s.RecordMetric(originalID, RecordMetricRequest{
		MetricID: "users",
		Date:     "2026-11-03",
		Value:    15,
		Note:     "reconciled write",
	})
	if err != nil {
		t.Fatalf("RecordMetric blocked by rebound legacy evidence: %v", err)
	}
	if rec.Revision != w.Revision+1 {
		t.Fatalf("revision = %d, want %d", rec.Revision, w.Revision+1)
	}

	var current confirmedPointer
	if err := json.Unmarshal(readOKRTestFile(t, dir, currentRevisionFile), &current); err != nil {
		t.Fatal(err)
	}
	snapBody := readOKRTestFile(t, dir, current.Snapshot)
	if bytes.Contains(snapBody, []byte(`"evidence":`)) || !bytes.Contains(snapBody, []byte(`"evidenceSha256":`)) {
		t.Fatalf("expected upgraded evidenceSha256 snapshot, got %s", snapBody)
	}
}

func TestLegacySnapshotStillRejectsTamperedExistingEvidence(t *testing.T) {
	t.Parallel()
	const originalID = "2026-1103-1155-3q0c"
	const reboundID = "2026-1204-0824-fd0y"
	s, dir := fileStore(t)
	s.SetProjects(func() map[string]string { return map[string]string{originalID: dir} })

	w, err := s.Save(originalID, testConfig())
	if err != nil {
		t.Fatal(err)
	}
	w, err = s.Review(originalID, w.Revision, "review", "")
	if err != nil {
		t.Fatal(err)
	}
	review := w.Reviews[0]
	evidence, err := s.Evidence(originalID, review.ID)
	if err != nil {
		t.Fatal(err)
	}
	reboundEvidence := *evidence
	reboundEvidence.ProjectID = reboundID
	reboundEvidence.Objective = "tampered objective"

	var pointer confirmedPointer
	if err := json.Unmarshal(readOKRTestFile(t, dir, currentRevisionFile), &pointer); err != nil {
		t.Fatal(err)
	}
	editJSON(t, filepath.Join(dir, bundleRoot, pointer.Snapshot), func(v map[string]any) {
		delete(v, "evidenceSha256")
		v["evidence"] = map[string]Workspace{review.ID: reboundEvidence}
	})

	if _, err := s.RecordMetric(originalID, RecordMetricRequest{MetricID: "users", Date: "2026-11-03", Value: 15}); !errors.Is(err, ErrInvalid) {
		t.Fatalf("tampered evidence should fail with ErrInvalid, got %v", err)
	}
}
