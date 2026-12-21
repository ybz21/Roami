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

func TestRollMemoryFallbackBreaksDatedCurrentHeadingDeadlock(t *testing.T) {
	t.Parallel()
	s, project := fileStore(t)
	if _, err := s.Save("project", testConfig()); err != nil {
		t.Fatal(err)
	}

	// Build a ~65 KB team.md where every H2 section is dated AND matches memoryCurrentHeading
	// ("口径更正" / "协作机制"), which previously caused memoryHistory() to return empty and deadlock.
	var b strings.Builder
	b.WriteString("# 团队记忆\n\n")
	payload := strings.Repeat("核验口径记录。", 300) // ~6.3 KB per section
	dates := []string{
		"2026-11-01", "2026-11-02", "2026-11-03", "2026-11-04", "2026-11-05",
		"2026-11-06", "2026-11-07", "2026-11-08", "2026-11-09", "2026-11-10",
	}
	for i, d := range dates {
		heading := "口径更正"
		if i%2 == 1 {
			heading = "协作机制更正"
		}
		b.WriteString("## " + d + " " + heading + "\n\n")
		b.WriteString(payload + "\n\n")
	}
	original := b.String()
	if len(original) <= memoryArchiveThreshold || len(original) > maxMemory {
		t.Fatalf("unexpected fixture size: %d (threshold=%d, max=%d)", len(original), memoryArchiveThreshold, maxMemory)
	}
	if err := os.WriteFile(filepath.Join(project, bundleRoot, "memory/team.md"), []byte(original), 0600); err != nil {
		t.Fatal(err)
	}

	before := hashText([]byte(original))
	addition := "## 2026-12-21 新增结论\n\n" + strings.Repeat("最新验证结果。", 200)
	w, err := s.AppendMemoryOnce("project", "unblock-deadlock", addition, before)
	if err != nil {
		t.Fatalf("AppendMemoryOnce deadlocked on dated current headings: %v", err)
	}
	if len(w.ProjectFiles.TeamMemory) > maxMemory {
		t.Fatalf("rolled memory still exceeds maxMemory: %d", len(w.ProjectFiles.TeamMemory))
	}
	// The 3 most recent dated H2 sections and the new addition must be retained.
	for _, kept := range []string{"## 2026-11-08", "## 2026-11-09", "## 2026-11-10", addition} {
		if !strings.Contains(w.ProjectFiles.TeamMemory, kept) {
			t.Fatalf("expected %q to be retained in active team.md", kept)
		}
	}
	// The oldest dated H2 section must have been rolled into memory/archive/YYYY-MM.md.
	if strings.Contains(w.ProjectFiles.TeamMemory, "## 2026-11-01") {
		t.Fatalf("oldest dated section was not rolled out of team.md")
	}
	archive, err := os.ReadFile(filepath.Join(project, bundleRoot, "memory/archive", currentArchiveMonth()+".md"))
	if err != nil || !strings.Contains(string(archive), "## 2026-11-01 口径更正") {
		t.Fatalf("oldest dated section missing from archive: err=%v", err)
	}
	history, err := os.ReadFile(filepath.Join(project, bundleRoot, "memory/history", before+".md"))
	if err != nil || string(history) != original {
		t.Fatalf("prior history snapshot missing or altered: err=%v", err)
	}
}
