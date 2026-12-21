package command

import (
	"encoding/json"
	"strings"
	"sync"
	"time"

	"golang.org/x/sync/singleflight"
)

const pluginRunCacheTTL = 2500 * time.Millisecond

type pluginRunResult struct {
	payload []byte
	errCode string
	errMsg  string
}

type pluginRunCacheEntry struct {
	payload   []byte
	expiresAt time.Time
}

// pluginRunCache coalesces concurrent empty-args PluginRun calls per
// (pluginID, command) and caches successful JSON snapshots for a short TTL.
type pluginRunCache struct {
	mu      sync.Mutex
	entries map[string]pluginRunCacheEntry
	group   singleflight.Group
	ttl     time.Duration
	now     func() time.Time
}

var defaultPluginRunCache = newPluginRunCache(pluginRunCacheTTL)

func newPluginRunCache(ttl time.Duration) *pluginRunCache {
	return &pluginRunCache{
		entries: make(map[string]pluginRunCacheEntry),
		ttl:     ttl,
		now:     time.Now,
	}
}

func (c *pluginRunCache) get(key string) ([]byte, bool) {
	c.mu.Lock()
	defer c.mu.Unlock()
	entry, ok := c.entries[key]
	if !ok {
		return nil, false
	}
	if !c.now().Before(entry.expiresAt) {
		delete(c.entries, key)
		return nil, false
	}
	return entry.payload, true
}

func (c *pluginRunCache) set(key string, payload []byte) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.entries[key] = pluginRunCacheEntry{
		payload:   payload,
		expiresAt: c.now().Add(c.ttl),
	}
}

func (c *pluginRunCache) reset() {
	c.mu.Lock()
	defer c.mu.Unlock()
	clear(c.entries)
}

func (c *pluginRunCache) do(key string, run func() (stdout, stderr string, err error)) pluginRunResult {
	if payload, ok := c.get(key); ok {
		return pluginRunResult{payload: payload}
	}

	v, _, _ := c.group.Do(key, func() (any, error) {
		if payload, ok := c.get(key); ok {
			return pluginRunResult{payload: payload}, nil
		}
		out, errOut, err := run()
		if err != nil {
			msg := strings.TrimSpace(StripANSI(errOut))
			if msg == "" {
				msg = StripANSI(out)
			}
			return pluginRunResult{errCode: "COMMAND_FAILED", errMsg: msg}, nil
		}
		body := strings.TrimSpace(StripANSI(out))
		if !json.Valid([]byte(body)) {
			msg := strings.TrimSpace(StripANSI(errOut))
			if msg == "" {
				msg = firstLine(body)
			}
			return pluginRunResult{errCode: "BAD_JSON", errMsg: msg}, nil
		}
		payload := []byte(body)
		c.set(key, payload)
		return pluginRunResult{payload: payload}, nil
	})
	return v.(pluginRunResult)
}
