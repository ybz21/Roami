package apitest

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/ybz21/Roami/internal/metadb"
	storage "github.com/ybz21/Roami/internal/storage"
)

func OpenDB(t *testing.T, root string) *metadb.DB {
	t.Helper()
	db, err := storage.Open(root, storage.Options{DataDir: root})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = storage.Discard(db.Path()) })
	return metadb.NewLocal(db)
}

func RepoRoot() string {
	dir, err := filepath.Abs(".")
	if err != nil {
		panic(err)
	}
	for {
		if _, err := os.Stat(filepath.Join(dir, "go.mod")); err == nil {
			return dir
		}
		parent := filepath.Dir(dir)
		if dir == parent {
			panic("repository root not found")
		}
		dir = parent
	}
}
