package envcfg

import (
	"os"
	"path/filepath"
	"testing"
)

func clearPathEnvs(t *testing.T) {
	t.Helper()
	for _, key := range []string{
		"ROAMI_HOME", "ROAM_HOME", "TTMUX_HOME",
		"ROAMI_DATA", "ROAMI_DATA_DIR", "ROAM_DATA", "TTMUX_DATA",
		"ROAMI_CONFIG", "ROAM_CONFIG",
		"ROAMI_DATABASE_DIR", "ROAM_DATABASE_DIR",
		"ROAMI_BACKUP_DIR", "ROAM_BACKUP_DIR",
	} {
		t.Setenv(key, "")
	}
}

func TestBridgeAliases(t *testing.T) {
	t.Setenv("ROAM_ENVCFG_ONLY_OLD", "from-old")
	t.Setenv("ROAMI_ENVCFG_ONLY_OLD", "")
	t.Setenv("ROAMI_ENVCFG_ONLY_NEW", "from-new")
	t.Setenv("ROAM_ENVCFG_ONLY_NEW", "")
	t.Setenv("ROAM_ENVCFG_BOTH", "old-val")
	t.Setenv("ROAMI_ENVCFG_BOTH", "new-val")
	t.Setenv("ROAM_ENVCFG_EMPTY", "")
	t.Setenv("ROAMI_ENVCFG_EMPTY", "")

	BridgeAliases()
	BridgeAliases() // idempotent

	if got := os.Getenv("ROAMI_ENVCFG_ONLY_OLD"); got != "from-old" {
		t.Errorf("ROAMI_ENVCFG_ONLY_OLD = %q, want %q", got, "from-old")
	}
	if got := os.Getenv("ROAM_ENVCFG_ONLY_NEW"); got != "from-new" {
		t.Errorf("ROAM_ENVCFG_ONLY_NEW = %q, want %q", got, "from-new")
	}
	if got := os.Getenv("ROAMI_ENVCFG_BOTH"); got != "new-val" {
		t.Errorf("ROAMI_ENVCFG_BOTH = %q, want %q", got, "new-val")
	}
	if got := os.Getenv("ROAM_ENVCFG_BOTH"); got != "old-val" {
		t.Errorf("ROAM_ENVCFG_BOTH = %q, want %q", got, "old-val")
	}
	if got := os.Getenv("ROAMI_ENVCFG_EMPTY"); got != "" {
		t.Errorf("ROAMI_ENVCFG_EMPTY = %q, want empty", got)
	}
}

func TestFirst(t *testing.T) {
	t.Setenv("ENVCFG_A", "")
	t.Setenv("ENVCFG_B", "second")
	t.Setenv("ENVCFG_C", "third")

	if got := First("ENVCFG_A", "ENVCFG_B", "ENVCFG_C"); got != "second" {
		t.Errorf("First = %q, want %q", got, "second")
	}
	if got := First("ENVCFG_A", "ENVCFG_MISSING"); got != "" {
		t.Errorf("First(empty/missing) = %q, want empty", got)
	}
	if got := First(); got != "" {
		t.Errorf("First() = %q, want empty", got)
	}
}

func TestString(t *testing.T) {
	t.Setenv("ENVCFG_STR", "")
	if got := String("ENVCFG_STR", "default"); got != "default" {
		t.Errorf("String(empty) = %q, want %q", got, "default")
	}
	t.Setenv("ENVCFG_STR", "custom")
	if got := String("ENVCFG_STR", "default"); got != "custom" {
		t.Errorf("String(set) = %q, want %q", got, "custom")
	}
}

func TestRoami(t *testing.T) {
	t.Setenv("ROAMI_TEST_KEY", "")
	t.Setenv("ROAM_TEST_KEY", "")
	if got := Roami("TEST_KEY", "fallback"); got != "fallback" {
		t.Errorf("Roami(unset) = %q, want %q", got, "fallback")
	}

	t.Setenv("ROAM_TEST_KEY", "legacy")
	if got := Roami("TEST_KEY", "fallback"); got != "legacy" {
		t.Errorf("Roami(legacy) = %q, want %q", got, "legacy")
	}

	t.Setenv("ROAMI_TEST_KEY", "primary")
	if got := Roami("TEST_KEY", "fallback"); got != "primary" {
		t.Errorf("Roami(both) = %q, want %q", got, "primary")
	}
}

func TestBool(t *testing.T) {
	cases := []struct {
		name     string
		value    string
		fallback bool
		want     bool
	}{
		{name: "empty fallback false", value: "", fallback: false, want: false},
		{name: "empty fallback true", value: "", fallback: true, want: true},
		{name: "1", value: "1", fallback: false, want: true},
		{name: "true upper trimmed", value: " TRUE ", fallback: false, want: true},
		{name: "yes", value: "Yes", fallback: false, want: true},
		{name: "on", value: "on", fallback: false, want: true},
		{name: "0", value: "0", fallback: true, want: false},
		{name: "false upper trimmed", value: " False ", fallback: true, want: false},
		{name: "no", value: "no", fallback: true, want: false},
		{name: "off", value: "OFF", fallback: true, want: false},
		{name: "invalid keeps fallback true", value: "maybe", fallback: true, want: true},
		{name: "invalid keeps fallback false", value: "maybe", fallback: false, want: false},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Setenv("ENVCFG_BOOL", tc.value)
			if got := Bool("ENVCFG_BOOL", tc.fallback); got != tc.want {
				t.Errorf("Bool(%q, %v) = %v, want %v", tc.value, tc.fallback, got, tc.want)
			}
		})
	}
}

func TestRoamiBool(t *testing.T) {
	t.Setenv("ROAMI_TEST_FLAG", "")
	t.Setenv("ROAM_TEST_FLAG", "")
	if got := RoamiBool("TEST_FLAG", true); !got {
		t.Errorf("RoamiBool(unset, true) = false, want true")
	}

	t.Setenv("ROAM_TEST_FLAG", "yes")
	if got := RoamiBool("TEST_FLAG", false); !got {
		t.Errorf("RoamiBool(ROAM=yes, false) = false, want true")
	}

	t.Setenv("ROAMI_TEST_FLAG", "0")
	if got := RoamiBool("TEST_FLAG", true); got {
		t.Errorf("RoamiBool(ROAMI=0, ROAM=yes) = true, want false")
	}
}

func TestInt(t *testing.T) {
	cases := []struct {
		name     string
		value    string
		fallback int
		want     int
	}{
		{name: "empty", value: "", fallback: 42, want: 42},
		{name: "positive", value: "10", fallback: 42, want: 10},
		{name: "zero", value: "0", fallback: 42, want: 0},
		{name: "negative trimmed", value: " -7 ", fallback: 42, want: -7},
		{name: "invalid", value: "abc", fallback: 42, want: 42},
		{name: "float", value: "3.14", fallback: 42, want: 42},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Setenv("ENVCFG_INT", tc.value)
			if got := Int("ENVCFG_INT", tc.fallback); got != tc.want {
				t.Errorf("Int(%q, %d) = %d, want %d", tc.value, tc.fallback, got, tc.want)
			}
		})
	}
}

func TestHomeDirPrecedence(t *testing.T) {
	clearPathEnvs(t)
	userHome, err := os.UserHomeDir()
	if err != nil {
		t.Fatalf("UserHomeDir: %v", err)
	}
	wantDefault := filepath.Join(userHome, ".roami")
	if got := HomeDir(); got != wantDefault {
		t.Errorf("HomeDir(default) = %q, want %q", got, wantDefault)
	}

	t.Setenv("TTMUX_HOME", "/tmp/ttmux-home")
	if got := HomeDir(); got != "/tmp/ttmux-home" {
		t.Errorf("HomeDir(TTMUX_HOME) = %q, want /tmp/ttmux-home", got)
	}

	t.Setenv("ROAM_HOME", "/tmp/roam-home")
	if got := HomeDir(); got != "/tmp/roam-home" {
		t.Errorf("HomeDir(ROAM_HOME) = %q, want /tmp/roam-home", got)
	}

	t.Setenv("ROAMI_HOME", "/tmp/roami-home")
	if got := HomeDir(); got != "/tmp/roami-home" {
		t.Errorf("HomeDir(ROAMI_HOME) = %q, want /tmp/roami-home", got)
	}
}

func TestDataDirPrecedence(t *testing.T) {
	clearPathEnvs(t)
	t.Setenv("ROAMI_HOME", "/tmp/resolved-home")

	if got := DataDir(""); got != "/tmp/resolved-home" {
		t.Errorf("DataDir(empty) = %q, want /tmp/resolved-home", got)
	}
	if got := DataDir("/tmp/explicit-home"); got != "/tmp/explicit-home" {
		t.Errorf("DataDir(explicit) = %q, want /tmp/explicit-home", got)
	}

	t.Setenv("TTMUX_DATA", "/tmp/ttmux-data")
	if got := DataDir("/tmp/explicit-home"); got != "/tmp/ttmux-data" {
		t.Errorf("DataDir(TTMUX_DATA) = %q, want /tmp/ttmux-data", got)
	}

	t.Setenv("ROAM_DATA", "/tmp/roam-data")
	if got := DataDir("/tmp/explicit-home"); got != "/tmp/roam-data" {
		t.Errorf("DataDir(ROAM_DATA) = %q, want /tmp/roam-data", got)
	}

	t.Setenv("ROAMI_DATA_DIR", "/tmp/roami-data-dir")
	if got := DataDir("/tmp/explicit-home"); got != "/tmp/roami-data-dir" {
		t.Errorf("DataDir(ROAMI_DATA_DIR) = %q, want /tmp/roami-data-dir", got)
	}

	t.Setenv("ROAMI_DATA", "/tmp/roami-data")
	if got := DataDir("/tmp/explicit-home"); got != "/tmp/roami-data" {
		t.Errorf("DataDir(ROAMI_DATA) = %q, want /tmp/roami-data", got)
	}
}

func TestConfigPathPrecedence(t *testing.T) {
	clearPathEnvs(t)
	t.Setenv("ROAMI_HOME", "/tmp/resolved-home")

	if got := ConfigPath(""); got != filepath.Join("/tmp/resolved-home", "config.yaml") {
		t.Errorf("ConfigPath(empty) = %q, want /tmp/resolved-home/config.yaml", got)
	}
	if got := ConfigPath("/tmp/explicit-home"); got != filepath.Join("/tmp/explicit-home", "config.yaml") {
		t.Errorf("ConfigPath(explicit) = %q, want /tmp/explicit-home/config.yaml", got)
	}

	t.Setenv("ROAM_CONFIG", "/tmp/roam.yaml")
	if got := ConfigPath("/tmp/explicit-home"); got != "/tmp/roam.yaml" {
		t.Errorf("ConfigPath(ROAM_CONFIG) = %q, want /tmp/roam.yaml", got)
	}

	t.Setenv("ROAMI_CONFIG", "/tmp/roami.yaml")
	if got := ConfigPath("/tmp/explicit-home"); got != "/tmp/roami.yaml" {
		t.Errorf("ConfigPath(ROAMI_CONFIG) = %q, want /tmp/roami.yaml", got)
	}
}

func TestDatabaseAndBackupDirDoNotFallbackToRoamPrefix(t *testing.T) {
	clearPathEnvs(t)
	t.Setenv("ROAM_DATABASE_DIR", "/tmp/roam-db")
	t.Setenv("ROAM_BACKUP_DIR", "/tmp/roam-backup")

	if got := DatabaseDir(); got != "" {
		t.Errorf("DatabaseDir() with ROAM_DATABASE_DIR = %q, want empty", got)
	}
	if got := BackupDir(); got != "" {
		t.Errorf("BackupDir() with ROAM_BACKUP_DIR = %q, want empty", got)
	}

	t.Setenv("ROAMI_DATABASE_DIR", "/tmp/roami-db")
	t.Setenv("ROAMI_BACKUP_DIR", "/tmp/roami-backup")
	if got := DatabaseDir(); got != "/tmp/roami-db" {
		t.Errorf("DatabaseDir() = %q, want /tmp/roami-db", got)
	}
	if got := BackupDir(); got != "/tmp/roami-backup" {
		t.Errorf("BackupDir() = %q, want /tmp/roami-backup", got)
	}
}
