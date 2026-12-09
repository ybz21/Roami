//go:build !linux

package codex

import "github.com/ybz21/Roami/internal/agent/execution/record"

func initialCodexProcesses(binding record.SessionBinding, _ string, _ int64, _ string) (record.SessionBinding, bool) {
	return binding, false
}
