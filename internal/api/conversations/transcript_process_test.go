package conversations

import "testing"

func TestTranscriptProcessStartIdentity(t *testing.T) {
	for _, tc := range []struct {
		identity, token string
		pid             int
		matches         bool
	}{
		{"linux:42:98765", "98765", 42, true},
		{"darwin:42:1796646545.012345", "1796646545.012345", 42, true},
		{"windows:42:123:456", "123:456", 42, true},
		{"darwin:41:1796646545.012345", "1796646545.012345", 42, false},
		{"darwin:42:1796646545.012345", "1796646545.012346", 42, false},
		{"linux:42:", "", 42, false},
		{"42:123", "123", 42, false},
	} {
		if got := matchesProcessStart(tc.identity, tc.pid, tc.token); got != tc.matches {
			t.Errorf("matchesProcessStart(%q, %d, %q) = %v", tc.identity, tc.pid, tc.token, got)
		}
	}
}

func TestTranscriptUniquenessUsesSessionDirectoryAndAgentKind(t *testing.T) {
	const cwd = "/observed/work"
	for _, tc := range []struct {
		name, kind, otherKind, otherDir, alternate string
		unique                                     bool
	}{
		{"macOS Claude without proc cwd", "claude", "codex", "", "", true},
		{"mixed agents in the same cwd", "codex", "claude", cwd, "", true},
		{"two Claude processes", "claude", "claude", cwd, "", false},
		{"two Codex processes", "codex", "codex", cwd, "", false},
		{"macOS another Claude in the same cwd", "claude", "claude", "", cwd, false},
		{"macOS another Claude in a different cwd", "claude", "claude", "", "/other/work", true},
		{"unknown cwd for another Claude", "claude", "claude", "", "", false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			p := AgentProcess{Kind: tc.kind, Dir: cwd, Pid: 42}
			children := map[int][]int{1: {42, 43}}
			directory := func(pid int) string {
				if pid == 43 {
					return tc.otherDir
				}
				return ""
			}
			argv := func(pid int) []string { return []string{tc.otherKind} }
			alternate := func(pid int) string { return tc.alternate }
			if got := soleTranscriptProcess(p, children, directory, argv, alternate); got != tc.unique {
				t.Fatalf("unique = %v, want %v", got, tc.unique)
			}
		})
	}
}
