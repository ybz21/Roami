// Package embedded bundles roami-term and the offline agent-runtime wheel archive
// into the single roami binary so deployments only need to mount/replace one file.
//
// At build time, scripts/build/build-single-binary.sh populates assets/ with:
//   - roami-term (target-arch static binary)
//   - agent-runtime.tar.gz (pyproject.toml, requirements.txt, wheels/*.whl)
//
// At runtime, assets are atomically extracted under <dataDir>/embedded/<hash>/
// on first use and reused across restarts.
package embedded

import (
	"archive/tar"
	"bytes"
	"compress/gzip"
	"crypto/sha256"
	"embed"
	"encoding/hex"
	"fmt"
	"io"
	"os"
	"path"
	"path/filepath"
	"runtime"
	"strings"
)

//go:embed all:assets
var assetsFS embed.FS

func termBinaryName() string {
	if runtime.GOOS == "windows" {
		return "roami-term.exe"
	}
	return "roami-term"
}

// EnsureTermBinary extracts the embedded roami-term binary into
// <baseDir>/embedded/term-<hash>/roami-term and returns its path.
// Returns "" if no roami-term binary was embedded at build time.
func EnsureTermBinary(baseDir string) string {
	binName := termBinaryName()
	data, err := assetsFS.ReadFile("assets/" + binName)
	if err != nil || len(data) == 0 {
		return ""
	}
	return ensureTermBytes(baseDir, binName, data)
}

func ensureTermBytes(baseDir, binName string, data []byte) string {
	sum := sha256.Sum256(data)
	parent := filepath.Join(baseDir, "embedded")
	keep := "term-" + hex.EncodeToString(sum[:])[:12]
	dir := filepath.Join(parent, keep)
	target := filepath.Join(dir, binName)
	if info, err := os.Stat(target); err == nil && info.Size() == int64(len(data)) {
		pruneStaleDirs(parent, "term-", keep)
		return target
	}
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return ""
	}
	tmp, err := os.CreateTemp(dir, ".roami-term-*")
	if err != nil {
		return ""
	}
	tmpPath := tmp.Name()
	if _, err := tmp.Write(data); err != nil {
		_ = tmp.Close()
		_ = os.Remove(tmpPath)
		return ""
	}
	if err := tmp.Chmod(0o755); err != nil {
		_ = tmp.Close()
		_ = os.Remove(tmpPath)
		return ""
	}
	if err := tmp.Close(); err != nil {
		_ = os.Remove(tmpPath)
		return ""
	}
	if err := os.Rename(tmpPath, target); err != nil {
		_ = os.Remove(tmpPath)
		if info, statErr := os.Stat(target); statErr == nil && info.Size() == int64(len(data)) {
			pruneStaleDirs(parent, "term-", keep)
			return target
		}
		return ""
	}
	pruneStaleDirs(parent, "term-", keep)
	return target
}

// EnsureAgentRuntime extracts the embedded offline agent-runtime.tar.gz archive
// into <baseDir>/embedded/runtime-<hash>/ and returns that directory.
// Returns "" if no agent-runtime archive was embedded at build time.
func EnsureAgentRuntime(baseDir string) string {
	data, err := assetsFS.ReadFile("assets/agent-runtime.tar.gz")
	if err != nil || len(data) == 0 {
		return ""
	}
	return ensureAgentRuntimeBytes(baseDir, data)
}

func ensureAgentRuntimeBytes(baseDir string, data []byte) string {
	sum := sha256.Sum256(data)
	parent := filepath.Join(baseDir, "embedded")
	keep := "runtime-" + hex.EncodeToString(sum[:])[:12]
	dir := filepath.Join(parent, keep)
	stamp := filepath.Join(dir, ".ok")
	if _, err := os.Stat(stamp); err == nil {
		pruneStaleDirs(parent, "runtime-", keep)
		return dir
	}
	if err := os.MkdirAll(parent, 0o755); err != nil {
		return ""
	}
	tmpDir, err := os.MkdirTemp(parent, ".runtime-*")
	if err != nil {
		return ""
	}
	if err := extractTarGz(data, tmpDir); err != nil {
		_ = os.RemoveAll(tmpDir)
		return ""
	}
	if err := os.WriteFile(filepath.Join(tmpDir, ".ok"), []byte("ok"), 0o644); err != nil {
		_ = os.RemoveAll(tmpDir)
		return ""
	}
	if err := os.Rename(tmpDir, dir); err != nil {
		_ = os.RemoveAll(tmpDir)
		if _, statErr := os.Stat(stamp); statErr == nil {
			pruneStaleDirs(parent, "runtime-", keep)
			return dir
		}
		return ""
	}
	pruneStaleDirs(parent, "runtime-", keep)
	return dir
}

func pruneStaleDirs(parent, prefix, keep string) {
	entries, err := os.ReadDir(parent)
	if err != nil {
		return
	}
	for _, entry := range entries {
		name := entry.Name()
		if !entry.IsDir() || name == keep || !strings.HasPrefix(name, prefix) {
			continue
		}
		_ = os.RemoveAll(filepath.Join(parent, name))
	}
}

func extractTarGz(raw []byte, dst string) error {
	gz, err := gzip.NewReader(bytes.NewReader(raw))
	if err != nil {
		return err
	}
	defer gz.Close()
	tr := tar.NewReader(gz)
	for {
		hdr, err := tr.Next()
		if err == io.EOF {
			return nil
		}
		if err != nil {
			return err
		}
		name := strings.TrimPrefix(hdr.Name, "./")
		clean := path.Clean(name)
		if clean == "" || clean == "." {
			continue
		}
		if clean == ".." || strings.HasPrefix(clean, "../") || strings.HasPrefix(clean, "/") || strings.Contains(clean, "\\") {
			return fmt.Errorf("embedded: invalid archive entry %q", hdr.Name)
		}
		target := filepath.Join(dst, filepath.FromSlash(clean))
		if hdr.Typeflag == tar.TypeDir {
			if err := os.MkdirAll(target, 0o755); err != nil {
				return err
			}
			continue
		}
		if hdr.Typeflag != tar.TypeReg {
			continue
		}
		if err := os.MkdirAll(filepath.Dir(target), 0o755); err != nil {
			return err
		}
		mode := os.FileMode(0o644)
		if hdr.Mode&0o111 != 0 {
			mode = 0o755
		}
		f, err := os.OpenFile(target, os.O_CREATE|os.O_WRONLY|os.O_TRUNC, mode)
		if err != nil {
			return err
		}
		_, copyErr := io.Copy(f, tr)
		closeErr := f.Close()
		if copyErr != nil {
			return copyErr
		}
		if closeErr != nil {
			return closeErr
		}
	}
}
