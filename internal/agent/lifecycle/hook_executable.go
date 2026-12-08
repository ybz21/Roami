package agentlifecycle

import (
	"os"
	"os/exec"
	"path/filepath"
	"syscall"
)

func stableHookExecutable(executable string) string {
	original, err := os.Stat(executable)
	if err != nil || !original.Mode().IsRegular() {
		return executable
	}
	sameExecutable := func(path string) bool {
		if !filepath.IsAbs(path) {
			return false
		}
		candidate, err := os.Stat(path)
		return err == nil && os.SameFile(original, candidate)
	}
	bin := filepath.Dir(executable)
	releases := filepath.Dir(filepath.Dir(bin))
	if filepath.Base(executable) == "roami" && filepath.Base(bin) == "bin" && filepath.Base(releases) == "releases" {
		current := filepath.Join(filepath.Dir(releases), "current", "bin", "roami")
		if sameExecutable(current) {
			return current
		}
	}
	if home, err := os.UserHomeDir(); err == nil {
		local := filepath.Join(home, ".local", "bin", "roami")
		if sameExecutable(local) {
			return local
		}
	}
	if path, err := exec.LookPath("roami"); err == nil && sameExecutable(path) {
		dir, err := os.Stat(filepath.Dir(path))
		if err == nil && dir.IsDir() && dir.Mode().Perm()&0022 == 0 {
			if stat, ok := dir.Sys().(*syscall.Stat_t); ok && (stat.Uid == 0 || int(stat.Uid) == os.Geteuid()) {
				return path
			}
		}
	}
	return executable
}
