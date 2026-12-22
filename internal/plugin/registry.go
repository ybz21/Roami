package plugin

import (
	"io/fs"
	"sync"
)

// builtinManifests is populated by the builtin package's init (builtin 依赖
// plugin,反向用注册钩子解耦,避免 import 环)。
var (
	builtinManifests []Manifest
	builtinUIMu      sync.RWMutex
	builtinUIFS      = map[string]fs.FS{}
)

// RegisterBuiltinManifest is called from builtin package init.
func RegisterBuiltinManifest(m Manifest) {
	builtinManifests = append(builtinManifests, m)
}

// RegisterBuiltinUI registers embedded UI static assets for a builtin plugin.
func RegisterBuiltinUI(id string, fsys fs.FS) {
	if id == "" || fsys == nil {
		return
	}
	builtinUIMu.Lock()
	builtinUIFS[id] = fsys
	builtinUIMu.Unlock()
}

// BuiltinUIFS returns the embedded UI fs.FS registered for a builtin plugin, if any.
func BuiltinUIFS(id string) (fs.FS, bool) {
	builtinUIMu.RLock()
	fsys, ok := builtinUIFS[id]
	builtinUIMu.RUnlock()
	return fsys, ok
}

// SyncBuiltins upserts all registered builtin manifests into the registry.
func SyncBuiltins(s *Store) error {
	s.migrateRenamedBuiltins()
	// Agent discovery is now part of native agent settings.
	if err := s.remove("roam.agent-discovery", deletePluginRow, false); err != nil {
		return err
	}
	for _, m := range builtinManifests {
		if err := m.Validate(); err != nil {
			return err
		}
		if err := s.SyncBuiltin(m); err != nil {
			return err
		}
	}
	return nil
}
