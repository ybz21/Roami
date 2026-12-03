package api

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/gin-gonic/gin"
	"github.com/ybz21/Roami/internal/api/internal/apitest"
	"github.com/ybz21/Roami/internal/project"
)

func projectFacadeFixture(t *testing.T) (*API, *gin.Engine, string) {
	t.Helper()
	root := t.TempDir()
	meta := apitest.OpenDB(t, root)
	store := project.NewStore(root, meta)
	repo := filepath.Join(root, "repo")
	if err := os.Mkdir(repo, 0700); err != nil {
		t.Fatal(err)
	}
	id, _ := store.Add(repo, "Test")
	gin.SetMode(gin.TestMode)
	return &API{Meta: meta, Projects: store}, gin.New(), id
}
