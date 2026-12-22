package hostmonitor

import (
	"encoding/json"
	"fmt"
	"log"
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
	historyMaxDiskBytes = 250 * 1024 // combined hard cap < 250 KB on disk
	historyStoreVersion = 2
	historyFineFile     = "history-fine.json"
	historyCoarseFile   = "history-coarse.json"
	historyLegacyFile   = "history.json"
	coarseFlushInterval = 60 // seconds between coarse disk writes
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

type fineHistoryStore struct {
	Version         int          `json:"v"`
	LastPruneDay    string       `json:"d,omitempty"`
	LastCoarseFlush int64        `json:"cf,omitempty"`
	Fine            []compactDot `json:"f,omitempty"`
}

type coarseHistoryStore struct {
	Version         int          `json:"v"`
	LastPruneDay    string       `json:"d,omitempty"`
	LastFlushedTS   int64        `json:"lf,omitempty"` // authoritative high-water mark to prevent double-rollup if fine save fails
	LastBucketCount int          `json:"bc,omitempty"` // exact sample count of Coarse[len-1] for weighted merges
	Coarse          []compactDot `json:"c,omitempty"`
}

// legacyHistoryStore supports transparent migration from the single-file v2 layout.
type legacyHistoryStore struct {
	Version      int          `json:"v"`
	LastPruneDay string       `json:"d,omitempty"`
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
	Warning        string       `json:"warning,omitempty"`
}

func quarantineCorruptFile(path string, now time.Time) {
	dest := fmt.Sprintf("%s.corrupt-%d", path, now.Unix())
	_ = os.Rename(path, dest)
}

func loadFineStore(dir string, now time.Time) fineHistoryStore {
	if dir == "" {
		return fineHistoryStore{Version: historyStoreVersion}
	}
	path := filepath.Join(dir, historyFineFile)
	b, err := os.ReadFile(path)
	if err == nil && len(b) > 0 {
		var st fineHistoryStore
		if json.Unmarshal(b, &st) == nil && st.Version == historyStoreVersion {
			return st
		}
		quarantineCorruptFile(path, now)
		return fineHistoryStore{Version: historyStoreVersion}
	}
	// Transparent migration from legacy history.json if present.
	legacyPath := filepath.Join(dir, historyLegacyFile)
	lb, lerr := os.ReadFile(legacyPath)
	if lerr != nil || len(lb) == 0 {
		return fineHistoryStore{Version: historyStoreVersion}
	}
	var lv2 legacyHistoryStore
	if json.Unmarshal(lb, &lv2) == nil && lv2.Version == historyStoreVersion {
		return fineHistoryStore{
			Version:      historyStoreVersion,
			LastPruneDay: lv2.LastPruneDay,
			Fine:         lv2.Fine,
		}
	}
	var legacyArr []HistoryDot
	if json.Unmarshal(lb, &legacyArr) == nil && len(legacyArr) > 0 {
		st := fineHistoryStore{Version: historyStoreVersion}
		for _, d := range legacyArr {
			st.Fine = append(st.Fine, toCompact(d))
		}
		return st
	}
	quarantineCorruptFile(legacyPath, now)
	return fineHistoryStore{Version: historyStoreVersion}
}

func loadCoarseStore(dir string, now time.Time) coarseHistoryStore {
	if dir == "" {
		return coarseHistoryStore{Version: historyStoreVersion}
	}
	path := filepath.Join(dir, historyCoarseFile)
	b, err := os.ReadFile(path)
	if err == nil && len(b) > 0 {
		var st coarseHistoryStore
		if json.Unmarshal(b, &st) == nil && st.Version == historyStoreVersion {
			return st
		}
		quarantineCorruptFile(path, now)
		return coarseHistoryStore{Version: historyStoreVersion}
	}
	legacyPath := filepath.Join(dir, historyLegacyFile)
	lb, lerr := os.ReadFile(legacyPath)
	if lerr == nil && len(lb) > 0 {
		var lv2 legacyHistoryStore
		if json.Unmarshal(lb, &lv2) == nil && lv2.Version == historyStoreVersion {
			return coarseHistoryStore{
				Version:      historyStoreVersion,
				LastPruneDay: lv2.LastPruneDay,
				Coarse:       lv2.Coarse,
			}
		}
	}
	return coarseHistoryStore{Version: historyStoreVersion}
}

func writeAtomicFile(path string, data []byte) (int64, error) {
	tmp := path + ".tmp"
	if err := os.WriteFile(tmp, data, 0o644); err != nil {
		return 0, err
	}
	if err := os.Rename(tmp, path); err != nil {
		_ = os.Remove(tmp)
		return 0, err
	}
	return int64(len(data)), nil
}

func saveFineStore(dir string, st *fineHistoryStore) (int64, error) {
	if dir == "" {
		return 0, nil
	}
	st.Version = historyStoreVersion
	b, err := json.Marshal(st)
	if err != nil {
		return 0, err
	}
	return writeAtomicFile(filepath.Join(dir, historyFineFile), b)
}

func saveCoarseStore(dir string, st *coarseHistoryStore, fineSize int64) (int64, error) {
	if dir == "" {
		return 0, nil
	}
	st.Version = historyStoreVersion
	b, err := json.Marshal(st)
	if err != nil {
		return 0, err
	}
	budget := int64(historyMaxDiskBytes) - fineSize
	if budget < 16*1024 {
		budget = 16 * 1024
	}
	for int64(len(b)) >= budget && len(st.Coarse) > 60 {
		drop := len(st.Coarse) / 10
		if drop < 1 {
			drop = 1
		}
		st.Coarse = st.Coarse[drop:]
		b, err = json.Marshal(st)
		if err != nil {
			return 0, err
		}
	}
	return writeAtomicFile(filepath.Join(dir, historyCoarseFile), b)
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

// dailyCleanupHistoryFiles removes stale rotated/temp/corrupt history files in StorageDir.
// Returns the number of removed files and any removal error encountered.
func dailyCleanupHistoryFiles(dir string, now time.Time) (int, error) {
	if dir == "" {
		return 0, nil
	}
	entries, err := os.ReadDir(dir)
	if err != nil {
		return 0, err
	}
	cutoff48h := now.Add(-historyCoarseWindow)
	cutoffTmp := now.Add(-5 * time.Minute)
	removed := 0
	var firstErr error

	for _, e := range entries {
		if e.IsDir() {
			continue
		}
		name := e.Name()
		if name == historyFineFile || name == historyCoarseFile {
			continue
		}
		if !strings.HasPrefix(name, "history") {
			continue
		}
		info, ierr := e.Info()
		if ierr != nil {
			continue
		}
		shouldDelete := false
		switch {
		case strings.HasSuffix(name, ".tmp") && info.ModTime().Before(cutoffTmp):
			shouldDelete = true
		case strings.Contains(name, ".corrupt") && info.ModTime().Before(cutoff48h):
			shouldDelete = true
		case name == historyLegacyFile && info.ModTime().Before(cutoff48h):
			shouldDelete = true
		case strings.HasPrefix(name, "history-") && strings.HasSuffix(name, ".json") && info.ModTime().Before(cutoff48h):
			shouldDelete = true
		}
		if shouldDelete {
			if rerr := os.Remove(filepath.Join(dir, name)); rerr != nil && !os.IsNotExist(rerr) {
				if firstErr == nil {
					firstErr = rerr
				}
			} else if rerr == nil {
				removed++
			}
		}
	}
	return removed, firstErr
}

// rollupFineIntoCoarse aggregates fine points with timestamp > since into 1-minute coarse buckets,
// preserving exact sample-count weighting when a minute spans two flush boundaries.
func rollupFineIntoCoarse(coarse []compactDot, lastBucketCount int, fine []compactDot, since int64) ([]compactDot, int) {
	type acc struct {
		bucketT int64
		count   int
		cpu     float64
		mem     float64
		swap    float64
		gpu     float64
		rx      float64
		tx      float64
	}
	buckets := map[int64]*acc{}
	var order []int64
	for _, f := range fine {
		ts := int64(f[0])
		if ts <= since {
			continue
		}
		bt := (ts / 60) * 60
		a, ok := buckets[bt]
		if !ok {
			a = &acc{bucketT: bt}
			buckets[bt] = a
			order = append(order, bt)
		}
		a.count++
		a.cpu += f[1]
		a.mem += f[2]
		a.swap += f[3]
		if f[4] > a.gpu {
			a.gpu = f[4]
		}
		a.rx += f[5]
		a.tx += f[6]
	}
	for _, bt := range order {
		a := buckets[bt]
		if len(coarse) > 0 && int64(coarse[len(coarse)-1][0]) == bt {
			prev := coarse[len(coarse)-1]
			prevN := lastBucketCount
			if prevN < 1 {
				prevN = 1
			}
			totalN := float64(prevN + a.count)
			wPrev := float64(prevN)
			merged := compactDot{
				float64(bt),
				round1((prev[1]*wPrev + a.cpu) / totalN),
				round1((prev[2]*wPrev + a.mem) / totalN),
				round1((prev[3]*wPrev + a.swap) / totalN),
				math.Max(prev[4], round1(a.gpu)),
				math.Round((prev[5]*wPrev + a.rx) / totalN),
				math.Round((prev[6]*wPrev + a.tx) / totalN),
			}
			coarse[len(coarse)-1] = merged
			lastBucketCount = prevN + a.count
		} else if len(coarse) == 0 || int64(coarse[len(coarse)-1][0]) < bt {
			n := float64(a.count)
			dot := compactDot{
				float64(bt),
				round1(a.cpu / n),
				round1(a.mem / n),
				round1(a.swap / n),
				round1(a.gpu),
				math.Round(a.rx / n),
				math.Round(a.tx / n),
			}
			coarse = append(coarse, dot)
			lastBucketCount = a.count
		}
	}
	return coarse, lastBucketCount
}

// appendTieredHistory writes only the lightweight fine tier (~14 KB) on 3s stats calls,
// and flushes 1m rollups + daily 48h pruning to the coarse tier at most once per minute (or on day change).
func appendTieredHistory(dir string, dot HistoryDot, now time.Time, rangeName string) []HistoryDot {
	pts, err := appendTieredHistoryWithErr(dir, dot, now, rangeName)
	if err != nil {
		log.Printf("host-monitor: history persist warning: %v", err)
	}
	return pts
}

func appendTieredHistoryWithErr(dir string, dot HistoryDot, now time.Time, rangeName string) ([]HistoryDot, error) {
	if dir == "" {
		return []HistoryDot{dot}, nil
	}
	fineSt := loadFineStore(dir, now)

	// Drop stale gap > 10m in fine tier only so sparklines don't bridge reboots.
	if n := len(fineSt.Fine); n > 0 && dot.T-int64(fineSt.Fine[n-1][0]) > 600 {
		fineSt.Fine = nil
	}
	fineSt.Fine = append(fineSt.Fine, toCompact(dot))
	fineSt.Fine = trimBefore(fineSt.Fine, float64(now.Add(-historyFineWindow).Unix()), historyFineMax)

	today := now.Format("2006-01-02")
	dayChanged := fineSt.LastPruneDay != today
	needCoarseFlush := dayChanged || fineSt.LastCoarseFlush == 0 || (dot.T-fineSt.LastCoarseFlush) >= coarseFlushInterval

	var persistErr error
	var coarseSt coarseHistoryStore
	coarseLoaded := false

	// Save coarse BEFORE advancing fineSt.LastCoarseFlush; coarseSt.LastFlushedTS acts as
	// the authoritative high-water mark so even if coarse succeeds and fine save fails,
	// the next tick will never double-rollup already-persisted fine points.
	if needCoarseFlush {
		coarseSt = loadCoarseStore(dir, now)
		coarseLoaded = true
		effectiveSince := fineSt.LastCoarseFlush
		if coarseSt.LastFlushedTS > effectiveSince {
			effectiveSince = coarseSt.LastFlushedTS
		}
		coarseSt.Coarse, coarseSt.LastBucketCount = rollupFineIntoCoarse(
			coarseSt.Coarse,
			coarseSt.LastBucketCount,
			fineSt.Fine,
			effectiveSince,
		)
		coarseSt.Coarse = trimBefore(coarseSt.Coarse, float64(now.Add(-historyCoarseWindow).Unix()), historyCoarseMax)
		coarseSt.LastFlushedTS = dot.T

		cleanupOK := true
		if dayChanged {
			if _, cerr := dailyCleanupHistoryFiles(dir, now); cerr != nil {
				cleanupOK = false
				persistErr = fmt.Errorf("daily cleanup: %w", cerr)
			} else {
				coarseSt.LastPruneDay = today
			}
		}

		// Measure exact serialized fine store size to enforce the strict < 250 KB combined disk cap.
		finePreview := fineSt
		finePreview.Version = historyStoreVersion
		finePreview.LastCoarseFlush = dot.T
		if dayChanged && cleanupOK {
			finePreview.LastPruneDay = today
		}
		exactFineBytes := int64(0)
		if fb, merr := json.Marshal(&finePreview); merr == nil {
			exactFineBytes = int64(len(fb))
		}
		if _, werr := saveCoarseStore(dir, &coarseSt, exactFineBytes); werr != nil {
			if persistErr == nil {
				persistErr = fmt.Errorf("save coarse history: %w", werr)
			}
		} else {
			fineSt.LastCoarseFlush = dot.T
			if dayChanged && cleanupOK {
				fineSt.LastPruneDay = today
			}
		}
	}

	if _, werr := saveFineStore(dir, &fineSt); werr != nil && persistErr == nil {
		persistErr = fmt.Errorf("save fine history: %w", werr)
	}

	normRange, _, useFine := parseHistoryWindow(rangeName)
	if useFine {
		return sliceFinePoints(fineSt.Fine, now), persistErr
	}
	if !coarseLoaded {
		coarseSt = loadCoarseStore(dir, now)
	}
	return sliceCoarsePoints(coarseSt.Coarse, fineSt.Fine, normRange, now), persistErr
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

func sliceFinePoints(fine []compactDot, now time.Time) []HistoryDot {
	cutoff := now.Add(-historyFineWindow).Unix()
	out := make([]HistoryDot, 0, len(fine))
	for _, c := range fine {
		if int64(c[0]) >= cutoff {
			out = append(out, c.toDot())
		}
	}
	return out
}

func sliceCoarsePoints(coarse, fine []compactDot, rangeName string, now time.Time) []HistoryDot {
	_, dur, _ := parseHistoryWindow(rangeName)
	cutoff := now.Add(-dur).Unix()
	out := make([]HistoryDot, 0, len(coarse)+1)
	for _, c := range coarse {
		if int64(c[0]) >= cutoff {
			out = append(out, c.toDot())
		}
	}
	if len(fine) > 0 {
		lastFine := fine[len(fine)-1].toDot()
		if len(out) == 0 || lastFine.T > out[len(out)-1].T {
			out = append(out, lastFine)
		}
	}
	return out
}

func queryHistory(dir, rangeName string, now time.Time) HistoryResponse {
	normRange, _, useFine := parseHistoryWindow(rangeName)
	fineSt := loadFineStore(dir, now)
	coarseSt := loadCoarseStore(dir, now)

	fineSt.Fine = trimBefore(fineSt.Fine, float64(now.Add(-historyFineWindow).Unix()), historyFineMax)
	coarseSt.Coarse = trimBefore(coarseSt.Coarse, float64(now.Add(-historyCoarseWindow).Unix()), historyCoarseMax)

	var warning string
	// Ensure calendar-day cleanup also runs on read-only queries if no stats write happened yet today.
	today := now.Format("2006-01-02")
	if dir != "" && (coarseSt.LastPruneDay != today || fineSt.LastPruneDay != today) {
		if _, cerr := dailyCleanupHistoryFiles(dir, now); cerr != nil {
			warning = fmt.Sprintf("daily cleanup failed: %v", cerr)
			log.Printf("host-monitor: %s", warning)
		} else {
			fineSt.LastPruneDay = today
			coarseSt.LastPruneDay = today
			fineBytes, ferr := saveFineStore(dir, &fineSt)
			if ferr != nil {
				warning = fmt.Sprintf("save fine history failed: %v", ferr)
				log.Printf("host-monitor: %s", warning)
			}
			if _, cerr := saveCoarseStore(dir, &coarseSt, fineBytes); cerr != nil && warning == "" {
				warning = fmt.Sprintf("save coarse history failed: %v", cerr)
				log.Printf("host-monitor: %s", warning)
			}
		}
	}

	var diskBytes int64
	if dir != "" {
		for _, fn := range []string{historyFineFile, historyCoarseFile} {
			if info, err := os.Stat(filepath.Join(dir, fn)); err == nil {
				diskBytes += info.Size()
			}
		}
	}

	var pts []HistoryDot
	if useFine {
		pts = sliceFinePoints(fineSt.Fine, now)
	} else {
		pts = sliceCoarsePoints(coarseSt.Coarse, fineSt.Fine, normRange, now)
	}

	return HistoryResponse{
		Range:          normRange,
		Points:         pts,
		FineCount:      len(fineSt.Fine),
		CoarseCount:    len(coarseSt.Coarse),
		RetentionHours: 48,
		LastPruneDay:   coarseSt.LastPruneDay,
		DiskBytes:      diskBytes,
		Warning:        warning,
	}
}
