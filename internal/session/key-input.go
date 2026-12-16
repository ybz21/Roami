package session

// ValidKey is the shared CLI/HTTP contract for focused TUI interaction.
func ValidKey(key string) bool {
	switch key {
	case "Up", "Down", "Left", "Right", "Enter", "Escape", "Tab", "Space", "BSpace", "BTab", "C-c":
		return true
	}
	if len(key) != 1 {
		return false
	}
	ch := key[0]
	return ch >= '0' && ch <= '9' || ch >= 'a' && ch <= 'z' || ch >= 'A' && ch <= 'Z'
}
