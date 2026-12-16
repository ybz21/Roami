package session

import "testing"

func TestValidKeyAcceptsExpectedKeysAndRejectsShellOrFlagInput(t *testing.T) {
	for _, key := range []string{"Up", "Down", "Left", "Right", "Enter", "Escape", "Tab", "Space", "BSpace", "BTab", "C-c", "a", "Z", "0", "9"} {
		if !ValidKey(key) {
			t.Fatalf("rejected valid key %q", key)
		}
	}
	for _, key := range []string{"", "-t", ";", "kill-server", "C-m", "two words"} {
		if ValidKey(key) {
			t.Fatalf("accepted invalid key %q", key)
		}
	}
}
