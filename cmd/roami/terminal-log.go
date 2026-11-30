package main

import (
	"context"
	"fmt"
	"io"
	"log"
	"os"
	"time"

	"github.com/ybz21/Roami/backend/config"
	"github.com/ybz21/Roami/internal/sessionbackend"
	sessmeta "github.com/ybz21/Roami/internal/sessionstore"
	metadb "github.com/ybz21/Roami/internal/storage"
	"github.com/ybz21/Roami/internal/terminallog"
	tmuxrt "github.com/ybz21/Roami/internal/tmuxruntime"
)

func runTerminalLog(args []string) int {
	if len(args) != 3 {
		return 2
	}
	dir, session, cfgPath := args[0], args[1], args[2]
	policy, err := config.ReadTerminalLogPolicy(cfgPath)
	if err != nil {
		fmt.Fprintln(os.Stderr, err)
		policy = terminallog.DefaultPolicy()
	}
	if err := terminallog.CopyPipe(dir, session, policy.MaxBytes()); err != nil {
		fmt.Fprintln(os.Stderr, err)
		_, _ = io.Copy(io.Discard, os.Stdin)
		return 1
	}
	return 0
}

// startTerminalLogCleanup is tied to the standard server, which owns the session ledger.
func startTerminalLogCleanup(policy terminallog.Policy, native sessionbackend.SessionBackend) func() {
	if policy.RetentionDays == 0 {
		return func() {}
	}
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	go func() {
		defer close(done)
		ticker := time.NewTicker(time.Hour)
		defer ticker.Stop()
		rt := tmuxrt.New()
		db, err := metadb.Open(rt.HomeDir, metadb.Options{HomeDir: rt.HomeDir, DataDir: rt.DataDir})
		if err != nil {
			log.Printf("terminal log retention unavailable: %v", err)
			return
		}
		terminallog.Run(ctx, ticker.C, func(ctx context.Context) {
			pass, stop := context.WithTimeout(ctx, time.Minute)
			defer stop()
			n, err := pruneTerminalLogs(pass, rt, db, native, time.Now().Add(-time.Duration(policy.RetentionDays)*24*time.Hour))
			if n > 0 {
				log.Printf("terminal log retention: removed %d expired files", n)
			}
			if err != nil && ctx.Err() == nil {
				log.Printf("terminal log retention: %v", err)
			}
		})
	}()
	return func() {
		cancel()
		<-done
	}
}

func pruneTerminalLogs(ctx context.Context, rt tmuxrt.Runtime, db *metadb.DB, native sessionbackend.SessionBackend, cutoff time.Time) (int, error) {
	rt.Context = ctx
	rows, err := rt.ObserveSessionRows()
	if err != nil {
		return 0, err
	}
	active := make(map[string]bool)
	for _, row := range rows {
		active[row.Name], active[row.ID()] = true, true
	}
	if native != nil {
		// The file lease still protects draining writers, including on hosts the router cannot reach.
		rows, _ := native.List(ctx)
		for _, row := range rows {
			if row.Status != sessionbackend.StatusExited {
				active[row.ID] = true
			}
		}
	}
	return terminallog.Prune(ctx, rt.LogsDir, cutoff, func(ctx context.Context, session string) (terminallog.Lifetime, error) {
		if active[session] {
			return terminallog.Lifetime{}, nil
		}
		return sessmeta.TerminalLogLifetime(ctx, db.DB, session)
	})
}
