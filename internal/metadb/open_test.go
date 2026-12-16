package metadb

import (
	"os"
	"path/filepath"
	"testing"

	storage "github.com/ybz21/Roami/internal/storage"
)

func TestOpenUsesStorageLayoutWithSeparateRuntimeData(t *testing.T) {
	home, data := t.TempDir(), t.TempDir()
	t.Setenv("ROAMI_HOME", home)
	t.Setenv("ROAMI_DATA", data)
	t.Setenv("ROAMI_DATABASE_DIR", filepath.Join(home, "database"))
	paths, err := storage.ResolvePaths(home, data)
	if err != nil {
		t.Fatal(err)
	}
	want := paths.MainPath()
	db := Open()
	if !db.OK() || db.Info().Path != want {
		t.Fatalf("database at %q with status %q, want %q", db.Info().Path, db.Why(), want)
	}
}

func TestOpenDegradesWhenDatabaseDirectoryIsUnavailable(t *testing.T) {
	root := t.TempDir()
	blocked := filepath.Join(root, "file")
	if err := os.WriteFile(blocked, nil, 0600); err != nil {
		t.Fatal(err)
	}
	t.Setenv("ROAMI_HOME", root)
	t.Setenv("ROAMI_DATA", root)
	t.Setenv("ROAMI_DATABASE_DIR", filepath.Join(blocked, "database"))
	db := Open()
	if db.OK() || db.Mode() != ModeLegacy || db.Why() == "" {
		t.Fatalf("expected a database fallback with its reason, got %s (%s)", db.Mode(), db.Why())
	}
}

func TestOpenRespectsLegacyEnvAliasesWithoutRuntime(t *testing.T) {
	home, data := t.TempDir(), t.TempDir()
	dbDir := filepath.Join(home, "custom-db")
	t.Setenv("ROAMI_HOME", "")
	t.Setenv("ROAMI_DATA", "")
	t.Setenv("ROAMI_DATA_DIR", "")
	t.Setenv("ROAMI_DATABASE_DIR", dbDir)
	t.Setenv("ROAM_HOME", home)
	t.Setenv("ROAM_DATA", data)

	paths, err := storage.ResolvePaths("", "")
	if err != nil {
		t.Fatal(err)
	}
	db := Open()
	if !db.OK() || db.Info().Path != paths.MainPath() {
		t.Fatalf("database at %q with status %q, want %q", db.Info().Path, db.Why(), paths.MainPath())
	}
}

func TestReimportAcceptsBothEnvPrefixes(t *testing.T) {
	t.Setenv("ROAMI_METADB_REIMPORT", "")
	t.Setenv("ROAM_METADB_REIMPORT", "")
	if Reimport() {
		t.Fatal("expected Reimport false when unset")
	}
	t.Setenv("ROAMI_METADB_REIMPORT", "1")
	if !Reimport() {
		t.Fatal("expected Reimport true for ROAMI_METADB_REIMPORT=1")
	}
	t.Setenv("ROAMI_METADB_REIMPORT", "")
	t.Setenv("ROAM_METADB_REIMPORT", "1")
	if !Reimport() {
		t.Fatal("expected Reimport true for ROAM_METADB_REIMPORT=1")
	}
}
