package httpapi

import (
	"net"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestSocketNameMapping(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "run")
	agent := filepath.Join(dir, "agent-worker.sock")
	model := Socket(agent)
	wantModel := filepath.Join(dir, "model-worker.sock")
	if model != wantModel {
		t.Fatalf("Socket(%q) = %q, want %q", agent, model, wantModel)
	}
	if got := AgentSocket(model); got != agent {
		t.Fatalf("AgentSocket(%q) = %q, want %q", model, got, agent)
	}

	bare := filepath.Join(dir, "worker.sock")
	if got := Socket(bare); got != wantModel {
		t.Fatalf("Socket(%q) = %q, want %q", bare, got, wantModel)
	}
	if got := AgentSocket(bare); got != agent {
		t.Fatalf("AgentSocket(%q) = %q, want %q", bare, got, agent)
	}
}

func TestListenManagementAndPrivateSocketLifecycle(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "nested")
	agent := filepath.Join(dir, "agent-worker.sock")
	model := Socket(agent)

	if _, err := PrivateSocket(agent); err == nil || err.Error() != "MODEL_GATEWAY_UNAVAILABLE" {
		t.Fatalf("missing socket err = %v, want MODEL_GATEWAY_UNAVAILABLE", err)
	}

	listener, unlock, err := ListenManagement(model)
	if err != nil {
		t.Fatalf("ListenManagement: %v", err)
	}

	dirInfo, err := os.Stat(dir)
	if err != nil || dirInfo.Mode().Perm() != 0700 {
		t.Fatalf("parent dir perm = %v, err=%v", dirInfo, err)
	}
	sockInfo, err := os.Lstat(model)
	if err != nil || sockInfo.Mode()&os.ModeSocket == 0 || sockInfo.Mode().Perm() != 0600 {
		t.Fatalf("socket lstat = %v, err=%v", sockInfo, err)
	}

	if got, err := PrivateSocket(agent); err != nil || got != model {
		t.Fatalf("PrivateSocket = %q, err=%v", got, err)
	}

	if _, _, err := ListenManagement(model); err == nil || !strings.Contains(err.Error(), "MODEL_GATEWAY_ALREADY_RUNNING") {
		t.Fatalf("concurrent ListenManagement err = %v, want MODEL_GATEWAY_ALREADY_RUNNING", err)
	}

	conn, err := net.Dial("unix", model)
	if err != nil {
		t.Fatalf("dial unix socket: %v", err)
	}
	_ = conn.Close()

	// Keep the socket inode on disk after Close to verify stale-socket cleanup on restart.
	if ul, ok := listener.(*net.UnixListener); ok {
		ul.SetUnlinkOnClose(false)
	}
	_ = listener.Close()
	unlock()

	if _, err := os.Lstat(model); err != nil {
		t.Fatalf("expected stale socket file to remain before restart: %v", err)
	}

	listener2, unlock2, err := ListenManagement(model)
	if err != nil {
		t.Fatalf("ListenManagement restart over stale socket: %v", err)
	}
	defer func() {
		_ = listener2.Close()
		unlock2()
	}()
	if got, err := PrivateSocket(agent); err != nil || got != model {
		t.Fatalf("PrivateSocket after restart = %q, err=%v", got, err)
	}
}

func TestPrivateSocketRejectsUnsafePermissionsAndNonSockets(t *testing.T) {
	dir := t.TempDir()
	agent := filepath.Join(dir, "agent-check.sock")
	model := Socket(agent)

	// Regular file at model socket path.
	if err := os.WriteFile(model, []byte("not-a-socket"), 0600); err != nil {
		t.Fatal(err)
	}
	if _, err := PrivateSocket(agent); err == nil || err.Error() != "MODEL_GATEWAY_UNAVAILABLE" {
		t.Fatalf("regular file err = %v, want MODEL_GATEWAY_UNAVAILABLE", err)
	}
	_ = os.Remove(model)

	// Real socket with overly broad permissions.
	listener, unlock, err := ListenManagement(model)
	if err != nil {
		t.Fatal(err)
	}
	defer func() {
		_ = listener.Close()
		unlock()
	}()
	if err := os.Chmod(model, 0644); err != nil {
		t.Fatal(err)
	}
	if _, err := PrivateSocket(agent); err == nil || err.Error() != "MODEL_GATEWAY_UNAVAILABLE" {
		t.Fatalf("0644 socket err = %v, want MODEL_GATEWAY_UNAVAILABLE", err)
	}

	// Symlink pointing to a valid 0600 socket must still be rejected by Lstat.
	if err := os.Chmod(model, 0600); err != nil {
		t.Fatal(err)
	}
	symlinkAgent := filepath.Join(dir, "agent-link.sock")
	if err := os.Symlink(model, Socket(symlinkAgent)); err != nil {
		t.Fatal(err)
	}
	if _, err := PrivateSocket(symlinkAgent); err == nil || err.Error() != "MODEL_GATEWAY_UNAVAILABLE" {
		t.Fatalf("symlink socket err = %v, want MODEL_GATEWAY_UNAVAILABLE", err)
	}
}

func TestListenManagementRejectsUnsafeSocketAndSymlinkLock(t *testing.T) {
	t.Run("regular file at socket path is untouched", func(t *testing.T) {
		socket := filepath.Join(t.TempDir(), "model-worker.sock")
		if err := os.WriteFile(socket, []byte("sentinel"), 0600); err != nil {
			t.Fatal(err)
		}
		if _, _, err := ListenManagement(socket); err == nil || err.Error() != "MODEL_GATEWAY_SOCKET_UNSAFE" {
			t.Fatalf("ListenManagement on regular file err = %v, want MODEL_GATEWAY_SOCKET_UNSAFE", err)
		}
		b, err := os.ReadFile(socket)
		if err != nil || string(b) != "sentinel" {
			t.Fatalf("regular file modified: %q, err=%v", b, err)
		}
	})

	t.Run("symlink at socket path is rejected", func(t *testing.T) {
		dir := t.TempDir()
		target := filepath.Join(dir, "target")
		if err := os.WriteFile(target, []byte("keep"), 0600); err != nil {
			t.Fatal(err)
		}
		socket := filepath.Join(dir, "model-link.sock")
		if err := os.Symlink(target, socket); err != nil {
			t.Fatal(err)
		}
		if _, _, err := ListenManagement(socket); err == nil || err.Error() != "MODEL_GATEWAY_SOCKET_UNSAFE" {
			t.Fatalf("ListenManagement on symlink err = %v, want MODEL_GATEWAY_SOCKET_UNSAFE", err)
		}
	})

	t.Run("symlink lock file is rejected", func(t *testing.T) {
		dir := t.TempDir()
		target := filepath.Join(dir, "lock-target")
		if err := os.WriteFile(target, nil, 0600); err != nil {
			t.Fatal(err)
		}
		socket := filepath.Join(dir, "model-lock.sock")
		if err := os.Symlink(target, socket+".lock"); err != nil {
			t.Fatal(err)
		}
		if _, _, err := ListenManagement(socket); err == nil {
			t.Fatal("ListenManagement accepted symlink lock file")
		}
	})

	t.Run("non-directory parent fails cleanly", func(t *testing.T) {
		fileParent := filepath.Join(t.TempDir(), "not-a-dir")
		if err := os.WriteFile(fileParent, nil, 0600); err != nil {
			t.Fatal(err)
		}
		if _, _, err := ListenManagement(filepath.Join(fileParent, "model-worker.sock")); err == nil {
			t.Fatal("ListenManagement accepted regular file as parent dir")
		}
	})
}
