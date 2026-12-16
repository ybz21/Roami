package storage

import (
	"database/sql"
	"errors"
	"os"
	"path/filepath"
	"testing"

	corestorage "github.com/ybz21/Roami/internal/storage"
)

func testPaths(t *testing.T) corestorage.Paths {
	t.Helper()
	root := t.TempDir()
	return corestorage.Paths{
		Home:     root,
		Data:     root,
		Database: filepath.Join(root, "database"),
		Backup:   filepath.Join(root, "backups"),
	}
}

func openTestGatewayDB(t *testing.T) *corestorage.DB {
	t.Helper()
	db, err := Open(testPaths(t))
	if err != nil {
		t.Fatalf("Open() error = %v", err)
	}
	t.Cleanup(func() { _ = db.Close() })
	return db
}

func TestMigrationsReturnsDefensiveCopy(t *testing.T) {
	steps := Migrations()
	if len(steps) != 8 {
		t.Fatalf("len(Migrations()) = %d, want 8", len(steps))
	}
	for i, step := range steps {
		if step.Version != i+1 {
			t.Errorf("step[%d].Version = %d, want %d", i, step.Version, i+1)
		}
		if step.Name == "" || step.SQL == "" {
			t.Errorf("step[%d] has empty Name or SQL", i)
		}
	}

	steps[0].Name = "mutated"
	fresh := Migrations()
	if fresh[0].Name == "mutated" {
		t.Fatalf("Migrations() returned shared backing slice")
	}
}

func TestOpenRegistersAndMigratesGatewayDB(t *testing.T) {
	paths := testPaths(t)
	db, err := Open(paths)
	if err != nil {
		t.Fatalf("Open() error = %v", err)
	}
	t.Cleanup(func() { _ = db.Close() })

	wantPath := filepath.Join(paths.Database, "models", "gateway.db")
	if db.Path() != wantPath {
		t.Fatalf("db.Path() = %q, want %q", db.Path(), wantPath)
	}

	version, err := db.Version()
	if err != nil {
		t.Fatalf("db.Version() error = %v", err)
	}
	if version != 8 {
		t.Fatalf("db.Version() = %d, want 8", version)
	}

	catalog, err := paths.Catalog()
	if err != nil {
		t.Fatalf("paths.Catalog() error = %v", err)
	}
	var found bool
	for _, entry := range catalog.Databases {
		if entry.ID == "model-gateway" && entry.Kind == "model-gateway" && entry.Owner == "go-model-gateway" && entry.State == "ready" {
			found = true
			break
		}
	}
	if !found {
		t.Fatalf("model-gateway not registered in catalog: %+v", catalog.Databases)
	}

	// Verify v8 observation column and v6 daily usage schema are usable.
	if _, err := db.Exec(`INSERT INTO gateway_calls(id,day,timezone,role,model,session_id,request_id,started_ms,state,currency,price_json,observation_request_id)
		VALUES('c1','2026-12-16','UTC','roami','m1','s1','r1',100,'done','USD','{}','obs-1')`); err != nil {
		t.Fatalf("insert gateway_calls failed: %v", err)
	}
	if _, err := db.Exec(`INSERT INTO gateway_daily_usage(day,timezone,role,model,currency,agent_kind,source,requests,input_tokens,output_tokens,cache_read_tokens,cost_nano,unknown,usage_unknown,failed,source_id)
		VALUES('2026-12-16','UTC','roami','m1','USD','roami','api',1,10,20,0,100,0,0,0,'src-1')`); err != nil {
		t.Fatalf("insert gateway_daily_usage failed: %v", err)
	}
}

func TestOpenReturnsEnsureError(t *testing.T) {
	root := t.TempDir()
	blocker := filepath.Join(root, "blocked-home")
	if err := os.WriteFile(blocker, []byte("file"), 0o600); err != nil {
		t.Fatalf("WriteFile() error = %v", err)
	}
	paths := corestorage.Paths{
		Home:     blocker,
		Data:     blocker,
		Database: filepath.Join(blocker, "database"),
		Backup:   filepath.Join(blocker, "backups"),
	}
	if _, err := Open(paths); err == nil {
		t.Fatalf("Open() with file as Home succeeded, want error")
	}
}

func TestMigrationsUpgradeDataFromEarlierSchemas(t *testing.T) {
	dbPath := filepath.Join(t.TempDir(), "upgrade.db")
	allSteps := Migrations()

	// Seed v2 data to test v3 legacy CLI attribution backfill.
	dbV2, err := corestorage.OpenFile(dbPath, allSteps[:2], corestorage.Options{})
	if err != nil {
		t.Fatalf("OpenFile(v2) error = %v", err)
	}
	if _, err := dbV2.Exec(`INSERT INTO gateway_calls(id,day,timezone,role,model,session_id,request_id,started_ms,state,currency,price_json)
		VALUES('legacy-1','2026-12-16','UTC','cli_claude','m1','s1','r1',1,'done','USD','{}'),
		      ('normal-1','2026-12-16','UTC','main','m1','s2','r2',2,'done','USD','{}')`); err != nil {
		t.Fatalf("seed v2 gateway_calls error = %v", err)
	}
	_ = dbV2.Close()

	// Upgrade to v5 and seed daily_usage to test v6 table rebuild with source_id.
	dbV5, err := corestorage.OpenFile(dbPath, allSteps[:5], corestorage.Options{})
	if err != nil {
		t.Fatalf("OpenFile(v5) error = %v", err)
	}
	if _, err := dbV5.Exec(`INSERT INTO gateway_daily_usage(day,timezone,role,model,currency,agent_kind,source,requests,input_tokens,output_tokens,cache_read_tokens,cost_nano,unknown,usage_unknown,failed)
		VALUES('2026-12-16','UTC','main','m1','USD','roami','direct',2,100,50,10,500,0,0,0)`); err != nil {
		t.Fatalf("seed v5 gateway_daily_usage error = %v", err)
	}
	_ = dbV5.Close()

	// Finish migration to v8.
	dbV8, err := corestorage.OpenFile(dbPath, allSteps, corestorage.Options{})
	if err != nil {
		t.Fatalf("OpenFile(v8) error = %v", err)
	}
	t.Cleanup(func() { _ = dbV8.Close() })

	var agentKind, keyID string
	if err := dbV8.QueryRow(`SELECT agent_kind, key_id FROM gateway_calls WHERE id='legacy-1'`).Scan(&agentKind, &keyID); err != nil {
		t.Fatalf("query legacy-1 error = %v", err)
	}
	if agentKind != "claude" || keyID != "legacy" {
		t.Fatalf("legacy-1 attribution = (%q, %q), want (claude, legacy)", agentKind, keyID)
	}

	if err := dbV8.QueryRow(`SELECT agent_kind, key_id FROM gateway_calls WHERE id='normal-1'`).Scan(&agentKind, &keyID); err != nil {
		t.Fatalf("query normal-1 error = %v", err)
	}
	if agentKind != "roami" || keyID != "" {
		t.Fatalf("normal-1 attribution = (%q, %q), want (roami, '')", agentKind, keyID)
	}

	var requests int
	var sourceID string
	if err := dbV8.QueryRow(`SELECT requests, source_id FROM gateway_daily_usage WHERE day='2026-12-16' AND model='m1'`).Scan(&requests, &sourceID); err != nil {
		t.Fatalf("query gateway_daily_usage error = %v", err)
	}
	if requests != 2 || sourceID != "" {
		t.Fatalf("daily usage = (%d, %q), want (2, '')", requests, sourceID)
	}
}

func TestCatalogLoadSaveAndRollback(t *testing.T) {
	db := openTestGatewayDB(t)

	if _, err := LoadCatalog(db); !errors.Is(err, sql.ErrNoRows) {
		t.Fatalf("LoadCatalog() initial error = %v, want sql.ErrNoRows", err)
	}

	reconcileCalled := 0
	if err := SaveCatalog(db, []byte(`{"version":1}`), func(tx *sql.Tx) error {
		reconcileCalled++
		_, err := tx.Exec(`INSERT INTO gateway_route_anchors(model_id,fingerprint,anchor) VALUES('m1','fp1','a1')`)
		return err
	}); err != nil {
		t.Fatalf("SaveCatalog() insert error = %v", err)
	}
	if reconcileCalled != 1 {
		t.Fatalf("reconcileCalled = %d, want 1", reconcileCalled)
	}

	got, err := LoadCatalog(db)
	if err != nil {
		t.Fatalf("LoadCatalog() error = %v", err)
	}
	if got != `{"version":1}` {
		t.Fatalf("LoadCatalog() = %q, want %q", got, `{"version":1}`)
	}

	// Update existing catalog row.
	if err := SaveCatalog(db, []byte(`{"version":2}`), func(tx *sql.Tx) error { return nil }); err != nil {
		t.Fatalf("SaveCatalog() update error = %v", err)
	}
	got, err = LoadCatalog(db)
	if err != nil || got != `{"version":2}` {
		t.Fatalf("LoadCatalog() after update = (%q, %v), want (%q, nil)", got, err, `{"version":2}`)
	}

	// Reconcile failure must roll back both anchor mutation and catalog write.
	wantErr := errors.New("reconcile boom")
	err = SaveCatalog(db, []byte(`{"version":3}`), func(tx *sql.Tx) error {
		if _, execErr := tx.Exec(`DELETE FROM gateway_route_anchors WHERE model_id='m1'`); execErr != nil {
			return execErr
		}
		return wantErr
	})
	if !errors.Is(err, wantErr) {
		t.Fatalf("SaveCatalog() reconcile error = %v, want %v", err, wantErr)
	}
	got, err = LoadCatalog(db)
	if err != nil || got != `{"version":2}` {
		t.Fatalf("catalog changed after failed reconcile: (%q, %v)", got, err)
	}
	anchors := RouteAnchors{DB: db}
	if fp, anchor := anchors.Load("m1"); fp != "fp1" || anchor != "a1" {
		t.Fatalf("anchor was not rolled back: (%q, %q)", fp, anchor)
	}
}

func TestRouteAnchorsSaveLoadAndPrune(t *testing.T) {
	db := openTestGatewayDB(t)
	anchors := RouteAnchors{DB: db}

	if fp, anchor := anchors.Load("missing"); fp != "" || anchor != "" {
		t.Fatalf("Load(missing) = (%q, %q), want empty", fp, anchor)
	}

	if err := anchors.Save("m1", "fp-1", "route-a"); err != nil {
		t.Fatalf("Save(m1) error = %v", err)
	}
	if err := anchors.Save("m2", "fp-2", "route-b"); err != nil {
		t.Fatalf("Save(m2) error = %v", err)
	}
	if err := anchors.Save("m3", "fp-3", "route-c"); err != nil {
		t.Fatalf("Save(m3) error = %v", err)
	}

	// Overwrite existing model anchor.
	if err := anchors.Save("m1", "fp-1b", "route-a2"); err != nil {
		t.Fatalf("Save(m1 update) error = %v", err)
	}
	if fp, anchor := anchors.Load("m1"); fp != "fp-1b" || anchor != "route-a2" {
		t.Fatalf("Load(m1) = (%q, %q), want (fp-1b, route-a2)", fp, anchor)
	}

	// Retain only m1 and m3 via SaveCatalog reconcile hook.
	if err := SaveCatalog(db, []byte(`{"models":["m1","m3"]}`), func(tx *sql.Tx) error {
		return PruneRouteAnchors(tx, map[string]bool{"m1": true, "m3": true})
	}); err != nil {
		t.Fatalf("SaveCatalog(PruneRouteAnchors) error = %v", err)
	}

	if fp, anchor := anchors.Load("m1"); fp != "fp-1b" || anchor != "route-a2" {
		t.Fatalf("m1 should remain, got (%q, %q)", fp, anchor)
	}
	if fp, anchor := anchors.Load("m2"); fp != "" || anchor != "" {
		t.Fatalf("m2 should be pruned, got (%q, %q)", fp, anchor)
	}
	if fp, anchor := anchors.Load("m3"); fp != "fp-3" || anchor != "route-c" {
		t.Fatalf("m3 should remain, got (%q, %q)", fp, anchor)
	}

	// Empty retained map prunes all remaining anchors.
	if err := db.Tx(func(tx *sql.Tx) error {
		return PruneRouteAnchors(tx, map[string]bool{})
	}); err != nil {
		t.Fatalf("PruneRouteAnchors(empty) error = %v", err)
	}
	if fp, anchor := anchors.Load("m1"); fp != "" || anchor != "" {
		t.Fatalf("m1 should be pruned on empty retain map, got (%q, %q)", fp, anchor)
	}
	if fp, anchor := anchors.Load("m3"); fp != "" || anchor != "" {
		t.Fatalf("m3 should be pruned on empty retain map, got (%q, %q)", fp, anchor)
	}
}

func TestPruneRouteAnchorsQueryError(t *testing.T) {
	dbPath := filepath.Join(t.TempDir(), "empty.db")
	db, err := corestorage.OpenFile(dbPath, nil, corestorage.Options{})
	if err != nil {
		t.Fatalf("OpenFile() error = %v", err)
	}
	t.Cleanup(func() { _ = db.Close() })

	err = db.Tx(func(tx *sql.Tx) error {
		return PruneRouteAnchors(tx, map[string]bool{"m1": true})
	})
	if err == nil {
		t.Fatalf("PruneRouteAnchors() on schema without gateway_route_anchors succeeded, want error")
	}
}
