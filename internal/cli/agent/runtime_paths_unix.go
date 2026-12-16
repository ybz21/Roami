//go:build !windows

package agent

import "path/filepath"

func bundledPythonPath(runtimeDir string) string {
	return filepath.Join(runtimeDir, "python", "bin", "python3")
}

func venvPythonPath(venvDir string) string {
	return filepath.Join(venvDir, "bin", "python")
}

func binaryName(base string) string {
	return base
}

func requiredBundleFiles() []string {
	return []string{
		"bin/roami",
		"bin/roami-term",
		"runtime/python/bin/python3",
		"runtime/requirements.txt",
		"runtime/pyproject.toml",
		"install/retire-session-entries.sh",
	}
}
