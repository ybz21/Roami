//go:build !linux

package hostmonitor

import "time"

func collectBreakdown(_ string, now time.Time) BreakdownSnapshot {
	return BreakdownSnapshot{
		Time:    now.Format(time.RFC3339),
		Summary: buildCategorySummary(nil),
	}
}

func readDiskSwap() DiskSwapStat {
	return DiskSwapStat{}
}
