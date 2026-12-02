package main

import (
	"context"
	"testing"

	"github.com/ybz21/Roami/internal/session/backend"
)

type nodeStatsBackend struct {
	sessionbackend.SessionBackend
}

func (nodeStatsBackend) List(context.Context) ([]sessionbackend.SessionSummary, error) {
	return []sessionbackend.SessionSummary{
		{ID: "active", Status: sessionbackend.StatusAlive},
		{ID: "draining", Status: sessionbackend.StatusAlive},
		{ID: "exited", Status: sessionbackend.StatusExited},
		{ID: "unknown", Status: sessionbackend.StatusUnknown},
	}, nil
}

func TestNodeStatsCountsLiveSessions(t *testing.T) {
	count, _ := nodeStats(nodeStatsBackend{})()
	if count != 2 {
		t.Fatalf("heartbeat session count = %d, want 2", count)
	}
}
