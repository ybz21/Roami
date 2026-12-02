package pty

import (
	"context"
	"time"

	"github.com/ybz21/Roami/internal/revive"
	"github.com/ybz21/Roami/internal/session/backend"
	"github.com/ybz21/Roami/internal/session/store"
	"github.com/ybz21/Roami/internal/terminal/tmux"
)

func reviveDormant(ctx context.Context, name string, backend sessionbackend.SessionBackend) (string, bool) {
	ctx, cancel := context.WithTimeout(ctx, 20*time.Second)
	defer cancel()
	rt := runtime.New()
	rt.Context = ctx
	meta := sessmeta.New(rt.HomeDir)
	meta.DataDir = rt.DataDir
	row, ok := meta.Get(name)
	if !ok || row.Status != "dead" || row.DiedReason != "host-restart" {
		return "", false
	}
	res, err := revive.ReviveDormantWithBackend(rt, meta, name, backend)
	return res.Session, err == nil
}
