package hostmonitor

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestTieredHistoryDownsamplingAndDiskBudget(t *testing.T) {
	dir := t.TempDir()
	base := time.Date(2026, 12, 22, 10, 0, 0, 0, time.UTC)

	// Simulate 48 hours of 1-minute coarse points plus 15 minutes of 3-second fine points.
	coarseSt := coarseHistoryStore{Version: historyStoreVersion, LastPruneDay: "2026-12-22"}
	start48h := base.Add(-48 * time.Hour)
	for i := 0; i < 2880; i++ {
		ts := start48h.Add(time.Duration(i) * time.Minute)
		coarseSt.Coarse = append(coarseSt.Coarse, toCompact(HistoryDot{
			T:    ts.Unix(),
			CPU:  float64(i%80) + 10.3,
			Mem:  55.4,
			Swap: 62.1,
			GPU:  12.5,
			Rx:   1800000,
			Tx:   118000,
		}))
	}
	fineSt := fineHistoryStore{Version: historyStoreVersion, LastPruneDay: "2026-12-22", LastCoarseFlush: base.Unix()}
	start15m := base.Add(-15 * time.Minute)
	for i := 0; i < 300; i++ {
		ts := start15m.Add(time.Duration(i) * 3 * time.Second)
		fineSt.Fine = append(fineSt.Fine, toCompact(HistoryDot{
			T:    ts.Unix(),
			CPU:  24.8,
			Mem:  52.1,
			Swap: 61.8,
			GPU:  0,
			Rx:   2100000,
			Tx:   240000,
		}))
	}

	fineBytes, err := saveFineStore(dir, &fineSt)
	if err != nil {
		t.Fatalf("saveFineStore: %v", err)
	}
	coarseBytes, err := saveCoarseStore(dir, &coarseSt, fineBytes)
	if err != nil {
		t.Fatalf("saveCoarseStore: %v", err)
	}
	totalBytes := fineBytes + coarseBytes
	if totalBytes == 0 || totalBytes >= historyMaxDiskBytes {
		t.Fatalf("combined history size %d bytes out of budget (limit %d)", totalBytes, historyMaxDiskBytes)
	}

	// Verify all supported ranges + invalid range fallback.
	if h := queryHistory(dir, "15m", base); h.Range != "15m" || len(h.Points) != 300 {
		t.Fatalf("15m query got range=%q len=%d", h.Range, len(h.Points))
	}
	if h := queryHistory(dir, "1h", base); h.Range != "1h" || len(h.Points) < 55 || len(h.Points) > 65 {
		t.Fatalf("1h query got len=%d", len(h.Points))
	}
	if h := queryHistory(dir, "6h", base); h.Range != "6h" || len(h.Points) < 355 || len(h.Points) > 365 {
		t.Fatalf("6h query got len=%d", len(h.Points))
	}
	if h := queryHistory(dir, "24h", base); h.Range != "24h" || len(h.Points) < 1435 || len(h.Points) > 1445 {
		t.Fatalf("24h query got len=%d", len(h.Points))
	}
	if h := queryHistory(dir, "48h", base); h.Range != "48h" || len(h.Points) < 2800 || len(h.Points) > 2882 {
		t.Fatalf("48h query got len=%d", len(h.Points))
	}
	if h := queryHistory(dir, "invalid-range", base); h.Range != "15m" || len(h.Points) != 300 {
		t.Fatalf("invalid range should fallback to 15m, got range=%q len=%d", h.Range, len(h.Points))
	}
}

func TestTieredHistoryMidnightCleanupAndSameDaySkip(t *testing.T) {
	dir := t.TempDir()
	day1 := time.Date(2026, 12, 21, 23, 59, 0, 0, time.UTC)
	day2 := time.Date(2026, 12, 22, 0, 1, 0, 0, time.UTC)

	// Create stale temp file (>5m old), stale corrupt file (>48h old), and fresh file.
	staleTmp := filepath.Join(dir, "history-fine.json.tmp")
	staleCorrupt := filepath.Join(dir, "history-fine.json.corrupt-100")
	freshCorrupt := filepath.Join(dir, "history-fine.json.corrupt-fresh")
	for _, p := range []string{staleTmp, staleCorrupt, freshCorrupt} {
		if err := os.WriteFile(p, []byte("x"), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	_ = os.Chtimes(staleTmp, day2.Add(-10*time.Minute), day2.Add(-10*time.Minute))
	_ = os.Chtimes(staleCorrupt, day2.Add(-50*time.Hour), day2.Add(-50*time.Hour))
	_ = os.Chtimes(freshCorrupt, day2.Add(-1*time.Hour), day2.Add(-1*time.Hour))

	// Seed day1 with an expired point (>48h before day2) and an in-window point.
	coarseSeed := coarseHistoryStore{
		Version:      historyStoreVersion,
		LastPruneDay: "2026-12-21",
		Coarse: []compactDot{
			toCompact(HistoryDot{T: day2.Add(-48*time.Hour - time.Minute).Unix(), CPU: 99, Mem: 99}),
			toCompact(HistoryDot{T: day2.Add(-47 * time.Hour).Unix(), CPU: 30, Mem: 40}),
		},
	}
	_, _ = saveCoarseStore(dir, &coarseSeed, 0)
	fineSeed := fineHistoryStore{
		Version:         historyStoreVersion,
		LastPruneDay:    "2026-12-21",
		LastCoarseFlush: day1.Unix(),
	}
	_, _ = saveFineStore(dir, &fineSeed)

	// Crossing midnight on read-only queryHistory triggers daily cleanup and updates LastPruneDay.
	res := queryHistory(dir, "48h", day2)
	if res.LastPruneDay != "2026-12-22" {
		t.Fatalf("LastPruneDay = %q, want 2026-12-22", res.LastPruneDay)
	}
	if len(res.Points) != 1 {
		t.Fatalf("expected expired >48h point pruned leaving 1 point, got %d", len(res.Points))
	}
	if _, err := os.Stat(staleTmp); !os.IsNotExist(err) {
		t.Fatalf("expected stale tmp file deleted")
	}
	if _, err := os.Stat(staleCorrupt); !os.IsNotExist(err) {
		t.Fatalf("expected stale >48h corrupt file deleted")
	}
	if _, err := os.Stat(freshCorrupt); err != nil {
		t.Fatalf("expected fresh corrupt file preserved")
	}

	// Same-day subsequent call should NOT re-run cleanup on a newly placed old tmp file.
	sameDayTmp := filepath.Join(dir, "history-sameday.tmp")
	_ = os.WriteFile(sameDayTmp, []byte("x"), 0o644)
	_ = os.Chtimes(sameDayTmp, day2.Add(-10*time.Minute), day2.Add(-10*time.Minute))
	_ = queryHistory(dir, "15m", day2.Add(5*time.Minute))
	if _, err := os.Stat(sameDayTmp); err != nil {
		t.Fatalf("same-day query should not re-run daily cleanup")
	}
}

func TestTieredHistoryCorruptQuarantineAndFineGapAndWriteError(t *testing.T) {
	dir := t.TempDir()
	now := time.Date(2026, 12, 22, 12, 0, 0, 0, time.UTC)

	// Corrupt fine file should be quarantined (never silently overwritten) and recovered cleanly.
	corruptPath := filepath.Join(dir, historyFineFile)
	if err := os.WriteFile(corruptPath, []byte("{corrupt json"), 0o644); err != nil {
		t.Fatal(err)
	}
	pts := appendTieredHistory(dir, HistoryDot{T: now.Unix(), CPU: 25, Mem: 45}, now, "15m")
	if len(pts) != 1 || pts[0].CPU != 25 {
		t.Fatalf("unexpected points after corrupt recovery: %+v", pts)
	}
	entries, _ := os.ReadDir(dir)
	foundQuarantine := false
	for _, e := range entries {
		if strings.HasPrefix(e.Name(), historyFineFile+".corrupt-") {
			foundQuarantine = true
		}
	}
	if !foundQuarantine {
		t.Fatalf("expected corrupted file to be quarantined, dir entries=%v", entries)
	}

	// Fine gap > 10m resets fine tier without losing coarse history.
	later := now.Add(12 * time.Minute)
	pts2 := appendTieredHistory(dir, HistoryDot{T: later.Unix(), CPU: 35, Mem: 50}, later, "15m")
	if len(pts2) != 1 || pts2[0].CPU != 35 {
		t.Fatalf("expected fine tier reset after >10m gap, got %+v", pts2)
	}

	// Write failure to non-existent directory returns an observable error.
	badDir := filepath.Join(dir, "does-not-exist", "nested")
	if _, err := saveFineStore(badDir, &fineHistoryStore{Version: historyStoreVersion}); err == nil {
		t.Fatalf("expected error writing to non-existent directory")
	}
}

func TestTieredHistoryMigratesLegacyArray(t *testing.T) {
	dir := t.TempDir()
	now := time.Now()
	legacy := `[{"t":` + itoa64(now.Add(-30*time.Second).Unix()) + `,"cpu":15.5,"mem":42.0,"gpu":0,"rx":100,"tx":50}]`
	if err := os.WriteFile(filepath.Join(dir, historyLegacyFile), []byte(legacy), 0o644); err != nil {
		t.Fatal(err)
	}
	pts := appendTieredHistory(dir, HistoryDot{T: now.Unix(), CPU: 25, Mem: 45}, now, "15m")
	if len(pts) != 2 {
		t.Fatalf("expected 2 points after migrating legacy history, got %d", len(pts))
	}
}

func itoa64(n int64) string {
	if n == 0 {
		return "0"
	}
	var buf [20]byte
	i := len(buf)
	for n > 0 {
		i--
		buf[i] = byte('0' + n%10)
		n /= 10
	}
	return string(buf[i:])
}
