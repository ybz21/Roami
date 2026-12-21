// Command roami-term is the minimal standalone Go terminal host that owns native PTYs,
// server-side VT state, window/split layouts, and reconnectable pane streams independently of the Web server.
package main

import (
	"context"
	"flag"
	"fmt"
	"log"
	"os"
	"os/signal"
	"path/filepath"
	"runtime/debug"
	"strings"
	"syscall"
	"time"

	"github.com/ybz21/Roami/internal/runtime"
	"github.com/ybz21/Roami/internal/server/config"
	"github.com/ybz21/Roami/internal/session/host"
	"github.com/ybz21/Roami/internal/session/ipc"
	"github.com/ybz21/Roami/internal/terminal"
	"github.com/ybz21/Roami/internal/terminal/log"
)

var version = "dev"

const (
	defaultGoMemLimitBytes = 128 << 20 // 128 MiB soft GC memory limit
	idleShrinkSweepPeriod  = time.Minute
)

func applyDefaultMemoryLimit() (int64, bool) {
	if strings.TrimSpace(os.Getenv("GOMEMLIMIT")) != "" {
		return debug.SetMemoryLimit(-1), false
	}
	debug.SetMemoryLimit(defaultGoMemLimitBytes)
	return defaultGoMemLimitBytes, true
}

func main() {
	applyDefaultMemoryLimit()

	instanceRoot := flag.String("instance-root", "", "Roami instance data directory (default ~/.roami)")
	hostID := flag.String("host-id", "", "Unique host instance ID (auto-generated if omitted)")
	logsDir := flag.String("logs-dir", "", "Terminal output logs directory (default <instance-root>/logs)")
	activate := flag.Bool("activate", true, "Switch current_host pointer if no host is active yet")
	flag.Parse()

	root := *instanceRoot
	if root == "" {
		home, err := os.UserHomeDir()
		if err != nil {
			log.Fatalf("roami-term: resolve home dir: %v", err)
		}
		root = filepath.Join(home, ".roami")
	}
	if abs, err := filepath.Abs(root); err == nil {
		root = abs
	}
	logs := *logsDir
	if logs == "" {
		logs = filepath.Join(root, "logs")
	}
	id := *hostID
	if id == "" {
		id = fmt.Sprintf("host-%d-%d", os.Getpid(), time.Now().UnixMilli())
	}

	coordPath := filepath.Join(root, "session-host.db")
	coord, err := sessionhost.OpenCoordDB(coordPath)
	if err != nil {
		log.Fatalf("roami-term: open coord db: %v", err)
	}
	defer coord.Close()

	rt := runtime.Runtime{EnvFile: filepath.Join(root, "env")}
	backend := terminal.NewBackendWithMemoryGuard(rt.EnvValue)
	procID := ""
	if insp, ok := backend.(terminal.ProcessInspector); ok {
		procID, _ = insp.ProcessIdentity(os.Getpid())
	}

	configPath := filepath.Join(root, "config.yaml")
	for _, key := range []string{"ROAMI_CONFIG", "ROAM_CONFIG", "ROAMI_HOME", "ROAM_HOME", "TTMUX_HOME"} {
		if os.Getenv(key) != "" {
			configPath = config.ResolvePath()
			break
		}
	}
	host := sessionhost.NewHost(sessionhost.Config{
		HostID:  id,
		LogsDir: logs,
		LogMaxBytes: func() int64 {
			policy, err := config.ReadTerminalLogPolicy(configPath)
			if err != nil {
				log.Printf("roami-term: read terminal log policy: %v", err)
				return terminallog.DefaultMaxBytes
			}
			return policy.MaxBytes()
		},
		Coord:   coord,
		Backend: backend,
	})
	srv, err := sessionipc.NewServer(host, root)
	if err != nil {
		log.Fatalf("roami-term: listen ipc: %v", err)
	}
	defer srv.Close()

	desc := srv.Descriptor()
	descPath := filepath.Join(root, "hosts", id+".json")
	if err := sessionipc.WriteEndpointDescriptor(descPath, desc); err != nil {
		log.Fatalf("roami-term: write endpoint descriptor: %v", err)
	}
	defer os.Remove(descPath)

	if err := coord.RegisterHost(sessionhost.HostRecord{
		HostID:      id,
		Version:     version,
		ProtocolMin: desc.ProtocolMin,
		ProtocolMax: desc.ProtocolMax,
		Endpoint:    desc.Address,
		TokenPath:   descPath,
		PID:         os.Getpid(),
		ProcessID:   procID,
		State:       sessionhost.HostStateReady,
	}); err != nil {
		log.Fatalf("roami-term: register host: %v", err)
	}

	if *activate {
		if ptr, err := coord.Pointer(); err == nil && ptr.CurrentHost == "" {
			_, _ = coord.SwitchHost(id, "", ptr.Generation, sessionhost.DefaultMaxDrainingHosts)
		}
	}

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	// Periodically shrink replay/scrollback buffers on detached, idle panes.
	go func() {
		ticker := time.NewTicker(idleShrinkSweepPeriod)
		defer ticker.Stop()
		for {
			select {
			case <-ctx.Done():
				return
			case now := <-ticker.C:
				host.ShrinkIdleBuffers(now)
			}
		}
	}()

	// Draining hosts retire themselves once all panes have exited and no operations are pending.
	go func() {
		ticker := time.NewTicker(2 * time.Second)
		defer ticker.Stop()
		for {
			select {
			case <-ctx.Done():
				return
			case <-host.IdleNotify():
			case <-ticker.C:
			}
			if retiring, err := host.RetireIfIdle(); err == nil && retiring {
				log.Printf("roami-term (%s): drained and retiring", id)
				cancel()
				return
			}
		}
	}()

	if os.Getenv("ROAMI_TERM_PDEATHSIG") == "1" {
		pdeathCh := make(chan os.Signal, 1)
		signal.Notify(pdeathCh, syscall.SIGHUP)
		go func() {
			select {
			case <-ctx.Done():
				return
			case <-pdeathCh:
				log.Printf("roami-term (%s): parent exited, shutting down (%d active panes)", id, host.ActivePaneCount())
				host.Shutdown(context.Background())
				cancel()
			}
		}()
	}

	sigCh := make(chan os.Signal, 2)
	signal.Notify(sigCh, syscall.SIGINT, syscall.SIGTERM)
	go func() {
		select {
		case <-ctx.Done():
			return
		case <-sigCh:
		}
		host.SetDraining(true)
		log.Printf("roami-term (%s): draining (%d active panes)", id, host.ActivePaneCount())
		ticker := time.NewTicker(200 * time.Millisecond)
		defer ticker.Stop()
		for {
			select {
			case <-ctx.Done():
				return
			case <-sigCh:
				// Second signal forces immediate shutdown.
				host.Shutdown(context.Background())
				cancel()
				return
			case <-ticker.C:
				if host.ActivePaneCount() == 0 {
					pending, _ := coord.PendingOperations(id)
					if pending == 0 {
						_ = coord.MarkRetiring(id)
						cancel()
						return
					}
				}
			}
		}
	}()

	log.Printf("roami-term (%s) listening on %s://%s", id, desc.Network, desc.Address)
	if err := srv.Serve(ctx); err != nil {
		log.Fatalf("roami-term: serve: %v", err)
	}
	_ = coord.MarkRetired(id)
}
