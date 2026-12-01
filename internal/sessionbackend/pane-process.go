package sessionbackend

// ProcessForPane resolves the live pane root independently of window focus.
func (s SessionState) ProcessForPane(paneID string) (PaneProcess, bool) {
	for _, pane := range s.PaneProcesses {
		if pane.PaneID == paneID {
			return pane, pane.PID > 1
		}
	}
	if len(s.PaneProcesses) == 0 && paneID != "" && paneID == s.ActivePaneID && s.PID > 1 {
		return PaneProcess{PaneID: paneID, PID: s.PID, ProcessID: s.ProcessID}, true
	}
	return PaneProcess{}, false
}

func (s SessionState) HasPane(paneID string) bool {
	if paneID == "" {
		return false
	}
	if paneID == s.ActivePaneID {
		return true
	}
	for _, w := range s.Windows {
		if hasPane(w.Layout, paneID) {
			return true
		}
	}
	return false
}

func hasPane(node *LayoutNode, paneID string) bool {
	if node == nil {
		return false
	}
	return node.PaneID == paneID || hasPane(node.First, paneID) || hasPane(node.Second, paneID)
}
