package hostmonitor

import (
	"os"
	"path/filepath"
	"testing"
	"time"
)

func TestTieredHistoryDownsamplingAndDiskBudget(t *testing.T) {
	dir := t.TempDir()
	base := time.Date(2026, 12, 22, 10, 0, 0, 0, time.UTC)

	// Simulate 48 hours of 1-minute coarse points plus 15 minutes of 3-second fine points.
	st := historyStore{Version: historyStoreVersion}
	start48h := base.Add(-48 * time.Hour)
	for i := 0; i < 2880; i++ {
		ts := start48h.Add(time.Duration(i) * time.Minute)
		st.Coarse = append(st.Coarse, toCompact(HistoryDot{
			T:    ts.Unix(),
			CPU:  float64(i%80) + 10.3,
			Mem:  55.4,
			Swap: 62.1,
			GPU:  12.5,
			Rx:   1800000,
			Tx:   118000,
		}))
	}
	start15m := base.Add(-15 * time.Minute)
	for i := 0; i < 300; i++ {
		ts := start15m.Add(time.Duration(i) * 3 * time.Second)
		st.Fine = append(st.Fine, toCompact(HistoryDot{
			T:    ts.Unix(),
			CPU:  24.8,
			Mem:  52.1,
			Swap: 61.8,
			GPU:  0,
			Rx:   2100000,
			Tx:   240000,
		}))
	}
	diskBytes := saveHistoryStore(dir, &st)
	if diskBytes == 0 {
		t.Fatal("expected non-zero history file")
	}
	if diskBytes >= historyMaxDiskBytes {
		t.Fatalf("history file too large: %d bytes (limit %d)", diskBytes, historyMaxDiskBytes)
	}

	// Verify range queries.
	h15 := queryHistory(dir, "15m", base)
	if h15.Range != "15m" || len(h15.Points) != 300 {
		t.Fatalf("15m query got range=%q len=%d, want 300", h15.Range, len(h15.Points))
	}
	h1h := queryHistory(dir, "1h", base)
	if h1h.Range != "1h" || len(h1h.Points) < 55 || len(h1h.Points) > 65 {
		t.Fatalf("1h query got len=%d, want ~60", len(h1h.Points))
	}
	h48h := queryHistory(dir, "48h", base)
	if h48h.Range != "48h" || len(h48h.Points) < 2800 || len(h48h.Points) > 2882 {
		t.Fatalf("48h query got len=%d, want ~2880", len(h48h.Points))
	}
}

func TestTieredHistoryMinuteAggregationAndDailyCleanup(t *testing.T) {
	dir := t.TempDir()
	now := time.Date(2026, 12, 22, 12, 0, 0, 0, time.UTC)

	// Create a stale rotated history file older than 48h and a recent one.
	staleFile := filepath.Join(dir, "history-2026-12-18.json")
	freshFile := filepath.Join(dir, "history-2026-12-22.json")
	if err := os.WriteFile(staleFile, []byte("[]"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(freshFile, []byte("[]"), 0o644); err != nil {
		t.Fatal(err)
	}
	oldMod := now.Add(-72 * time.Hour)
	_ = os.Chtimes(staleFile, oldMod, oldMod)
	_ = os.Chtimes(freshFile, now.Add(-1*time.Hour), now.Add(-1*time.Hour))

	// Seed an expired point (>48h ago) in the store.
	seed := historyStore{
		Version:      historyStoreVersion,
		LastPruneDay: "2026-12-21",
		Coarse: []compactDot{
			toCompact(HistoryDot{T: now.Add(-50 * time.Hour).Unix(), CPU: 99, Mem: 99}),
			toCompact(HistoryDot{T: now.Add(-2 * time.Hour).Unix(), CPU: 30, Mem: 40}),
		},
	}
	saveHistoryStore(dir, &seed)

	// Append two points in the same minute to verify 1m averaging.
	appendTieredHistory(dir, HistoryDot{T: now.Unix(), CPU: 20, Mem: 50, Swap: 40, GPU: 10}, now, "15m")
	appendTieredHistory(dir, HistoryDot{T: now.Add(3 * time.Second).Unix(), CPU: 40, Mem: 60, Swap: 50, GPU: 25}, now.Add(3*time.Second), "15m")

	// Stale file >48h must be removed by daily cleanup; fresh file kept.
	if _, err := os.Stat(staleFile); !os.IsNotExist(err) {
		t.Fatalf("expected stale file %s to be deleted", staleFile)
	}
	if _, err := os.Stat(freshFile); err != nil {
		t.Fatalf("expected fresh file %s to remain", freshFile)
	}

	st := loadHistoryStore(dir)
	if st.LastPruneDay != "2026-12-22" {
		t.Fatalf("LastPruneDay = %q, want 2026-12-22", st.LastPruneDay)
	}
	if len(st.Coarse) != 2 {
		t.Fatalf("expected expired >48h point pruned and 2 coarse buckets remaining, got %d", len(st.Coarse))
	}
	last := st.Coarse[len(st.Coarse)-1].toDot()
	if last.CPU != 30 || last.Mem != 55 || last.Swap != 45 || last.GPU != 25 {
		t.Fatalf("1m rollup mismatch: got %+v, want CPU=30 Mem=55 Swap=45 GPU=25", last)
	}
}

func TestTieredHistoryMigratesLegacyArray(t *testing.T) {
	dir := t.TempDir()
	now := time.Now()
	legacy := `[{"t":` + itoa64(now.Add(-30*time.Second).Unix()) + `,"cpu":15.5,"mem":42.0,"gpu":0,"rx":100,"tx":50}]`
	if err := os.WriteFile(filepath.Join(dir, historyFileName), []byte(legacy), 0o644); err != nil {
		t.Fatal(err)
	}
	pts := appendTieredHistory(dir, HistoryDot{T: now.Unix(), CPU: 25, Mem: 45}, now, "15m")
	if len(pts) != 2 {
		t.Fatalf("expected 2 points after migrating legacy history, got %d", len(pts))
	}
}

func itoa64(n int64) string {
	return time.Unix(n, 0).Format("2006")[:0] + func() string {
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
	}()
}
