package mcode

import (
	"fmt"
	"os"
	"path/filepath"
	"testing"
)

func TestMCodeProfileArguments(t *testing.T) {
	userHome := t.TempDir()
	for _, args := range [][]string{{"mcode", "--profile", "team.v2"}, {"mcode", "--profile=team.v2"},
		{"mcode", "--profile", "old", "--profile=team.v2"}, {"mcode", "--model", "--profile=ignored", "--profile=team.v2"}} {
		got, ok := profileArg(args)
		if !ok || got != "team.v2" || profileHome(userHome, got) != filepath.Join(userHome, ".minimax-team.v2") {
			t.Fatalf("profile for %q = %q, %t", args, got, ok)
		}
	}
	for _, bad := range []string{"", "..", "a..b", "team.", ".team", "-team", "a/b", "a\\b", "CON", "prn.txt", "Nul", "com1.foo", "lpt9.txt"} {
		if _, ok := profileArg([]string{"mcode", "--profile=" + bad}); ok {
			t.Fatalf("accepted invalid profile %q", bad)
		}
	}
	if got, ok := profileArg([]string{"mcode", "--", "--profile=ignored"}); !ok || got != "" {
		t.Fatalf("parsed prompt as profile: %q, %t", got, ok)
	}
}

func TestMCodePaneProcessRejectsReplacementAndPIDReuse(t *testing.T) {
	b := PaneProcessProof{RootPID: 10, Scope: "/pane.scope", Processes: map[int]string{10: "root", 20: "provider"}}
	processes := map[int]struct {
		parent int
		token  string
	}{10: {1, "root"}, 20: {10, "provider"}, 21: {10, "replacement"}}
	read := func(pid int) (int, string, error) {
		p, ok := processes[pid]
		if !ok {
			return 0, "", os.ErrNotExist
		}
		return p.parent, p.token, nil
	}
	scope := func(int) (string, []int, error) { return "/pane.scope", []int{10, 20, 21}, nil }
	if !b.contains(20, read, scope) || b.contains(21, read, scope) {
		t.Fatal("process proof did not distinguish original and same-pane replacement")
	}
	b.ForeignProcesses = map[int]string{20: "provider"}
	if b.contains(20, read, scope) {
		t.Fatal("accepted a foreign process")
	}
	b.ForeignProcesses = nil
	if b.contains(20, read, func(int) (string, []int, error) { return "/another.scope", []int{10, 20}, nil }) {
		t.Fatal("accepted a different scope")
	}
	processes[20] = processes[21]
	if b.contains(20, read, scope) {
		t.Fatal("accepted a recycled provider PID")
	}
	delete(processes, 20)
	if b.contains(20, read, scope) {
		t.Fatal("accepted a proc read failure")
	}
}

func TestMCodeLiveStoreRejectsDeletedAndUnreadableDescriptors(t *testing.T) {
	path := filepath.Join(t.TempDir(), "database.sqlite")
	file, err := os.OpenFile(path, os.O_CREATE|os.O_RDWR, 0600)
	if err != nil {
		t.Fatal(err)
	}
	defer file.Close()
	info, err := file.Stat()
	if err != nil {
		t.Fatal(err)
	}
	fds := t.TempDir()
	link := filepath.Join(fds, "12")
	if err := os.Symlink(path, link); err != nil {
		t.Fatal(err)
	}
	if !liveStoreFD(fds, path, info) {
		t.Fatal("did not recognize a valid store descriptor")
	}
	if err := os.WriteFile(filepath.Join(fds, "13"), nil, 0600); err != nil {
		t.Fatal(err)
	}
	if liveStoreFD(fds, path, info) {
		t.Fatal("ignored readlink failure while scanning descriptors")
	}
	if err := os.Remove(filepath.Join(fds, "13")); err != nil {
		t.Fatal(err)
	}
	if err := os.Remove(path); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(fmt.Sprintf("/proc/self/fd/%d", file.Fd()), path); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(path+" (deleted)", filepath.Join(fds, "14")); err != nil {
		t.Fatal(err)
	}
	if liveStoreFD(fds, path, info) || liveStoreFD(filepath.Join(fds, "missing"), path, info) {
		t.Fatal("recognized a deleted descriptor or inaccessible proc fd directory")
	}
}
