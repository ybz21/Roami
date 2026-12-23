package teammemory

import (
	"path/filepath"
	"sync"
)

var locks sync.Map

// LockPath serializes in-process access to a physical memory file.
func LockPath(absPath string) func() {
	path := filepath.Clean(absPath)
	v, _ := locks.LoadOrStore(path, &sync.Mutex{})
	mu := v.(*sync.Mutex)
	mu.Lock()
	return mu.Unlock
}
