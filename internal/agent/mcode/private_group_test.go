package mcode

import (
	"cmp"
	"errors"
	"io"
	"os"
	"strings"
	"testing"
	"testing/iotest"
)

func TestVerifyPrivateGroup(t *testing.T) {
	const accounts = "root:x:0:0:root:/root:/bin/bash\nai:x:1000:1000:AI:/home/ai:/bin/bash\n"
	const group = "root:x:0:\nai:x:1000:\n"
	const nss = "# Sources\npasswd: files systemd\ngroup: files systemd sss # optional\n"
	tests := []struct {
		name                 string
		accounts, group, nss string
		ids                  []uint32
		socketErr            func() error
		valid                bool
	}{
		{name: "private group with inactive SSSD", valid: true},
		{name: "explicit sole member", group: "ai:x:1000:ai\n", valid: true},
		{name: "local compat", nss: "group: compat systemd\n", valid: true},
		{name: "extra member", group: "ai:x:1000:ai,other\n"},
		{name: "other primary user", accounts: accounts + "other:x:1001:1000::/:/bin/sh\n"},
		{name: "ambiguous user name", accounts: accounts + "ai:x:1001:1001::/:/bin/sh\n"},
		{name: "different primary group", accounts: "ai:x:1000:1001::/:/bin/sh\n"},
		{name: "missing user", accounts: "other:x:1001:1001::/:/bin/sh\n"},
		{name: "different group name", group: "other:x:1000:\n"},
		{name: "missing group", group: "root:x:0:\n"},
		{name: "ambiguous group", group: group + "other:x:1000:other\n"},
		{name: "zero group ID", ids: []uint32{0, 0}},
		{name: "different effective group ID", ids: []uint32{1000, 1001}},
		{name: "active SSSD", socketErr: func() error { return nil }},
		{name: "inaccessible SSSD socket", socketErr: func() error { return os.ErrPermission }},
		{name: "remote accounts", nss: "passwd: files ldap\ngroup: files\n"},
		{name: "missing group sources", nss: "passwd: files\n"},
		{name: "only systemd", nss: "group: systemd\n"},
		{name: "duplicate group sources", nss: nss + "group: files\n"},
		{name: "malformed NSS", nss: "group\n"},
		{name: "malformed accounts", accounts: accounts + "bad-record\n"},
		{name: "invalid UID", accounts: accounts + "other:x:-3:1001::/:/bin/sh\n"},
		{name: "invalid primary GID", accounts: accounts + "other:x:1001:4294967296::/:/bin/sh\n"},
		{name: "malformed group", group: group + "other:x:bogus:\n"},
		{name: "compat remote groups", group: group + "+:::\n", nss: "group: compat\n"},
		{name: "compat remote users", accounts: accounts + "+::::::\n", nss: "passwd: compat\ngroup: files\n"},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			egid, gid := uint32(1000), uint32(1000)
			if tc.ids != nil {
				gid, egid = tc.ids[0], tc.ids[1]
			}
			socketErr := tc.socketErr
			if socketErr == nil {
				socketErr = func() error { return os.ErrNotExist }
			}
			p := strings.NewReader(cmp.Or(tc.accounts, accounts))
			g := strings.NewReader(cmp.Or(tc.group, group))
			n := strings.NewReader(cmp.Or(tc.nss, nss))
			if got := verifyPrivateGroup(1000, egid, gid, p, g, n, socketErr); got != tc.valid {
				t.Fatalf("verified = %t, want %t", got, tc.valid)
			}
		})
	}
	for _, source := range []string{"ldap", "nis", "nisplus", "winbind", "hesiod", "db", "unknown"} {
		t.Run(source, func(t *testing.T) {
			if verifyPrivateGroup(1000, 1000, 1000, strings.NewReader(accounts), strings.NewReader(group),
				strings.NewReader("group: files "+source+"\n"), func() error { return os.ErrNotExist }) {
				t.Fatal("verified a group with an unexpected NSS source")
			}
		})
	}
	for i, name := range []string{"accounts", "group", "nsswitch"} {
		t.Run(name+" read error", func(t *testing.T) {
			readers := []io.Reader{strings.NewReader(accounts), strings.NewReader(group), strings.NewReader(nss)}
			readers[i] = io.MultiReader(readers[i], iotest.ErrReader(errors.New("read failed")))
			if verifyPrivateGroup(1000, 1000, 1000, readers[0], readers[1], readers[2], func() error { return os.ErrNotExist }) {
				t.Fatal("verified a group without reading the complete local configuration")
			}
		})
	}
}
