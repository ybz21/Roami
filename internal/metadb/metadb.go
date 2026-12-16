// Package metadb adapts core storage for the existing Web stores.
package metadb

import (
	"database/sql"
	"fmt"
	"log"
	"os"

	"github.com/ybz21/Roami/internal/storage"
)

// Mode 是后端此刻的台账形态。
type Mode string

const (
	// ModeSQLite 直连 meta.db，读写正常。
	ModeSQLite Mode = "sqlite"
	// ModeLegacy 打开数据库失败时 退回旧的 JSON 台账。
	// 功能一个不掉，只是项目卡看不到会话历史。
	ModeLegacy Mode = "legacy-json"
)

// Info 是 `roami db status --json` 的输出。
type Info struct {
	Path      string         `json:"path"`
	Version   int            `json:"schemaVersion"`
	MinCompat int            `json:"minCompatible"`
	Journal   string         `json:"journalMode"`
	CLI       string         `json:"cliVersion"`
	Rows      map[string]int `json:"rows,omitempty"`
}

// DB 是台账连接。Mode()==ModeLegacy 时 SQL() 为 nil，调用方走旧路径。
type DB struct {
	local *storage.DB
	db    *sql.DB
	mode  Mode
	info  Info
	why   string
}

func (d *DB) Mode() Mode   { return d.mode }
func (d *DB) Info() Info   { return d.info }
func (d *DB) Why() string  { return d.why }
func (d *DB) SQL() *sql.DB { return d.db }
func (d *DB) OK() bool     { return d != nil && d.mode == ModeSQLite && d.db != nil }

// NewLocal binds an already resolved platform database without consulting process environment.
func NewLocal(d *storage.DB) *DB {
	if d == nil {
		return legacy("local database is unavailable")
	}
	v, _ := d.Version()
	return &DB{db: d.DB, local: d, mode: ModeSQLite, info: Info{Path: d.Path(), Version: v, MinCompat: 1, Journal: "wal"}}
}

// Open uses the same storage paths and schema as the CLI.
func Open() *DB {
	paths, err := storage.ResolvePaths("", "")
	if err != nil {
		return legacy(err.Error())
	}
	db, err := storage.Open(paths.Home, storage.Options{HomeDir: paths.Home, DataDir: paths.Data})
	if err != nil {
		return legacy(err.Error())
	}
	return NewLocal(db)
}

func legacy(why string) *DB {
	log.Printf("台账：退回 JSON 文件 —— %s", why)
	return &DB{mode: ModeLegacy, why: why}
}

func (d *DB) Tx(fn func(*sql.Tx) error) error {
	if !d.OK() {
		return fmt.Errorf("metadb: 未直连（%s）", d.why)
	}
	return d.local.Tx(fn)
}

func (d *DB) Exec(q string, args ...any) (sql.Result, error) {
	if !d.OK() {
		return nil, fmt.Errorf("metadb: 未直连（%s）", d.why)
	}
	return d.local.Exec(q, args...)
}

// Query / QueryRow 直接透传：WAL 下读不阻塞写，也不需要串行。
func (d *DB) Query(q string, args ...any) (*sql.Rows, error) {
	if !d.OK() {
		return nil, fmt.Errorf("metadb: 未直连（%s）", d.why)
	}
	return d.db.Query(q, args...)
}

func (d *DB) QueryRow(q string, args ...any) *sql.Row { return d.db.QueryRow(q, args...) }

// Reimport 报告是否要求重新收编旧 JSON（逃生口，正常不设）。
func Reimport() bool {
	return os.Getenv("ROAMI_METADB_REIMPORT") == "1" || os.Getenv("ROAM_METADB_REIMPORT") == "1"
}
