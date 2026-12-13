package routing

import (
	"testing"
	"time"
)

func TestQuotaCacheInvalidateSourceClearsMatchingAccountsOnly(t *testing.T) {
	cache := &quotaCache{
		entries: map[string]*quotaCacheEntry{
			"src-a/workbuddy":        {valid: true, next: time.Now().Add(time.Minute)},
			"src-a/workbuddy#second": {valid: true, next: time.Now().Add(time.Minute)},
			"src-b/workbuddy":        {valid: true, next: time.Now().Add(time.Minute)},
		},
	}
	cache.invalidateSource("src-a")
	if _, ok := cache.entries["src-a/workbuddy"]; ok {
		t.Fatal("expected primary account entry for src-a to be invalidated")
	}
	if _, ok := cache.entries["src-a/workbuddy#second"]; ok {
		t.Fatal("expected secondary account entry for src-a to be invalidated")
	}
	if _, ok := cache.entries["src-b/workbuddy"]; !ok {
		t.Fatal("expected unrelated source src-b entry to remain cached")
	}
}
