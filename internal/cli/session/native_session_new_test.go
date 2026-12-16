package session

import (
	"bytes"
	"encoding/json"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"

	agentruntime "github.com/ybz21/Roami/internal/agent/runtime"
	metadb "github.com/ybz21/Roami/internal/storage"
)

func TestNativeSessionModelOptions(t *testing.T) {
	options, err := parseNativeSessionOptions([]string{"Review", "--kind", "roami", "--task", "read files", "-model", "free-pool", "--free-only", "--json", "--key", "stable"})
	if err != nil || options.Model != "free-pool" || !options.FreeOnly || options.Task != "read files" || options.Key != "stable" {
		t.Fatalf("lost selection: %+v %v", options, err)
	}
	for _, args := range [][]string{{"--kind", "roami"}, {"--kind", "codex", "--task", "test"}, {"--model"}, {"--kind", "roami", "--task", "test", "--size", "80x24"}} {
		if _, err := parseNativeSessionOptions(args); err == nil {
			t.Fatal("invalid options accepted", args)
		}
	}
}
func TestNativeSessionDispatchLeavesShellAndHelpUntouched(t *testing.T) {
	for _, command := range []string{"new label --kind roami --model free-pool --task test", "new --kind=roami --task=test"} {
		if !nativeSessionNewRequested(strings.Fields(command)) {
			t.Fatal(command)
		}
	}
	for _, command := range []string{"new label --dir .", "new --kind roami --help", "fork parent name", "new --task text"} {
		if nativeSessionNewRequested(strings.Fields(command)) {
			t.Fatal(command)
		}
	}
}

func TestManagedNativeSessionCreationUsesRegisteredAdmission(t *testing.T) {
	for _, name := range []string{"ROAMI_AGENT_CALLER_ROLE", "ROAMI_AGENT_TURN_ID", "ROAMI_AGENT_TOOL_CALL_ID"} {
		t.Run(name, func(t *testing.T) {
			for _, key := range []string{"ROAMI_AGENT_CALLER_ROLE", "ROAMI_AGENT_TURN_ID", "ROAMI_AGENT_TOOL_CALL_ID"} {
				t.Setenv(key, "")
			}
			t.Setenv(name, "managed-context")
			root := filepath.Join(t.TempDir(), "not-created")
			t.Setenv("ROAMI_HOME", root)
			if code := runNativeSessionNew([]string{"--kind", "roami", "--task", "Review fixture"}); code != 1 {
				t.Fatal("managed caller bypassed registered admission", code)
			}
			if _, err := os.Stat(root); !os.IsNotExist(err) {
				t.Fatal("managed call initialized resources", err)
			}
		})
	}
}

func TestNativeSessionRenameUpdatesAgentRuntime(t *testing.T) {
	if !nativeSessionRenameRequested([]string{"rename", "roami:sess-1", "修复登录"}) {
		t.Fatal("expected roami: session rename to route to native runtime")
	}
	if nativeSessionRenameRequested([]string{"rename", "term-1", "修复登录"}) {
		t.Fatal("terminal session rename must not route to native runtime")
	}
	if nativeSessionRenameRequested([]string{"rename", "roami:sess-1", "--help"}) {
		t.Fatal("help flag must not route to native runtime")
	}

	root := t.TempDir()
	t.Setenv("HOME", root)
	t.Setenv("ROAMI_HOME", filepath.Join(root, "home"))
	t.Setenv("ROAMI_DATA", filepath.Join(root, "data"))
	t.Setenv("ROAMI_DATABASE_DIR", filepath.Join(root, "database"))
	t.Setenv("ROAMI_BACKUP_DIR", filepath.Join(root, "backups"))
	t.Setenv("ROAMI_CONFIG", filepath.Join(root, "config.yaml"))
	storagePaths, err := metadb.ResolvePaths("", "")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := storagePaths.Ensure(); err != nil {
		t.Fatal(err)
	}
	paths, err := agentruntime.Resolve("", "")
	if err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Dir(paths.Socket), 0o700); err != nil {
		t.Fatal(err)
	}
	listener, err := net.Listen("unix", paths.Socket)
	if err != nil {
		t.Fatal(err)
	}
	defer listener.Close()

	var gotMethod, gotPath, gotName string
	server := &http.Server{
		Handler: http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			gotMethod = r.Method
			gotPath = r.URL.Path
			var body struct {
				Name string `json:"name"`
			}
			_ = json.NewDecoder(r.Body).Decode(&body)
			gotName = body.Name
			w.Header().Set("Content-Type", "application/json")
			_, _ = w.Write([]byte(`{"data":{"id":"sess-1","label":"修复登录 态丢失"}}`))
		}),
	}
	go func() { _ = server.Serve(listener) }()
	defer server.Close()

	var errBuf bytes.Buffer
	code := runNativeSessionRename([]string{"roami:sess-1", "修复登录", "态丢失"}, &errBuf)
	if code != 0 {
		t.Fatalf("rename failed (%d): %s", code, errBuf.String())
	}
	if gotMethod != http.MethodPatch || gotPath != "/v1/native-sessions/sess-1" || gotName != "修复登录 态丢失" {
		t.Fatalf("unexpected request: %s %s name=%q", gotMethod, gotPath, gotName)
	}
}
