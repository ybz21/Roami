package activity

import (
	"bytes"
	"encoding/json"
	"os"
	"path/filepath"
	"testing"
)

func TestAIFootprintsPersistCountsOnly(t *testing.T) {
	dir := t.TempDir()
	store := NewAIFootprintStore(dir)
	store.Record("dialogue", 2)
	store.Record("task", 1)
	store.Record("unknown", 10)
	events, failed := NewAIFootprintStore(dir).Snapshot()
	if failed || len(events) != 2 || events[0].Dialogues != 2 || events[1].Tasks != 1 {
		t.Fatalf("unexpected persisted counts: %+v, failed=%v", events, failed)
	}
	var fields map[string]any
	raw, err := os.ReadFile(filepath.Join(dir, "ai-footprints.jsonl"))
	if err != nil {
		t.Fatal(err)
	}
	if err := json.Unmarshal(bytes.Split(raw, []byte("\n"))[0], &fields); err != nil {
		t.Fatal(err)
	}
	if len(fields) != 3 {
		t.Fatalf("unexpected stored fields: %v", fields)
	}
}

func TestAIFootprintsExposePersistenceFailure(t *testing.T) {
	store := NewAIFootprintStore(t.TempDir())
	store.file = filepath.Join(t.TempDir(), "missing", "counts")
	store.Record("task", 1)
	events, failed := store.Snapshot()
	if !failed || len(events) != 0 {
		t.Fatalf("events=%+v failed=%v", events, failed)
	}
}
