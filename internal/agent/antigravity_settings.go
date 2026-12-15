package agent

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
)

const (
	AntigravityAltScreenAlways = "always"
	AntigravityAltScreenNever  = "never"

	antigravitySettingsFilename = "settings.json"
	maxAntigravitySettingsSize  = 1 << 20
)

// ValidAntigravityAltScreenMode reports whether mode is accepted by agy's altScreenMode setting.
func ValidAntigravityAltScreenMode(mode string) bool {
	return mode == AntigravityAltScreenAlways || mode == AntigravityAltScreenNever
}

// ReadAntigravityAltScreenMode reads altScreenMode from the user's Antigravity settings.json.
// When settings.json does not exist or omits altScreenMode, explicit is false.
func ReadAntigravityAltScreenMode() (mode string, explicit bool, err error) {
	return ReadAntigravityAltScreenModeIn(AntigravityHomeDir())
}

// ReadAntigravityAltScreenModeIn reads altScreenMode from <homeDir>/settings.json.
func ReadAntigravityAltScreenModeIn(homeDir string) (mode string, explicit bool, err error) {
	settings, _, err := readAntigravitySettingsFile(homeDir)
	if err != nil {
		return "", false, err
	}
	raw, exists := settings["altScreenMode"]
	if !exists {
		return "", false, nil
	}
	var value string
	if err := json.Unmarshal(raw, &value); err != nil || !ValidAntigravityAltScreenMode(value) {
		return "", false, nil
	}
	return value, true, nil
}

// WriteAntigravityAltScreenMode persists altScreenMode into the user's Antigravity settings.json
// while preserving all other settings keys.
func WriteAntigravityAltScreenMode(mode string) error {
	return WriteAntigravityAltScreenModeIn(AntigravityHomeDir(), mode)
}

// WriteAntigravityAltScreenModeIn persists altScreenMode into <homeDir>/settings.json.
func WriteAntigravityAltScreenModeIn(homeDir, mode string) error {
	if !ValidAntigravityAltScreenMode(mode) {
		return fmt.Errorf("INVALID_ANTIGRAVITY_SETTINGS")
	}
	path, err := antigravitySettingsFilePath(homeDir)
	if err != nil {
		return err
	}
	settings, perm, err := readAntigravitySettingsFile(homeDir)
	if err != nil {
		return err
	}
	encodedMode, err := json.Marshal(mode)
	if err != nil {
		return err
	}
	settings["altScreenMode"] = encodedMode
	data, err := json.MarshalIndent(settings, "", "  ")
	if err != nil {
		return err
	}
	data = append(data, '\n')
	if err := os.MkdirAll(filepath.Dir(path), 0700); err != nil {
		return err
	}
	tmp, err := os.CreateTemp(filepath.Dir(path), ".settings-*.tmp")
	if err != nil {
		return err
	}
	tmpPath := tmp.Name()
	defer os.Remove(tmpPath)
	if err := tmp.Chmod(perm); err != nil {
		_ = tmp.Close()
		return err
	}
	if _, err := tmp.Write(data); err != nil {
		_ = tmp.Close()
		return err
	}
	if err := tmp.Sync(); err != nil {
		_ = tmp.Close()
		return err
	}
	if err := tmp.Close(); err != nil {
		return err
	}
	return os.Rename(tmpPath, path)
}

// EnsureAntigravityDefaultAltScreenMode writes altScreenMode="always" into the user's
// Antigravity settings.json only when altScreenMode is not already explicitly configured.
func EnsureAntigravityDefaultAltScreenMode() error {
	return EnsureAntigravityDefaultAltScreenModeIn(AntigravityHomeDir())
}

// EnsureAntigravityDefaultAltScreenModeIn writes altScreenMode="always" into <homeDir>/settings.json
// only when altScreenMode is not already explicitly configured.
func EnsureAntigravityDefaultAltScreenModeIn(homeDir string) error {
	_, explicit, err := ReadAntigravityAltScreenModeIn(homeDir)
	if err != nil {
		return err
	}
	if explicit {
		return nil
	}
	return WriteAntigravityAltScreenModeIn(homeDir, AntigravityAltScreenAlways)
}

func antigravitySettingsFilePath(homeDir string) (string, error) {
	if homeDir == "" || !filepath.IsAbs(homeDir) {
		return "", fmt.Errorf("ANTIGRAVITY_SETTINGS_PATH_INVALID")
	}
	path := filepath.Join(filepath.Clean(homeDir), antigravitySettingsFilename)
	if info, err := os.Lstat(path); err == nil {
		if info.Mode()&os.ModeSymlink != 0 || !info.Mode().IsRegular() {
			return "", fmt.Errorf("ANTIGRAVITY_SETTINGS_PATH_INVALID")
		}
		if info.Size() > maxAntigravitySettingsSize {
			return "", fmt.Errorf("ANTIGRAVITY_SETTINGS_TOO_LARGE")
		}
	} else if !errors.Is(err, os.ErrNotExist) {
		return "", err
	}
	return path, nil
}

func readAntigravitySettingsFile(homeDir string) (map[string]json.RawMessage, os.FileMode, error) {
	path, err := antigravitySettingsFilePath(homeDir)
	if err != nil {
		return nil, 0600, err
	}
	file, err := os.Open(path)
	if errors.Is(err, os.ErrNotExist) {
		return map[string]json.RawMessage{}, 0600, nil
	}
	if err != nil {
		return nil, 0600, err
	}
	defer file.Close()
	info, err := file.Stat()
	if err != nil || !info.Mode().IsRegular() {
		return nil, 0600, fmt.Errorf("ANTIGRAVITY_SETTINGS_PATH_INVALID")
	}
	if info.Size() > maxAntigravitySettingsSize {
		return nil, 0600, fmt.Errorf("ANTIGRAVITY_SETTINGS_TOO_LARGE")
	}
	perm := info.Mode().Perm()
	if perm == 0 {
		perm = 0600
	}
	raw, err := io.ReadAll(io.LimitReader(file, maxAntigravitySettingsSize+1))
	if err != nil {
		return nil, perm, err
	}
	if len(raw) > maxAntigravitySettingsSize {
		return nil, perm, fmt.Errorf("ANTIGRAVITY_SETTINGS_TOO_LARGE")
	}
	if len(bytes.TrimSpace(raw)) == 0 {
		return map[string]json.RawMessage{}, perm, nil
	}
	var settings map[string]json.RawMessage
	if err := json.Unmarshal(raw, &settings); err != nil || settings == nil {
		return nil, perm, fmt.Errorf("ANTIGRAVITY_SETTINGS_INVALID")
	}
	return settings, perm, nil
}
