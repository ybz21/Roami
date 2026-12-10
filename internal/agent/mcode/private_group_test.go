package mcode

import (
	"cmp"
	"errors"
	"fmt"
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
		name                         string
		accounts, group, shadow, nss string
		ids                          []uint32
		socketErr                    func() error
		valid                        bool
	}{
		{name: "private group with inactive SSSD", valid: true},
		{name: "explicit sole member", group: "ai:x:1000:ai\n", valid: true},
		{name: "local compat", nss: "passwd: compat\ngroup: compat systemd\ninitgroups: files\n", valid: true},
		{name: "disabled group login", group: "ai:x:1000:\n", shadow: "other:hash-present:other:other\nai:!:ai:ai\n", valid: true},
		{name: "usable group password", group: "ai:hash-present:1000:\n"},
		{name: "unlocked shadow password", shadow: "ai:hash-present::\n"},
		{name: "extra shadow admin", shadow: "ai:!!:ai,other:\n"},
		{name: "extra shadow member", shadow: "ai:!:ai:ai,other\n"},
		{name: "malformed shadow", shadow: "ai:!:ai\n"},
		{name: "duplicate shadow group", shadow: "ai:!::\nai:!::other\n"},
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
		{name: "missing passwd sources", nss: "group: files\n"},
		{name: "only systemd", nss: "passwd: files\ngroup: systemd\n"},
		{name: "duplicate group sources", nss: nss + "group: files\n"},
		{name: "duplicate initgroups sources", nss: nss + "initgroups: files\ninitgroups: files\n"},
		{name: "remote initgroups", nss: nss + "initgroups: files ldap\n"},
		{name: "malformed NSS", nss: nss + "initgroups\n"},
		{name: "malformed accounts", accounts: accounts + "bad-record\n"},
		{name: "invalid UID", accounts: accounts + "other:x:-3:1001::/:/bin/sh\n"},
		{name: "invalid primary GID", accounts: accounts + "other:x:1001:4294967296::/:/bin/sh\n"},
		{name: "malformed group", group: group + "other:x:bogus:\n"},
		{name: "compat remote groups", group: group + "+:::\n", nss: "passwd: files\ngroup: compat\n"},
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
			var shadow io.Reader
			if tc.shadow != "" {
				shadow = strings.NewReader(tc.shadow)
			}
			if got := verifyPrivateGroup(1000, egid, gid, p, g, shadow, n, socketErr, func() bool { return true }); got != tc.valid {
				t.Fatalf("verified = %t, want %t", got, tc.valid)
			}
		})
	}
	for _, source := range []string{"ldap", "nis", "nisplus", "winbind", "hesiod", "mymachines", "db", "unknown"} {
		t.Run(source, func(t *testing.T) {
			if verifyPrivateGroup(1000, 1000, 1000, strings.NewReader(accounts), strings.NewReader(group), nil,
				strings.NewReader("passwd: files\ngroup: files "+source+"\n"), func() error { return os.ErrNotExist }, func() bool { return true }) {
				t.Fatal("verified a group with an unexpected NSS source")
			}
		})
	}
	for i, name := range []string{"accounts", "group", "gshadow", "nsswitch"} {
		t.Run(name+" read error", func(t *testing.T) {
			readers := []io.Reader{strings.NewReader(accounts), strings.NewReader(group), strings.NewReader("ai:!::\n"), strings.NewReader(nss)}
			readers[i] = io.MultiReader(readers[i], iotest.ErrReader(errors.New("read failed")))
			if verifyPrivateGroup(1000, 1000, 1000, readers[0], readers[1], readers[2], readers[3],
				func() error { return os.ErrNotExist }, func() bool { return true }) {
				t.Fatal("verified a group without reading the complete local configuration")
			}
		})
	}
}

func TestLocalAccountSourceActions(t *testing.T) {
	for _, tc := range []struct {
		name, passwd, group string
		valid               bool
	}{
		{"merge group", "files", "files [SUCCESS=merge] systemd", true},
		{"multiple actions", "files [NOTFOUND=return UNAVAIL=continue] sss", "files", true},
		{"actions on separate sources", "files sss [NOTFOUND=return]", "files [SUCCESS=merge] systemd [UNAVAIL=return] sss", true},
		{"mixed case and negation", "files[ !TryAgain\t=\tCoNtInUe ]sss", "compat", true},
		{"unclosed bracket", "files [", "files", false},
		{"unclosed action", "files [SUCCESS=merge", "files", false},
		{"stray closing bracket", "files ]", "files", false},
		{"empty bracket", "files []", "files", false},
		{"whitespace only", "files [ \t ]", "files", false},
		{"invalid status", "files [BOGUS=return]", "files", false},
		{"invalid action", "files [SUCCESS=bogus]", "files", false},
		{"invalid second action", "files [SUCCESS=return UNAVAIL]", "files", false},
		{"nested brackets", "files [[SUCCESS=return]]", "files", false},
		{"multiple brackets for one source", "files [SUCCESS=return] [UNAVAIL=continue]", "files", false},
		{"leading bracket", "[SUCCESS=merge] files", "files", false},
		{"remote after bracket", "files", "files [SUCCESS=merge] ldap", false},
		{"remote before bracket", "files", "ldap [SUCCESS=merge] files", false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			nss := strings.NewReader(fmt.Sprintf("passwd: %s\ngroup: %s\n", tc.passwd, tc.group))
			got := localAccountSources(nss, 1000, func() error { return os.ErrNotExist }, func() bool { return true })
			if got != tc.valid {
				t.Fatalf("local sources = %t, want %t", got, tc.valid)
			}
		})
	}
}

func TestSystemdAccountSources(t *testing.T) {
	const local = "passwd: files\ngroup: files\n"
	for _, tc := range []struct {
		name    string
		nss     string
		gid     uint32
		localDB bool
		valid   bool
	}{
		{"files only with high GID", local, 60000, false, true},
		{"local initgroups userdb", local + "initgroups: files systemd\n", 59999, true, true},
		{"reserved boundary", local + "initgroups: files [SUCCESS=merge] systemd\n", 60000, true, false},
		{"homed GID", "passwd: files systemd\ngroup: files\n", 60001, true, false},
		{"dynamic GID", "passwd: files\ngroup: files systemd\n", 61184, true, false},
		{"non-local group userdb", "passwd: files\ngroup: files [SUCCESS=merge] systemd\n", 1000, false, false},
		{"non-local initgroups userdb", local + "initgroups: files systemd\n", 1000, false, false},
		{"inactive initgroups SSSD", local + "initgroups: files sss\n", 1000, false, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			got := localAccountSources(strings.NewReader(tc.nss), tc.gid, func() error { return os.ErrNotExist }, func() bool { return tc.localDB })
			if got != tc.valid {
				t.Fatalf("local sources = %t, want %t", got, tc.valid)
			}
		})
	}
	if localAccountSources(strings.NewReader(local+"initgroups: files sss [NOTFOUND=return]\n"), 1000, func() error { return nil }, func() bool { return true }) {
		t.Fatal("accepted active SSSD in initgroups")
	}
}
