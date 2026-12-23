package agent

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
)

type venvReadyStamp struct {
	ManifestSHA256 string `json:"manifestSha256"`
}

func resolveVenvDir(runtimeDir, explicit string) (string, error) {
	if explicit == "" {
		explicit = os.Getenv("ROAMI_AGENT_VENV")
	}
	if explicit != "" {
		return filepath.Abs(explicit)
	}
	localVenv := filepath.Join(runtimeDir, ".venv")
	if _, err := os.Stat(venvPythonPath(localVenv)); err == nil {
		return localVenv, nil
	}
	if dirWritable(runtimeDir) {
		return localVenv, nil
	}
	base, err := userVenvCacheRoot()
	if err != nil {
		return "", err
	}
	slot := bundleVenvSlot(runtimeDir)
	return filepath.Join(base, slot), nil
}

func userVenvCacheRoot() (string, error) {
	switch runtime.GOOS {
	case "darwin":
		home, err := os.UserHomeDir()
		if err != nil {
			return "", err
		}
		return filepath.Join(home, "Library", "Application Support", "Roami", "venv"), nil
	case "windows":
		if dir := os.Getenv("LOCALAPPDATA"); dir != "" {
			return filepath.Join(dir, "Roami", "venv"), nil
		}
		cfg, err := os.UserCacheDir()
		if err != nil {
			return "", err
		}
		return filepath.Join(cfg, "Roami", "venv"), nil
	default:
		if xdg := os.Getenv("XDG_DATA_HOME"); xdg != "" {
			return filepath.Join(xdg, "roami", "venv"), nil
		}
		home, err := os.UserHomeDir()
		if err != nil {
			return "", err
		}
		return filepath.Join(home, ".local", "share", "roami", "venv"), nil
	}
}

func dirWritable(dir string) bool {
	file, err := os.CreateTemp(dir, ".roami-write-probe-*")
	if err != nil {
		return false
	}
	name := file.Name()
	_ = file.Close()
	_ = os.Remove(name)
	return true
}

func bundleManifestDigest(runtimeDir string) string {
	for _, candidate := range []string{
		filepath.Join(filepath.Dir(runtimeDir), "manifest.json"),
		filepath.Join(runtimeDir, "requirements.txt"),
	} {
		data, err := os.ReadFile(candidate)
		if err == nil && len(data) > 0 {
			sum := sha256.Sum256(data)
			return hex.EncodeToString(sum[:])
		}
	}
	return ""
}

func bundleVenvSlot(runtimeDir string) string {
	digest := bundleManifestDigest(runtimeDir)
	version := "bundle"
	manifestPath := filepath.Join(filepath.Dir(runtimeDir), "manifest.json")
	if raw, err := os.ReadFile(manifestPath); err == nil {
		var meta struct {
			Version string `json:"version"`
		}
		if json.Unmarshal(raw, &meta) == nil && meta.Version != "" {
			version = sanitizeSlotToken(meta.Version)
		}
	}
	if len(digest) >= 12 {
		return version + "-" + digest[:12]
	}
	abs, err := filepath.Abs(runtimeDir)
	if err != nil {
		abs = runtimeDir
	}
	sum := sha256.Sum256([]byte(abs))
	return version + "-" + hex.EncodeToString(sum[:6])
}

func sanitizeSlotToken(raw string) string {
	out := make([]byte, 0, len(raw))
	for i := 0; i < len(raw); i++ {
		c := raw[i]
		if (c >= 'a' && c <= 'z') || (c >= 'A' && c <= 'Z') || (c >= '0' && c <= '9') || c == '.' || c == '-' || c == '_' {
			out = append(out, c)
		}
	}
	if len(out) == 0 {
		return "bundle"
	}
	return string(out)
}

func venvIsReady(runtimeDir, venvDir string) bool {
	if _, err := os.Stat(venvPythonPath(venvDir)); err != nil {
		return false
	}
	expected := bundleManifestDigest(runtimeDir)
	if expected == "" {
		return true
	}
	raw, err := os.ReadFile(filepath.Join(venvDir, ".ready.json"))
	if err != nil {
		return false
	}
	var stamp venvReadyStamp
	if json.Unmarshal(raw, &stamp) != nil {
		return false
	}
	return stamp.ManifestSHA256 == expected
}

func writeVenvReadyStamp(runtimeDir, venvDir string) error {
	digest := bundleManifestDigest(runtimeDir)
	raw, err := json.Marshal(venvReadyStamp{ManifestSHA256: digest})
	if err != nil {
		return err
	}
	return os.WriteFile(filepath.Join(venvDir, ".ready.json"), append(raw, '\n'), 0644)
}

func isEmbeddedRuntimeDir(runtimeDir string) bool {
	_, err := os.Stat(filepath.Join(runtimeDir, ".ok"))
	return err == nil
}

// needsBundledAgentSetup reports whether a runtime directory with requirements.txt
// should (re)build venvDir from its bundled wheels.
//
// It preserves any pre-existing venv that already has a python binary unless:
//   - it is an embedded single-binary runtime whose venv is not yet stamped ready, or
//   - it already carries a .ready.json stamp whose digest no longer matches the manifest.
//
// This avoids wiping pre-built dev/custom venvs that sit alongside requirements.txt
// without a .ready.json stamp.
func needsBundledAgentSetup(runtimeDir, venvDir string) bool {
	if venvDir == "" {
		return false
	}
	if _, err := os.Stat(filepath.Join(runtimeDir, "requirements.txt")); err != nil {
		return false
	}
	if _, err := exec.LookPath(venvPythonPath(venvDir)); err != nil {
		return true
	}
	if os.Getenv("ROAMI_AGENT_VENV") != "" {
		return false
	}
	if venvIsReady(runtimeDir, venvDir) {
		return false
	}
	if isEmbeddedRuntimeDir(runtimeDir) {
		return true
	}
	_, hasStamp := os.Stat(filepath.Join(venvDir, ".ready.json"))
	return hasStamp == nil
}
