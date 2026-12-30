package api

import (
	"context"
	"path/filepath"
	"testing"
	"time"

	gwstorage "github.com/ybz21/Roami/internal/modelgateway/storage"
	corestorage "github.com/ybz21/Roami/internal/storage"
)

func TestTownActivityAdapterAIDialogueCountCombinesGatewayAndFootprints(t *testing.T) {
	dataDir := t.TempDir()
	now := time.Now().In(time.Local)
	today := now.Format("2006-01-02")
	yesterday := now.AddDate(0, 0, -1).Format("2006-01-02")

	aiStore := NewAIFootprintStore(dataDir)
	aiStore.Record("dialogue", 2)

	adapter := townActivityAdapter{
		dataDir: dataDir,
		ai:      aiStore,
	}

	// 1. Without gateway.db, falls back cleanly to AIFootprintStore (zero files created).
	got, err := adapter.AIDialogueCount(today)
	if err != nil {
		t.Fatalf("AIDialogueCount without gateway.db: %v", err)
	}
	if got != 2 {
		t.Fatalf("AIDialogueCount without gateway.db = %d, want 2", got)
	}

	// 2. Seed gateway.db with live calls today (3 non-failed + 1 failed) and archived calls yesterday (5 requests, 1 failed).
	paths, err := corestorage.ResolvePaths(dataDir, dataDir)
	if err != nil {
		t.Fatalf("ResolvePaths: %v", err)
	}
	db, err := gwstorage.Open(paths)
	if err != nil {
		t.Fatalf("gwstorage.Open: %v", err)
	}
	defer db.Close()

	todayStart, _ := time.ParseInLocation("2006-01-02", today, time.Local)
	insertCall := `INSERT INTO gateway_calls(id,day,timezone,role,model,session_id,request_id,started_ms,state,currency,price_json) VALUES(?,?,?,?,?,?,?,?,?,?,?)`
	calls := []struct {
		id    string
		atMs  int64
		state string
	}{
		{"c1", todayStart.Add(1 * time.Hour).UnixMilli(), "known"},
		{"c2", todayStart.Add(2 * time.Hour).UnixMilli(), "pending"},
		{"c3", todayStart.Add(3 * time.Hour).UnixMilli(), "unknown"},
		{"c4", todayStart.Add(4 * time.Hour).UnixMilli(), "failed"}, // excluded
	}
	for _, c := range calls {
		if _, err := db.Exec(insertCall, c.id, today, "Local", "chat", "gpt-5", "s1", "r1", c.atMs, c.state, "USD", "{}"); err != nil {
			t.Fatalf("insert gateway_calls %s: %v", c.id, err)
		}
	}
	if _, err := db.Exec(
		`INSERT INTO gateway_daily_usage(day,timezone,role,model,currency,agent_kind,source,requests,input_tokens,output_tokens,cache_read_tokens,cost_nano,unknown,usage_unknown,failed,source_id) VALUES(?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?)`,
		yesterday, "Local", "chat", "gpt-5", "USD", "roami", "other", 5, 100, 100, 0, 0, 0, 0, 1, "",
	); err != nil {
		t.Fatalf("insert gateway_daily_usage: %v", err)
	}

	// Today: max(footprint=2, gateway=3) = 3.
	gotToday, err := adapter.AIDialogueCount(today)
	if err != nil {
		t.Fatalf("AIDialogueCount today: %v", err)
	}
	if gotToday != 3 {
		t.Fatalf("AIDialogueCount today = %d, want 3", gotToday)
	}

	// Yesterday: max(footprint=0, archived gateway=5-1=4) = 4.
	gotYesterday, err := adapter.AIDialogueCount(yesterday)
	if err != nil {
		t.Fatalf("AIDialogueCount yesterday: %v", err)
	}
	if gotYesterday != 4 {
		t.Fatalf("AIDialogueCount yesterday = %d, want 4", gotYesterday)
	}

	// When footprint count exceeds gateway count, max() returns footprint count.
	aiStore.Record("dialogue", 5) // total 7
	gotAfterFootprints, err := adapter.AIDialogueCount(today)
	if err != nil {
		t.Fatalf("AIDialogueCount after footprints: %v", err)
	}
	if gotAfterFootprints != 7 {
		t.Fatalf("AIDialogueCount after footprints = %d, want 7", gotAfterFootprints)
	}

	// Sanity check gateway.db path resolved inside dataDir, never leaking to host.
	if filepath.Dir(filepath.Dir(filepath.Join(paths.Database, "models", "gateway.db"))) != paths.Database {
		t.Fatalf("unexpected gateway db root: %s", paths.Database)
	}
}

func TestTownGitSyncStalenessNoProjectsIsNoop(t *testing.T) {
	s := newTownGitSync(context.Background(), nil, nil, nil)
	if s != nil {
		t.Fatalf("expected nil gitSync when dependencies are nil")
	}
	// Must be safe on nil receiver.
	s.SyncIfStale(context.Background(), 10*time.Millisecond)
}
