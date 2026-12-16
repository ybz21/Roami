//go:build windows

package agentlifecycle

import "os"

func trustedExecutableDir(dir os.FileInfo) bool {
	return dir.IsDir() && dir.Mode()&os.ModeSymlink == 0
}
