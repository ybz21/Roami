package hostmonitor

import (
	"encoding/json"
	"math"
	"os"
	"path/filepath"
	"strings"
	"time"
)

const (
	historyFineWindow   = 15 * time.Minute
	historyFineMax      = 300 // 15m @ 3s granularity
	historyCoarseWindow = 48 * time.Hour
	historyCoarseMax    = 2880       // 48h @ 1m granularity
	historyMaxDiskBytes = 250 * 1024 // hard cap < 250 KB on disk
	historyStoreVersion = 2
	historyFileName     = "history.json"
)

// compactDot encodes one HistoryDot as a compact JSON number tuple
// [t, cpu, mem, swap, gpu, rx, tx] so 300 fine + 2880 coarse points stay well under 250 KB.
type compactDot [7]float64

func toCompact(d HistoryDot) compactDot {
	return compactDot{
		float64(d.T),
		round1(d.CPU),
		round1(d.Mem),
		round1(d.Swap),
		round1(d.GPU),
		math.Round(d.Rx),
		math.Round(d.Tx),
	}
}

func (c compactDot) toDot() HistoryDot {
	return HistoryDot{
		T:    int64(c[0]),
		CPU:  c[1],
		Mem:  c[2],
		Swap: c[3],
		GPU:  c[4],
		Rx:   c[5],
		Tx:   c[6],
	}
}

type historyStore struct {
	Version      int          `json:"v"`
	LastPruneDay string       `json:"d,omitempty"`
	BucketCount  int          `json:"n,omitempty"`
	Fine         []compactDot `json:"f,omitempty"`
	Coarse       []compactDot `json:"c,omitempty"`
}

// HistoryResponse is returned by host-monitor.history.
type HistoryResponse struct {
	Range          string       `json:"range"`
	Points         []HistoryDot `json:"points"`
	FineCount      int          `json:"fineCount"`
	CoarseCount    int          `json:"coarseCount"`
	RetentionHours int          `json:"retentionHours"`
	LastPruneDay   string       `json:"lastPruneDay,omitempty"`
	DiskBytes      int64        `json:"diskBytes"`
}

func loadHistoryStore(dir string) historyStore {
	if dir == "" {
		return historyStore{Version: historyStoreVersion}
	}
	b, err := os.ReadFile(filepath.Join(dir, historyFileName))
	if err != nil || len(b) == 0 {
		return historyStore{Version: historyStoreVersion}
	}
	var st historyStore
	if err := json.Unmarshal(b, &st); err == nil && st.Version == historyStoreVersion {
		return st
	}
	// Migrate legacy flat []HistoryDot format transparently.
	var legacy []HistoryDot
	if err := json.Unmarshal(b, &legacy); err == nil && len(legacy) > 0 {
		st = historyStore{Version: historyStoreVersion}
		for _, d := range legacy {
			st.Fine = append(st.Fine, toCompact(d))
		}
		return st
	}
	return historyStore{Version: historyStoreVersion}
}

func saveHistoryStore(dir string, st *historyStore) int64 {
	if dir == "" {
		return 0
	}
	st.Version = historyStoreVersion
	b, err := json.Marshal(st)
	if err != nil {
		return 0
	}
	// Safety valve: trim oldest coarse points if serialized JSON ever approaches 250 KB.
	for len(b) >= historyMaxDiskBytes && len(st.Coarse) > 60 {
		drop := len(st.Coarse) / 10
		if drop < 1 {
			drop = 1
		}
		st.Coarse = st.Coarse[drop:]
		b, err = json.Marshal(st)
		if err != nil {
			return 0
		}
	}
	path := filepath.Join(dir, historyFileName)
	tmp := path + ".tmp"
	if err := os.WriteFile(tmp, b, 0o644); err == nil {
		if os.Rename(tmp, path) != nil {
			_ = os.WriteFile(path, b, 0o644)
			_ = os.Remove(tmp)
		}
	}
	return int64(len(b))
}

func pruneExpiredHistory(st *historyStore, now time.Time) {
	fineCutoff := float64(now.Add(-historyFineWindow).Unix())
	coarseCutoff := float64(now.Add(-historyCoarseWindow).Unix())

	st.Fine = trimBefore(st.Fine, fineCutoff, historyFineMax)
	st.Coarse = trimBefore(st.Coarse, coarseCutoff, historyCoarseMax)
}

func trimBefore(pts []compactDot, cutoff float64, maxLen int) []compactDot {
	start := 0
	for start < len(pts) && pts[start][0] < cutoff {
		start++
	}
	if start > 0 {
		pts = append([]compactDot(nil), pts[start:]...)
	}
	if len(pts) > maxLen {
		pts = append([]compactDot(nil), pts[len(pts)-maxLen:]...)
	}
	return pts
}

func dailyCleanupHistoryFiles(dir string, now time.Time) {
	if dir == "" {
		return
	}
	entries, err := os.ReadDir(dir)
	if err != nil {
		return
	}
	cutoff := now.Add(-historyCoarseWindow)
	for _, e := range entries {
		if e.IsDir() {
			continue
		}
		name := e.Name()
		if name == historyFileName {
			continue
		}
		if strings.HasPrefix(name, "history-") && (strings.HasSuffix(name, ".json") || strings.HasSuffix(name, ".tmp")) {
			if info, err := e.Info(); err == nil && info.ModTime().Before(cutoff) {
				_ = os.Remove(filepath.Join(dir, name))
			}
		}
	}
}

func appendTieredHistory(dir string, dot HistoryDot, now time.Time, rangeName string) []HistoryDot {
	if dir == "" {
		return []HistoryDot{dot}
	}
	st := loadHistoryStore(dir)

	// Fine tier (3s, <= 15m): drop stale gap > 10m in fine tier only so sparklines don't bridge reboots.
	if n := len(st.Fine); n > 0 && dot.T-int64(st.Fine[n-1][0]) > 600 {
		st.Fine = nil
	}
	st.Fine = append(st.Fine, toCompact(dot))

	// Coarse tier (1m buckets, <= 48h).
	bucketT := float64((dot.T / 60) * 60)
	if n := len(st.Coarse); n > 0 && st.Coarse[n-1][0] == bucketT {
		cnt := st.BucketCount
		if cnt < 1 {
			cnt = 1
		}
		cur := st.Coarse[n-1]
		w := float64(cnt)
		nextW := float64(cnt + 1)
		cur[1] = round1((cur[1]*w + dot.CPU) / nextW)
		cur[2] = round1((cur[2]*w + dot.Mem) / nextW)
		cur[3] = round1((cur[3]*w + dot.Swap) / nextW)
		if dot.GPU > cur[4] {
			cur[4] = round1(dot.GPU)
		}
		cur[5] = math.Round((cur[5]*w + dot.Rx) / nextW)
		cur[6] = math.Round((cur[6]*w + dot.Tx) / nextW)
		st.Coarse[n-1] = cur
		st.BucketCount = cnt + 1
	} else {
		c := toCompact(dot)
		c[0] = bucketT
		st.Coarse = append(st.Coarse, c)
		st.BucketCount = 1
	}

	pruneExpiredHistory(&st, now)

	today := now.Format("2006-01-02")
	if st.LastPruneDay != today {
		dailyCleanupHistoryFiles(dir, now)
		st.LastPruneDay = today
	}

	saveHistoryStore(dir, &st)
	return sliceHistoryForRange(&st, rangeName, now)
}

func parseHistoryWindow(rangeName string) (string, time.Duration, bool) {
	switch strings.ToLower(strings.TrimSpace(rangeName)) {
	case "", "15m":
		return "15m", 15 * time.Minute, true
	case "1h":
		return "1h", time.Hour, false
	case "6h":
		return "6h", 6 * time.Hour, false
	case "24h":
		return "24h", 24 * time.Hour, false
	case "48h":
		return "48h", 48 * time.Hour, false
	default:
		return "15m", 15 * time.Minute, true
	}
}

func sliceHistoryForRange(st *historyStore, rangeName string, now time.Time) []HistoryDot {
	_, dur, useFine := parseHistoryWindow(rangeName)
	cutoff := now.Add(-dur).Unix()
	src := st.Coarse
	if useFine {
		src = st.Fine
	}
	out := make([]HistoryDot, 0, len(src))
	for _, c := range src {
		if int64(c[0]) >= cutoff {
			out = append(out, c.toDot())
		}
	}
	if !useFine && len(st.Fine) > 0 {
		lastFine := st.Fine[len(st.Fine)-1].toDot()
		if len(out) == 0 || lastFine.T > out[len(out)-1].T {
			out = append(out, lastFine)
		}
	}
	return out
}

func queryHistory(dir, rangeName string, now time.Time) HistoryResponse {
	normRange, _, _ := parseHistoryWindow(rangeName)
	st := loadHistoryStore(dir)
	pruneExpiredHistory(&st, now)
	var diskBytes int64
	if dir != "" {
		if info, err := os.Stat(filepath.Join(dir, historyFileName)); err == nil {
			diskBytes = info.Size()
		}
	}
	return HistoryResponse{
		Range:          normRange,
		Points:         sliceHistoryForRange(&st, normRange, now),
		FineCount:      len(st.Fine),
		CoarseCount:    len(st.Coarse),
		RetentionHours: 48,
		LastPruneDay:   st.LastPruneDay,
		DiskBytes:      diskBytes,
	}
}
