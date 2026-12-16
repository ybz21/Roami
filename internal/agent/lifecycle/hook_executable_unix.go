//go:build !windows

package agentlifecycle

import (
	"os"
	"syscall"
)

func trustedExecutableDir(dir os.FileInfo) bool {
	if !dir.IsDir() || dir.Mode().Perm()&0022 != 0 {
		return false
	}
	stat, ok := dir.Sys().(*syscall.Stat_t)
	return ok && (stat.Uid == 0 || int(stat.Uid) == os.Geteuid())
}
