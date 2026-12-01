package plugin

import (
	"net"
	"os"
	"path/filepath"
	"testing"
)

func TestDaemonSocketCleanupPreservesListener(t *testing.T) {
	socket := filepath.Join(t.TempDir(), "daemon.sock")
	listener, err := net.ListenUnix("unix", &net.UnixAddr{Name: socket, Net: "unix"})
	if err != nil {
		t.Fatal(err)
	}
	defer listener.Close()
	listener.SetUnlinkOnClose(false)
	if err := removeDeadDaemonSocket(socket); err == nil {
		t.Fatal("cleanup accepted an existing listener")
	}
	if _, err := os.Stat(socket); err != nil {
		t.Fatal(err)
	}
	if err := listener.Close(); err != nil {
		t.Fatal(err)
	}
	if err := removeDeadDaemonSocket(socket); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(socket); !os.IsNotExist(err) {
		t.Fatalf("stale socket still exists: %v", err)
	}
}
