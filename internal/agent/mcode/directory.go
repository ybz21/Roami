//go:build !windows

package mcode

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"syscall"

	"github.com/ybz21/Roami/internal/fsguard"
)

func privateFile(info os.FileInfo) bool {
	if info == nil || !info.Mode().IsRegular() || info.Mode().Perm()&0022 != 0 || !fsguard.OwnedByCurrentUser(info) {
		return false
	}
	stat, ok := info.Sys().(*syscall.Stat_t)
	return ok && stat.Nlink == 1
}

func strictDirectory(root *os.Root, info os.FileInfo) bool {
	return fsguard.OwnedByCurrentUser(info) && info.Mode().Perm()&0022 == 0 && directoryHasNoPOSIXACL(root)
}

func ancestorDirectory(root *os.Root, info os.FileInfo, privateParent bool) bool {
	stat, ok := info.Sys().(*syscall.Stat_t)
	if !ok {
		return false
	}
	perm := info.Mode().Perm()
	if stat.Uid == 0 {
		// In a system sticky directory like /tmp, other users cannot replace our entries.
		return perm&0022 == 0 || info.Mode()&os.ModeSticky != 0
	}
	return fsguard.OwnedByCurrentUser(info) && perm&0002 == 0 &&
		(perm&0020 == 0 || privateParent || privateGroupDirectory(root, stat.Gid))
}

func sameDirectory(before, after os.FileInfo) bool {
	a, aOK := before.Sys().(*syscall.Stat_t)
	b, bOK := after.Sys().(*syscall.Stat_t)
	return aOK && bOK && a.Uid == b.Uid && a.Gid == b.Gid && os.SameFile(before, after)
}

func openDirectory(parent *os.Root, part string, allowed func(*os.Root, os.FileInfo) bool) (*os.Root, os.FileInfo, error) {
	info, err := parent.Lstat(part)
	if err != nil {
		return nil, nil, err
	}
	if !info.IsDir() {
		return nil, nil, fmt.Errorf("unsafe MCode directory %q: %w", part, os.ErrPermission)
	}
	next, err := parent.OpenRoot(part)
	if err != nil {
		return nil, nil, err
	}
	opened, err := next.Stat(".")
	if err != nil || !sameDirectory(info, opened) || opened.Mode() != info.Mode() {
		next.Close()
		return nil, nil, fmt.Errorf("MCode directory changed opening %q: %w", part, os.ErrPermission)
	}
	if !allowed(next, opened) {
		next.Close()
		return nil, nil, fmt.Errorf("unsafe MCode directory %q: %w", part, os.ErrPermission)
	}
	return next, opened, nil
}

func openHome(home string) (*os.Root, error) {
	root, _, err := walkDirectory(home, false)
	return root, err
}

func openAncestorsWithPrivacy(path string) (*os.Root, bool, error) {
	return walkDirectory(path, true)
}

func walkDirectory(path string, ancestorsOnly bool) (*os.Root, bool, error) {
	if !filepath.IsAbs(path) || filepath.Clean(path) != path || path == "/" {
		return nil, false, os.ErrInvalid
	}
	root, err := os.OpenRoot("/")
	if err != nil {
		return nil, false, err
	}
	privateParent := false
	ancestor := func(root *os.Root, info os.FileInfo) bool { return ancestorDirectory(root, info, privateParent) }
	parts := strings.Split(strings.TrimPrefix(path, "/"), "/")
	for i, part := range parts {
		allowed := strictDirectory
		if ancestorsOnly || i < len(parts)-1 {
			allowed = ancestor
		}
		next, info, err := openDirectory(root, part, allowed)
		root.Close()
		if err != nil {
			return nil, false, err
		}
		privateParent = privateParent || privateParentDirectory(next, info)
		root = next
	}
	return root, privateParent, nil
}

func storeDirectory(root *os.Root, name string) (*os.Root, error) {
	base, err := root.OpenRoot(".")
	if err != nil {
		return nil, err
	}
	for _, component := range strings.Split(name, string(filepath.Separator)) {
		next, _, err := openDirectory(base, component, strictDirectory)
		base.Close()
		if err != nil {
			return nil, err
		}
		base = next
	}
	return base, nil
}

// storeAssetDirectory walks v2/assets/... requiring a strict private v2 parent while
// allowing MCode's group-writable asset subdirectories under that private parent.
func storeAssetDirectory(root *os.Root, name string) (*os.Root, error) {
	parts := strings.Split(filepath.ToSlash(filepath.Clean(name)), "/")
	if len(parts) < 2 || parts[0] != "v2" || parts[1] != "assets" {
		return nil, os.ErrInvalid
	}
	base, err := root.OpenRoot(".")
	if err != nil {
		return nil, err
	}
	privateParent := false
	for i, component := range parts {
		if component == "" || component == "." || component == ".." {
			base.Close()
			return nil, os.ErrInvalid
		}
		allowed := func(r *os.Root, info os.FileInfo) bool {
			return privateParent && ancestorDirectory(r, info, true)
		}
		if i == 0 {
			allowed = strictDirectory
		}
		next, info, err := openDirectory(base, component, allowed)
		base.Close()
		if err != nil {
			return nil, err
		}
		if i == 0 {
			privateParent = privateParentDirectory(next, info)
		}
		base = next
	}
	return base, nil
}
