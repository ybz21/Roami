package session

import (
	"context"
	"fmt"
	"strconv"
	"strings"

	"github.com/ybz21/Roami/internal/memguard"
	"github.com/ybz21/Roami/internal/session/backend"
)

func InspectNativeProcesses(ctx context.Context, state sessionbackend.SessionState) (memguard.ProcessSnapshot, error) {
	roots, partial, err := nativeProcessRoots(state)
	if err != nil {
		return memguard.ProcessSnapshot{}, err
	}
	snapshot, err := memguard.InspectNativeProcesses(ctx, roots)
	snapshot.Partial = partial
	return snapshot, err
}

func StopNativeProcess(state sessionbackend.SessionState, pid int, start string, force bool) error {
	roots, _, err := nativeProcessRoots(state)
	if err != nil {
		return err
	}
	return memguard.StopNativeProcess(roots, pid, start, force)
}

func nativeProcessRoots(state sessionbackend.SessionState) ([]memguard.NativeProcessRoot, bool, error) {
	if state.Backend != sessionbackend.BackendNative {
		return nil, false, fmt.Errorf("SESSION_PROCESS_UNAVAILABLE")
	}
	if state.Status == sessionbackend.StatusExited {
		return nil, false, nil
	}
	panes := state.PaneProcesses
	partial := false
	if len(panes) == 0 {
		// Older terminal hosts only report the active pane's process identity.
		panes = []sessionbackend.PaneProcess{{PID: state.PID, ProcessID: state.ProcessID}}
		leaves := 0
		for _, window := range state.Windows {
			leaves += paneCount(window.Layout)
		}
		partial = leaves > 1
	}
	roots := make([]memguard.NativeProcessRoot, 0, len(panes))
	for _, pane := range panes {
		prefix := "linux:" + strconv.Itoa(pane.PID) + ":"
		start, ok := strings.CutPrefix(pane.ProcessID, prefix)
		if !ok || start == "" {
			return nil, false, fmt.Errorf("SESSION_PROCESS_UNAVAILABLE")
		}
		roots = append(roots, memguard.NativeProcessRoot{PID: pane.PID, Start: start})
	}
	return roots, partial, nil
}

func paneCount(node *sessionbackend.LayoutNode) int {
	if node == nil {
		return 0
	}
	if node.Kind == sessionbackend.NodePane {
		return 1
	}
	return paneCount(node.First) + paneCount(node.Second)
}
