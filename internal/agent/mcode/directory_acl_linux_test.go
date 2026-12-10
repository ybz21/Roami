package mcode

import (
	"encoding/binary"
	"errors"
	"os"
	"path/filepath"
	"testing"

	"golang.org/x/sys/unix"
)

func setDirectoryACL(t *testing.T, path, attribute string) {
	t.Helper()
	// Linux POSIX ACL xattrs use version 2 and little-endian tag, permission, and ID entries.
	const undefinedID = ^uint32(0)
	acl := binary.LittleEndian.AppendUint32(nil, 2)
	for _, entry := range []struct {
		tag, perm uint16
		id        uint32
	}{
		{0x01, 7, undefinedID}, // Owner.
		{0x02, 7, 65534},       // Named user.
		{0x04, 0, undefinedID}, // Owning group.
		{0x10, 7, undefinedID}, // Mask.
		{0x20, 0, undefinedID}, // Other.
	} {
		acl = binary.LittleEndian.AppendUint16(acl, entry.tag)
		acl = binary.LittleEndian.AppendUint16(acl, entry.perm)
		acl = binary.LittleEndian.AppendUint32(acl, entry.id)
	}
	if err := unix.Setxattr(path, attribute, acl, 0); errors.Is(err, unix.EOPNOTSUPP) {
		t.Skip("filesystem does not support POSIX ACLs")
	} else if err != nil {
		t.Fatal(err)
	}
}

func TestScopedProfileRejectsPOSIXACLs(t *testing.T) {
	for _, attribute := range []string{"system.posix_acl_access", "system.posix_acl_default"} {
		for _, path := range []string{".roami", ".roami/agents", ".roami/agents/mcode", ".roami/agents/mcode/v2"} {
			t.Run(path+"/"+attribute, func(t *testing.T) {
				parent, mode := t.TempDir(), os.FileMode(0700)
				if path == ".roami" {
					if !soleUserPrivateGroup(uint32(os.Getegid())) {
						t.Skip("host has no verified Linux user private group")
					}
					parent, mode = mcodeTestDirectory(t, "/tmp"), 0775
					setDirectoryMode(t, parent, 0755)
				}
				data := filepath.Join(parent, ".roami")
				target := filepath.Join(parent, path)
				if err := os.MkdirAll(filepath.Join(data, "agents", "mcode", "v2"), 0700); err != nil {
					t.Fatal(err)
				}
				setDirectoryACL(t, target, attribute)
				setDirectoryMode(t, target, mode)
				for _, err := range []error{EnsureScopedProfile(data), WriteScopedHooks(data, nil)} {
					if !errors.Is(err, os.ErrPermission) {
						t.Fatalf("want ACL rejection, got %v", err)
					}
				}
				requireDirectoryMode(t, target, mode)
			})
		}
	}
}

func TestPOSIXACLPreventsPrivateDirectoryTrust(t *testing.T) {
	for _, attribute := range []string{"system.posix_acl_access", "system.posix_acl_default"} {
		t.Run(attribute, func(t *testing.T) {
			parent := t.TempDir()
			path := filepath.Join(parent, "directory")
			if err := os.Mkdir(path, 0700); err != nil {
				t.Fatal(err)
			}
			root, err := os.OpenRoot(path)
			if err != nil {
				t.Fatal(err)
			}
			defer root.Close()
			info, err := root.Stat(".")
			if err != nil || !privateParentDirectory(root, info) || !strictDirectory(root, info) {
				t.Fatalf("plain private directory was rejected: %v", err)
			}

			setDirectoryACL(t, path, attribute)
			setDirectoryMode(t, path, 0700)
			info, err = root.Stat(".")
			if err != nil {
				t.Fatal(err)
			}
			if privateParentDirectory(root, info) {
				t.Fatal("directory with ACL was trusted as a private ancestor")
			}
			if strictDirectory(root, info) {
				t.Fatal("directory with ACL passed strict store validation")
			}
			setDirectoryMode(t, path, 0755)
			info, err = root.Stat(".")
			if err != nil {
				t.Fatal(err)
			}
			if _, err := tightenProfileDirectory(root, info); !errors.Is(err, os.ErrPermission) {
				t.Fatalf("profile with ACL was eligible for chmod: %v", err)
			}
			requireDirectoryMode(t, path, 0755)
		})
	}
}
