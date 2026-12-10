package mcode

import (
	"errors"
	"os"

	"golang.org/x/sys/unix"
)

func privateGroupDirectory(root *os.Root, gid uint32) bool {
	if !soleUserPrivateGroup(gid) {
		return false
	}
	dir, err := root.Open(".")
	if err != nil {
		return false
	}
	defer dir.Close()
	// The group mode bits can represent an ACL mask granting access to other users.
	_, err = unix.Fgetxattr(int(dir.Fd()), "system.posix_acl_access", nil)
	return errors.Is(err, unix.ENODATA)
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
	return verifyPrivateGroup(uint32(os.Geteuid()), uint32(os.Getegid()), gid, passwd, group, nss, func() error {
		_, err := os.Lstat("/var/lib/sss/pipes/nss")
		return err
	})
}
