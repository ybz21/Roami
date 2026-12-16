// Package envcfg centralizes Roami process environment lookups and legacy alias bridging.
package envcfg

import (
	"os"
	"path/filepath"
	"strconv"
	"strings"
)

const (
	newPrefix = "ROAMI_"
	oldPrefix = "ROAM_"
)

// Canonical environment variable keys for Roami instance paths.
const (
	KeyHome        = "ROAMI_HOME"
	KeyData        = "ROAMI_DATA"
	KeyDataDir     = "ROAMI_DATA_DIR"
	KeyDatabaseDir = "ROAMI_DATABASE_DIR"
	KeyBackupDir   = "ROAMI_BACKUP_DIR"
	KeyConfig      = "ROAMI_CONFIG"
)

// BridgeAliases mirrors non-empty ROAMI_* and ROAM_* variables to their counterpart
// when the counterpart is unset or empty. Idempotent; call once at startup.
func BridgeAliases() {
	for _, kv := range os.Environ() {
		key, val, ok := strings.Cut(kv, "=")
		if !ok || val == "" {
			continue
		}
		switch {
		case strings.HasPrefix(key, newPrefix):
			if old := oldPrefix + strings.TrimPrefix(key, newPrefix); os.Getenv(old) == "" {
				_ = os.Setenv(old, val)
			}
		case strings.HasPrefix(key, oldPrefix):
			if nw := newPrefix + strings.TrimPrefix(key, oldPrefix); os.Getenv(nw) == "" {
				_ = os.Setenv(nw, val)
			}
		}
	}
}

// First returns the first non-empty environment value among keys, or "".
func First(keys ...string) string {
	for _, key := range keys {
		if v := os.Getenv(key); v != "" {
			return v
		}
	}
	return ""
}

// String returns the environment value for key, or fallback when unset or empty.
func String(key, fallback string) string {
	if v := os.Getenv(key); v != "" {
		return v
	}
	return fallback
}

// Roami returns ROAMI_<suffix>, then ROAM_<suffix>, or fallback when neither is set.
func Roami(suffix, fallback string) string {
	if v := First(newPrefix+suffix, oldPrefix+suffix); v != "" {
		return v
	}
	return fallback
}

// Bool parses key as a boolean (1/true/yes/on vs 0/false/no/off, case-insensitive).
// Returns fallback when unset, empty, or unrecognized.
func Bool(key string, fallback bool) bool {
	return parseBool(os.Getenv(key), fallback)
}

// RoamiBool parses ROAMI_<suffix>, then ROAM_<suffix>, as a boolean.
// Returns fallback when neither is set or the resolved value is unrecognized.
func RoamiBool(suffix string, fallback bool) bool {
	return parseBool(Roami(suffix, ""), fallback)
}

func parseBool(raw string, fallback bool) bool {
	switch strings.ToLower(strings.TrimSpace(raw)) {
	case "1", "true", "yes", "on":
		return true
	case "0", "false", "no", "off":
		return false
	default:
		return fallback
	}
}

// Int parses key as a base-10 integer, returning fallback when unset, empty, or invalid.
func Int(key string, fallback int) int {
	raw := strings.TrimSpace(os.Getenv(key))
	if raw == "" {
		return fallback
	}
	n, err := strconv.Atoi(raw)
	if err != nil {
		return fallback
	}
	return n
}

// HomeDir resolves the Roami home directory: ROAMI_HOME > ROAM_HOME > TTMUX_HOME > ~/.roami.
func HomeDir() string {
	if d := First(KeyHome, "ROAM_HOME", "TTMUX_HOME"); d != "" {
		return d
	}
	home, _ := os.UserHomeDir()
	return filepath.Join(home, ".roami")
}

// DataDir resolves the Roami data directory:
// ROAMI_DATA > ROAMI_DATA_DIR > ROAM_DATA > TTMUX_DATA > home (or HomeDir() when home is empty).
func DataDir(home string) string {
	if d := First(KeyData, KeyDataDir, "ROAM_DATA", "TTMUX_DATA"); d != "" {
		return d
	}
	if home != "" {
		return home
	}
	return HomeDir()
}

// ConfigPath resolves the Roami configuration file path:
// ROAMI_CONFIG > ROAM_CONFIG > <home>/config.yaml (using HomeDir() when home is empty).
func ConfigPath(home string) string {
	if p := Roami("CONFIG", ""); p != "" {
		return p
	}
	if home == "" {
		home = HomeDir()
	}
	return filepath.Join(home, "config.yaml")
}

// DatabaseDir returns the explicit ROAMI_DATABASE_DIR override, or "".
// Intentionally does not fall back to ROAM_DATABASE_DIR.
func DatabaseDir() string {
	return os.Getenv(KeyDatabaseDir)
}

// BackupDir returns the explicit ROAMI_BACKUP_DIR override, or "".
// Intentionally does not fall back to ROAM_BACKUP_DIR.
func BackupDir() string {
	return os.Getenv(KeyBackupDir)
}
