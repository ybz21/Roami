package instance

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"

	"github.com/ybz21/Roami/internal/envcfg"
	"github.com/ybz21/Roami/internal/server/config"
	"github.com/ybz21/Roami/internal/storage"
)

func ParsePaths(args []string) ([]string, error) {
	keys := map[string]string{
		"--home":         envcfg.KeyHome,
		"--data-dir":     envcfg.KeyData,
		"--database-dir": envcfg.KeyDatabaseDir,
		"--backup-dir":   envcfg.KeyBackupDir,
		"--config":       envcfg.KeyConfig,
	}
	for len(args) > 0 {
		key, value, hasValue := strings.Cut(args[0], "=")
		env, ok := keys[key]
		if !ok {
			break
		}
		args = args[1:]
		if !hasValue {
			if len(args) == 0 {
				return nil, fmt.Errorf("%s requires a path", key)
			}
			value = args[0]
			args = args[1:]
		}
		if value == "" {
			return nil, fmt.Errorf("%s requires a nonempty path", key)
		}
		if strings.HasPrefix(value, "~/") {
			home, _ := os.UserHomeDir()
			value = filepath.Join(home, value[2:])
		}
		abs, e := filepath.Abs(value)
		if e != nil {
			return nil, e
		}
		if e = os.Setenv(env, abs); e != nil {
			return nil, e
		}
	}
	return args, nil
}

func Lease() (func(), error) {
	p, e := storage.ResolvePaths("", "")
	if e != nil {
		return nil, e
	}
	for key, value := range map[string]string{
		envcfg.KeyHome:        p.Home,
		envcfg.KeyData:        p.Data,
		envcfg.KeyDatabaseDir: p.Database,
		envcfg.KeyBackupDir:   p.Backup,
	} {
		if e = os.Setenv(key, value); e != nil {
			return nil, e
		}
	}
	if _, e = storage.Open(p.Home, storage.Options{HomeDir: p.Home, DataDir: p.Data}); e != nil {
		return nil, e
	}
	return p.Lock("storage", false)
}
func DataDir() string {
	if p, err := storage.ResolvePaths(config.Home(), ""); err == nil {
		return p.Data
	}
	return config.Home()
}
