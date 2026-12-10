package mcode

import (
	"errors"
	"io"
	"os"

	"github.com/ybz21/Roami/internal/fsguard"
	"golang.org/x/sys/unix"
)

func privateGroupDirectory(root *os.Root, gid uint32) bool {
	return directoryHasNoPOSIXACL(root) && soleUserPrivateGroup(gid)
}

func privateParentDirectory(root *os.Root, info os.FileInfo) bool {
	return fsguard.OwnedByCurrentUser(info) && info.Mode().Perm()&0077 == 0 && directoryHasNoPOSIXACL(root)
}

func directoryHasNoPOSIXACL(root *os.Root) bool {
	dir, err := root.Open(".")
	if err != nil {
		return false
	}
	defer dir.Close()
	return fileHasNoPOSIXACL(dir)
}

func fileHasNoPOSIXACL(dir *os.File) bool {
	for _, name := range []string{"system.posix_acl_access", "system.posix_acl_default"} {
		_, err := unix.Fgetxattr(int(dir.Fd()), name, nil)
		if !errors.Is(err, unix.ENODATA) && !errors.Is(err, unix.EOPNOTSUPP) {
			return false
		}
	}
	return true
}

func soleUserPrivateGroup(gid uint32) bool {
	if gid == 0 || gid != uint32(os.Getegid()) {
		return false
	}
	nss, err := os.Open("/etc/nsswitch.conf")
	if err != nil {
		return false
	}
	defer nss.Close()
	passwd, err := os.Open("/etc/passwd")
	if err != nil {
		return false
	}
	defer passwd.Close()
	group, err := os.Open("/etc/group")
	if err != nil {
		return false
	}
	defer group.Close()
	var shadow io.Reader
	gshadow, err := os.Open("/etc/gshadow")
	if err == nil {
		defer gshadow.Close()
		shadow = gshadow
	} else if !errors.Is(err, os.ErrPermission) && !errors.Is(err, os.ErrNotExist) {
		return false
	}
	return verifyPrivateGroup(uint32(os.Geteuid()), uint32(os.Getegid()), gid, passwd, group, shadow, nss, func() error {
		_, err := os.Lstat("/var/lib/sss/pipes/nss")
		return err
	}, func() bool {
		return localSystemdUserDB("/run/systemd/userdb")
	})
}

func localSystemdUserDB(path string) bool {
	entries, err := os.ReadDir(path)
	if err != nil {
		return errors.Is(err, os.ErrNotExist)
	}
	for _, entry := range entries {
		if entry.Type()&os.ModeSymlink != 0 || entry.Type()&os.ModeSocket != 0 && entry.Name() != "io.systemd.DynamicUser" {
			return false
		}
	}
	return true
}
