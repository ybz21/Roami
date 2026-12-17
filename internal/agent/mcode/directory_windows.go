//go:build windows

package mcode

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
)

func privateFile(info os.FileInfo) bool {
	return info != nil && info.Mode().IsRegular() && info.Mode()&os.ModeSymlink == 0
}

func openSafeRoot(path string) (*os.Root, error) {
	if !filepath.IsAbs(path) || filepath.Clean(path) != path {
		return nil, os.ErrInvalid
	}
	info, err := os.Lstat(path)
	if err != nil {
		return nil, err
	}
	if !info.IsDir() || info.Mode()&os.ModeSymlink != 0 {
		return nil, fmt.Errorf("unsafe MCode directory %q: %w", path, os.ErrPermission)
	}
	return os.OpenRoot(path)
}

func openHome(home string) (*os.Root, error) {
	return openSafeRoot(home)
}

func storeDirectory(root *os.Root, name string) (*os.Root, error) {
	base, err := root.OpenRoot(".")
	if err != nil {
		return nil, err
	}
	for _, component := range strings.Split(filepath.Clean(name), string(filepath.Separator)) {
		if component == "" || component == "." {
			continue
		}
		info, err := base.Lstat(component)
		if err != nil {
			base.Close()
			return nil, err
		}
		if !info.IsDir() || info.Mode()&os.ModeSymlink != 0 {
			base.Close()
			return nil, fmt.Errorf("unsafe MCode directory %q: %w", component, os.ErrPermission)
		}
		next, err := base.OpenRoot(component)
		base.Close()
		if err != nil {
			return nil, err
		}
		base = next
	}
	return base, nil
}

func storeAssetDirectory(root *os.Root, name string) (*os.Root, error) {
	parts := strings.Split(filepath.ToSlash(filepath.Clean(name)), "/")
	if len(parts) < 2 || parts[0] != "v2" || parts[1] != "assets" {
		return nil, os.ErrInvalid
	}
	return storeDirectory(root, filepath.FromSlash(strings.Join(parts, "/")))
}
