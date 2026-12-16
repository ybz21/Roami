package agent

import (
	"os"
	"path/filepath"
	"testing"

	agentruntime "github.com/ybz21/Roami/internal/agent/runtime"
	"github.com/ybz21/Roami/internal/storage"
)

func TestAgentCapabilityListsCategoriesAndRejectsRemovedSearch(t *testing.T) {
	t.Setenv("ROAMI_HOME", filepath.Join(t.TempDir(), "uninitialized"))
	for _, sub := range []string{"list", "show", "read", "call"} {
		if code := runAgentCapability([]string{sub, "--help"}); code != 0 {
			t.Fatalf("%s help exit: %d", sub, code)
		}
	}
	if code := runAgentCapability([]string{"search", "--query", "browser"}); code != 2 {
		t.Fatalf("removed search entry remained callable: %d", code)
	}
}

func TestCapabilityContextRequiresPrivateRegularJSONFile(t *testing.T) {
	root := t.TempDir()
	path := filepath.Join(root, "context.json")
	if err := os.WriteFile(path, []byte(`{"taskId":"own-task"}`), 0600); err != nil {
		t.Fatal(err)
	}
	value, err := readCapabilityContext(path)
	if err != nil || value["taskId"] != "own-task" {
		t.Fatalf("private context: %v %v", value, err)
	}
	link := filepath.Join(root, "link.json")
	if err := os.Symlink(path, link); err != nil {
		t.Fatal(err)
	}
	if _, err := readCapabilityContext(link); err == nil {
		t.Fatal("accepted a symlink")
	}
	if err := os.Chmod(path, 0644); err != nil {
		t.Fatal(err)
	}
	if _, err := readCapabilityContext(path); err == nil {
		t.Fatal("accepted a public context")
	}
	if _, err := readCapabilityContext(root); err == nil {
		t.Fatal("accepted a directory")
	}
}

func TestResolveCapabilityContextPathSupportsShortHexID(t *testing.T) {
	root := t.TempDir()
	paths := agentruntime.Paths{Storage: storage.Paths{Data: root}}
	got, err := resolveCapabilityContextPath(paths, "23530684b06030be")
	if err != nil {
		t.Fatalf("short hex id failed: %v", err)
	}
	want := filepath.Join(root, "agents", "capability-contexts", "23530684b06030be.json")
	if got != want {
		t.Fatalf("got %q, want %q", got, want)
	}
	full := filepath.Join(root, "custom.json")
	if got, err := resolveCapabilityContextPath(paths, full); err != nil || got != full {
		t.Fatalf("full path: %q %v", got, err)
	}
	for _, bad := range []string{"short", "23530684B06030BE", "23530684b06030bg", ".."} {
		if _, err := resolveCapabilityContextPath(paths, bad); err == nil {
			t.Fatalf("accepted invalid context id %q", bad)
		}
	}
}
