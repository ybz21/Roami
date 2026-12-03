// Package apitest provides isolated fixtures for API tests.
package apitest

import (
	"path/filepath"
	"strings"
	"testing"

	metadb "github.com/ybz21/Roami/internal/storage"
)

func IsolateStorage(t *testing.T, root string) {
	t.Helper()
	for _, prefix := range []string{"ROAMI", "ROAM", "TTMUX"} {
		for _, suffix := range []string{"HOME", "DATA", "CONFIG", "DATABASE_DIR", "BACKUP_DIR"} {
			t.Setenv(prefix+"_"+suffix, "")
		}
	}
	t.Setenv("ROAMI_HOME", root)
	t.Setenv("ROAMI_DATA", root)
	t.Setenv("ROAMI_DATABASE_DIR", filepath.Join(root, "database"))
	t.Setenv("ROAMI_BACKUP_DIR", filepath.Join(root, "backups"))
	t.Setenv("ROAMI_CONFIG", filepath.Join(root, "config.yaml"))
	p, e := metadb.ResolvePaths("", "")
	if e != nil {
		t.Fatal(e)
	}
	for _, path := range []string{p.Home, p.Data, p.Database, p.Backup} {
		rel, e := filepath.Rel(root, path)
		if e != nil || rel == ".." || strings.HasPrefix(rel, ".."+string(filepath.Separator)) || filepath.IsAbs(rel) {
			t.Fatalf("test escaped instance: %s", path)
		}
	}
}
