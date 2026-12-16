package okr

import (
	"errors"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
)

func TestFullMemoryRollsOlderParagraphsAndRetainsLatestDecision(t *testing.T) {
	t.Parallel()
	s, project := fileStore(t)
	w, err := s.Save("project", testConfig())
	if err != nil {
		t.Fatal(err)
	}
	current := "# 团队记忆\n\nCurrent: 只使用可核验回执。\n\n"
	recent := "## 当前决定\n\n最新决策：保留可核验的原始回执。"
	historical := "## 2026-10-01 执行记录\n\n"
	historical += strings.Repeat("旧", (maxMemory-len(current)-len(recent)-len(historical)-12)/3)
	original := current + historical + "\n\n" + recent
	// Model the bytes left by an installation before automatic rotation.
	if err := os.WriteFile(filepath.Join(project, bundleRoot, "memory/team.md"), []byte(original), 0600); err != nil {
		t.Fatal(err)
	}
	before := hashText([]byte(original))
	first := strings.Repeat("New verified fact. ", 100)
	second := "Another verified fact."
	var writers sync.WaitGroup
	results := make(chan error, 2)
	for key, content := range map[string]string{"one": first, "two": second} {
		writers.Add(1)
		go func() {
			defer writers.Done()
			_, err := s.AppendMemoryOnce("project", key, content, before)
			results <- err
		}()
	}
	writers.Wait()
	close(results)
	success, conflicts := 0, 0
	for err := range results {
		if err == nil {
			success++
		} else if errors.Is(err, ErrConflict) {
			conflicts++
		} else {
			t.Fatal(err)
		}
	}
	if success != 1 || conflicts != 1 {
		t.Fatal(success, conflicts)
	}
	w, err = s.Get("project")
	if err != nil || (w.ProjectFiles.TeamMemory != current+recent+"\n\n"+first && w.ProjectFiles.TeamMemory != current+recent+"\n\n"+second) {
		t.Fatalf("current decision or new fact lost: %v", err)
	}
	history, err := os.ReadFile(filepath.Join(project, bundleRoot, "memory/history", before+".md"))
	if err != nil || string(history) != original {
		t.Fatal("history lost original bytes", err)
	}
	archive, err := os.ReadFile(filepath.Join(project, bundleRoot, "memory/archive", currentArchiveMonth()+".md"))
	if err != nil || strings.Count(string(archive), "<!-- team-memory:") != 1 || !strings.Contains(string(archive), historical) {
		t.Fatal("archive lost old paragraph or wrote it twice", err)
	}
}

func TestMemoryArchiveAlreadyDurableWhenPreparedAppendRetries(t *testing.T) {
	t.Parallel()
	for _, name := range []string{"archive-first", "pending", "head-published"} {
		t.Run(name, func(t *testing.T) {
			s, project := fileStore(t)
			if _, err := s.Save("project", testConfig()); err != nil {
				t.Fatal(err)
			}
			previous := "## 2026-10-02 Historical evidence\n\n" + strings.Repeat("Historical evidence ", 3200)
			root, err := os.OpenRoot(filepath.Join(project, bundleRoot))
			if err != nil {
				t.Fatal(err)
			}
			defer root.Close()
			if err = atomicFile(root, "memory/team.md", []byte(previous)); err != nil {
				t.Fatal(err)
			}
			key, content, month := "interrupted", "Verified recent decision", "2026-11"
			before := hashText([]byte(previous))
			candidate := appendedMemory([]byte(previous), content)
			result, roll := rollMemory(candidate, len(candidate)-len(content), month)
			req, err := operationDigest(key, "memory_append", struct{ Content string }{content})
			if err != nil {
				t.Fatal(err)
			}
			op := &projectOperation{Key: key, Kind: "memory_append", RequestSHA256: req,
				Intent: projectOperationIntent{MemoryProtocol: 1, Memory: &memoryAppendIntent{
					Content: content, ArchiveMonth: month, PreviousSHA256: before, ResultSHA256: hashText(result),
				}}}
			if err = s.prepareOperation("project", op); err != nil {
				t.Fatal(err)
			}
			if err = writeMemoryArchive(root, before, roll); err != nil {
				t.Fatal(err)
			}
			expected := content
			if name != "archive-first" {
				if err := atomicFile(root, "memory/history/"+before+".md", []byte(previous)); err != nil {
					t.Fatal(err)
				}
				change := memoryWrite{key, req, before, hashText(result)}
				if err := writeJSON(root, pendingMemoryWrite, change); err != nil {
					t.Fatal(err)
				}
			}
			if name == "head-published" {
				if err := atomicFile(root, "memory/team.md", result); err != nil {
					t.Fatal(err)
				}
				// A subsequent writer must settle the receipt before moving the head again.
				w, err := s.AppendMemory("project", "Later decision", hashText(result))
				if err != nil {
					t.Fatal(err)
				}
				expected = w.ProjectFiles.TeamMemory
			}
			// Interruption after the durable archive must resume the same month and CAS.
			for range 2 {
				w, err := s.AppendMemoryOnce("project", key, content, before)
				if err != nil || w.ProjectFiles.TeamMemory != expected || w.ProjectFiles.OperationReceipt.Key != key {
					t.Fatal("append recovery did not finish", err)
				}
			}
			archive, err := os.ReadFile(filepath.Join(project, bundleRoot, "memory/archive", month+".md"))
			if err != nil || strings.Count(string(archive), previous) != 1 {
				t.Fatal("archived paragraph was duplicated or lost", err)
			}
		})
	}
}
