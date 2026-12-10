package mcode

import (
	"net"
	"os"
	"path/filepath"
	"testing"
)

func TestLocalSystemdUserDB(t *testing.T) {
	dir := mcodeTestDirectory(t, "")
	if !localSystemdUserDB(filepath.Join(dir, "missing")) {
		t.Fatal("missing userdb directory should be accepted")
	}

	const dynamic = "io.systemd.DynamicUser"
	listen := func(t *testing.T, name string) {
		t.Helper()
		socket, err := net.Listen("unix", filepath.Join(dir, name))
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { _ = socket.Close() })
	}
	listen(t, dynamic)
	if !localSystemdUserDB(dir) {
		t.Fatal("DynamicUser socket should be accepted")
	}
	for _, name := range []string{"io.systemd.Home", "io.systemd.Multiplexer", "custom.userdb"} {
		t.Run(name, func(t *testing.T) {
			listen(t, name)
			if localSystemdUserDB(dir) {
				t.Fatal("unexpected userdb socket was accepted")
			}
		})
	}
	alias := filepath.Join(dir, "io.systemd.Home")
	if err := os.Symlink(dynamic, alias); err != nil {
		t.Fatal(err)
	}
	if localSystemdUserDB(dir) {
		t.Fatal("symlink to a userdb socket was accepted")
	}
}
