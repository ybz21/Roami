package swarm

import (
	"bytes"
	"context"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/gin-gonic/gin"
	swarmapi "github.com/ybz21/Roami/internal/api/swarm"
	"github.com/ybz21/Roami/internal/runtime"
	"github.com/ybz21/Roami/internal/storage"
	swarmcore "github.com/ybz21/Roami/internal/swarm"
)

func TestGovernanceCLIEndToEnd(t *testing.T) {
	gin.SetMode(gin.TestMode)
	tmp := t.TempDir()
	projectDir := filepath.Join(tmp, "repo")
	if err := os.MkdirAll(projectDir, 0755); err != nil {
		t.Fatalf("mkdir projectDir: %v", err)
	}
	store, err := swarmcore.OpenStore(storage.Paths{
		Home:     tmp,
		Data:     tmp,
		Database: filepath.Join(tmp, "database"),
	})
	if err != nil {
		t.Fatalf("OpenStore: %v", err)
	}
	defer store.Close()

	svc := swarmcore.NewService(swarmcore.ServiceOptions{Store: store})
	engine := gin.New()
	swarmapi.MountLocal(engine, svc)
	srv := httptest.NewServer(engine)
	defer srv.Close()

	rt := runtime.Runtime{HomeDir: tmp, DataDir: tmp}
	client := NewV2HTTPClient(srv.URL, srv.Client())
	run := func(args ...string) (string, error) {
		var out bytes.Buffer
		err := RunV2WithClient(context.Background(), client, rt, args, &out)
		return out.String(), err
	}

	// 1. new --slug & member add --slug
	out, err := run("new", "宣传团队", "--slug", "promo", "--dir", projectDir)
	if err != nil || !strings.Contains(out, "slug=promo") {
		t.Fatalf("new --slug: err=%v out=%s", err, out)
	}
	swarms, err := store.ListSwarms(swarmcore.SwarmFilter{})
	if err != nil || len(swarms) != 1 {
		t.Fatalf("ListSwarms: %+v, err=%v", swarms, err)
	}
	swarmID := swarms[0].ID

	out, err = run("member", "add", "Main", "--role", "main", "--executor", "claude", "--swarm", swarmID)
	if err != nil || !strings.Contains(out, "slug=main") {
		t.Fatalf("member add main: err=%v out=%s", err, out)
	}
	out, err = run("member", "add", "数据分析", "--slug", "data", "--executor", "codex", "--swarm", swarmID)
	if err != nil || !strings.Contains(out, "slug=data") {
		t.Fatalf("member add data: err=%v out=%s", err, out)
	}

	// 2. slug rename & member slug-rename
	out, err = run("slug", "rename", "growth", "--swarm", swarmID)
	if err != nil || !strings.Contains(out, "growth") {
		t.Fatalf("slug rename: err=%v out=%s", err, out)
	}
	out, err = run("member", "slug-rename", "data", "metrics", "--swarm", swarmID)
	if err != nil || !strings.Contains(out, "metrics") {
		t.Fatalf("member slug-rename: err=%v out=%s", err, out)
	}

	// 3. submit --kind (with warning) + artifacts ls/archive/unarchive/rm + artifact alias
	docPath := filepath.Join(projectDir, "notes.md")
	if err := os.WriteFile(docPath, []byte("# notes"), 0644); err != nil {
		t.Fatalf("write notes: %v", err)
	}
	out, err = run("submit", "--file", "notes.md", "--summary", "调研记录", "--kind", "evidence", "--swarm", swarmID, "--as", "metrics")
	if err != nil || !strings.Contains(out, "evidence") || !strings.Contains(out, "警告:") {
		t.Fatalf("submit --kind: err=%v out=%s", err, out)
	}
	arts, err := svc.ListArtifacts(context.Background(), swarmID, swarmcore.ArtifactFilter{Kind: "evidence"})
	if err != nil || len(arts) != 1 {
		t.Fatalf("ListArtifacts: %+v, err=%v", arts, err)
	}
	artID := arts[0].ID

	out, err = run("artifact", "ls", "--kind", "evidence", "--archived", "active", "--swarm", swarmID)
	if err != nil || !strings.Contains(out, artID) {
		t.Fatalf("artifact ls: err=%v out=%s", err, out)
	}
	out, err = run("artifacts", "archive", artID, "--swarm", swarmID)
	if err != nil || !strings.Contains(out, "已归档") {
		t.Fatalf("artifacts archive: err=%v out=%s", err, out)
	}
	out, err = run("artifacts", "unarchive", artID, "--swarm", swarmID)
	if err != nil || !strings.Contains(out, "已取消归档") {
		t.Fatalf("artifacts unarchive: err=%v out=%s", err, out)
	}
	out, err = run("artifacts", "rm", artID, "--swarm", swarmID)
	if err != nil || !strings.Contains(out, "已移除") {
		t.Fatalf("artifacts rm: err=%v out=%s", err, out)
	}

	// 4. memory write / read / append / compact / status
	out, err = run("memory", "write", "--scope", "team", "--content", "# Team\n- [2026-12-21] baseline\n", "--swarm", swarmID, "--as", "main")
	if err != nil || !strings.Contains(out, "MEMORY.md") {
		t.Fatalf("memory write: err=%v out=%s", err, out)
	}
	out, err = run("memory", "read", "--scope", "team", "--swarm", swarmID)
	if err != nil || !strings.Contains(out, "baseline") {
		t.Fatalf("memory read: err=%v out=%s", err, out)
	}
	out, err = run("memory", "append", "--scope", "member", "[2026-12-21] CLI tip", "--swarm", swarmID, "--as", "metrics")
	if err != nil || !strings.Contains(out, "AGENTS.md") {
		t.Fatalf("memory append: err=%v out=%s", err, out)
	}
	out, err = run("memory", "compact", "--scope", "team", "--swarm", swarmID, "--as", "main")
	if err != nil {
		t.Fatalf("memory compact: err=%v out=%s", err, out)
	}
	out, err = run("memory", "status", "--swarm", swarmID)
	if err != nil || !strings.Contains(out, "team") || !strings.Contains(out, "member:metrics") {
		t.Fatalf("memory status: err=%v out=%s", err, out)
	}

	// 5. P1-5: In member mode (ROAMI_SWARM_ID + ROAMI_MEMBER_ID), --as impersonation is rejected.
	t.Setenv(envSwarmID, swarmID)
	t.Setenv(envMemberID, "metrics")
	if _, err := run("memory", "write", "--scope", "team", "--content", "# forge", "--as", "main"); err == nil || !strings.Contains(err.Error(), "SWARM_SCOPE_MISMATCH") {
		t.Fatalf("expected SWARM_SCOPE_MISMATCH when impersonating main via --as in member mode, got err=%v", err)
	}
	// Passing own identity in --as or omitting --as still works.
	if _, err := run("memory", "append", "--scope", "member", "[2026-12-21] own tip"); err != nil {
		t.Fatalf("member mode self memory append failed: %v", err)
	}
}
