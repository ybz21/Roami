//go:build windows

package agent

import "path/filepath"

func bundledPythonPath(runtimeDir string) string {
	return filepath.Join(runtimeDir, "python", "python.exe")
}

func venvPythonPath(venvDir string) string {
	return filepath.Join(venvDir, "Scripts", "python.exe")
}

func binaryName(base string) string {
	return base + ".exe"
}

func requiredBundleFiles() []string {
	return []string{
		"bin/roami.exe",
		"bin/roami-term.exe",
		"runtime/python/python.exe",
		"runtime/requirements.txt",
		"runtime/pyproject.toml",
	}
}
