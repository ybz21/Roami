package db

import (
	"encoding/json"
	"flag"
	"fmt"
	"os"
	"path/filepath"

	clihelp "github.com/ybz21/Roami/internal/cli/help"
	"github.com/ybz21/Roami/internal/cli/instance"
	"github.com/ybz21/Roami/internal/server/config"
	metadb "github.com/ybz21/Roami/internal/storage"
	runtime "github.com/ybz21/Roami/internal/terminal/tmux"
)

func RunCLI(args []string, version string, runSessionEngine func([]string) int, newReceiptOwner func(runtime.Runtime) DormantReceiptOwner) int {
	sub := "status"
	if len(args) > 0 {
		sub = args[0]
		args = args[1:]
	}
	if sub == "help" || sub == "--help" || sub == "-h" {
		_ = clihelp.GroupPage("db").Render(os.Stdout)
		return 0
	}
	if sub == "prune" {
		if len(args) == 2 && args[0] == "dormant" && clihelp.IsHelp(args[1]) {
			_ = clihelp.GuidePage("db prune dormant").Render(os.Stdout)
			return 0
		}
		rt := runtime.NewReadOnly()
		owner := newReceiptOwner(rt)
		if err := PruneDormant(rt, args, owner, os.Stdout); err != nil {
			fmt.Fprintln(os.Stderr, err)
			return 1
		}
		return 0
	}
	fs := clihelp.NewCommandFlags("db " + sub)
	asJSON := fs.Bool("json", false, "JSON")
	layout := fs.Bool("layout", false, "迁移旧数据库目录")
	dry := fs.Bool("dry-run", false, "只读盘点")
	offline := fs.Bool("offline", false, "已停止全部旧版本写者")
	recover := fs.Bool("recover", false, "恢复中断的布局发布")
	var positional []string
	var flags []string
	for _, a := range args {
		if len(a) > 0 && a[0] == '-' {
			flags = append(flags, a)
		} else {
			positional = append(positional, a)
		}
	}
	if e := fs.Parse(flags); e != nil {
		if e == flag.ErrHelp {
			return 0
		}
		return 2
	}
	p, e := metadb.ResolvePaths(config.Home(), instance.DataDir())
	if e != nil {
		fmt.Fprintln(os.Stderr, e)
		return 1
	}
	var result any
	switch sub {
	case "help", "--help", "-h":
		_ = clihelp.GroupPage("db").Render(os.Stdout)
		return 0
	case "status":
		l, err := p.ReadLayout()
		if err != nil {
			if !os.IsNotExist(err) {
				e = err
				break
			}
			plan, pe := metadb.PlanLayout(p)
			if pe != nil {
				e = pe
				break
			}
			result = map[string]any{"path": p.MainPath(), "layoutVersion": 0, "mode": "uninitialized", "migrationRequired": len(plan.Databases) > 0, "paths": p, "plan": plan}
			break
		}
		c, err := p.Catalog()
		if err != nil {
			e = err
			break
		}
		db, err := metadb.OpenReadOnly(p.MainPath())
		if err != nil {
			e = err
			break
		}
		defer db.Close()
		var schema int
		var journal string
		if err = db.QueryRow("SELECT COALESCE(MAX(version),0) FROM schema_meta").Scan(&schema); err != nil {
			e = err
			break
		}
		_ = db.QueryRow("PRAGMA journal_mode").Scan(&journal)
		result = map[string]any{"path": p.MainPath(), "schemaVersion": schema, "minCompatible": 1, "cliVersion": version, "journalMode": journal, "layoutVersion": l.Version, "instanceId": l.Instance, "paths": p, "databases": c.Databases, "mode": "sqlite"}
	case "migrate":
		if *recover {
			e = p.RecoverLayout()
		} else if *layout {
			if *dry {
				result, e = metadb.PlanLayout(p)
			} else {
				e = p.MigrateLayout(*offline)
			}
		} else {
			var d *metadb.DB
			d, e = metadb.Open(p.Home, metadb.Options{HomeDir: p.Home, DataDir: p.Data})
			if e == nil {
				v, _ := d.Version()
				result = map[string]any{"path": d.Path(), "schemaVersion": v}
			}
		}
	case "backup":
		dest := ""
		if len(positional) > 0 {
			dest = positional[0]
		}
		result, e = p.BackupSet(dest)
	case "restore":
		if len(positional) != 1 {
			e = fmt.Errorf("需要一个备份集路径")
		} else {
			source, _ := filepath.Abs(positional[0])
			e = p.RestoreSet(source)
		}
	default:
		return runSessionEngine(append([]string{"db", sub}, args...))
	}
	if e != nil {
		if *asJSON {
			b, _ := json.Marshal(map[string]any{"error": map[string]string{"code": "STORAGE_ERROR", "message": e.Error()}})
			fmt.Println(string(b))
		} else {
			fmt.Fprintln(os.Stderr, e)
		}
		return 1
	}
	if result == nil {
		result = map[string]bool{"ok": true}
	}
	b, e := json.MarshalIndent(result, "", "  ")
	if e != nil {
		fmt.Fprintln(os.Stderr, e)
		return 1
	}
	_ = asJSON
	fmt.Println(string(b))
	return 0
}
