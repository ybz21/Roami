// Package embedded bundles roami-term and the offline agent-runtime wheel archive
// into the single roami binary so deployments only need to mount/replace one file.
//
// At build time, scripts/build/build-single-binary.sh populates assets/ with:
//   - roami-term (target-arch static binary)
//   - agent-runtime.tar.gz (pyproject.toml, requirements.txt, wheels/*.whl)
//
// At runtime, assets are idempotently extracted under <dataDir>/embedded/<hash>/
// on first use and reused across restarts.
package embedded

import (
	"archive/tar"
	"bytes"
	"compress/gzip"
	"crypto/sha256"
	"embed"
	"encoding/hex"
	"io"
	"os"
	"path"
	"path/filepath"
	"strings"
)

//go:embed all:assets
var assetsFS embed.FS

// EnsureTermBinary extracts the embedded roami-term binary into
// <baseDir>/embedded/term-<hash>/roami-term and returns its path.
// Returns "" if no roami-term binary was embedded at build time.
func EnsureTermBinary(baseDir string) string {
	data, err := assetsFS.ReadFile("assets/roami-term")
	if err != nil || len(data) == 0 {
		return ""
	}
	sum := sha256.Sum256(data)
	dir := filepath.Join(baseDir, "embedded", "term-"+hex.EncodeToString(sum[:])[:12])
	target := filepath.Join(dir, "roami-term")
	if info, err := os.Stat(target); err == nil && info.Size() == int64(len(data)) {
		return target
	}
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return ""
	}
	tmp := target + ".tmp"
	if err := os.WriteFile(tmp, data, 0o755); err != nil {
		_ = os.Remove(tmp)
		return ""
	}
	if err := os.Rename(tmp, target); err != nil {
		_ = os.Remove(tmp)
		return ""
	}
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
	sum := sha256.Sum256(data)
	dir := filepath.Join(baseDir, "embedded", "runtime-"+hex.EncodeToString(sum[:])[:12])
	stamp := filepath.Join(dir, ".ok")
	if _, err := os.Stat(stamp); err == nil {
		return dir
	}
	if err := extractTarGz(data, dir); err != nil {
		_ = os.RemoveAll(dir)
		return ""
	}
	_ = os.WriteFile(stamp, []byte("ok"), 0o644)
	return dir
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
		clean := path.Clean("/" + strings.TrimPrefix(hdr.Name, "./"))
		clean = strings.TrimPrefix(clean, "/")
		if clean == "" || clean == "." {
			continue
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
