package session

import (
	"context"
	"log"
	"time"

	"github.com/ybz21/Roami/internal/server/config"
	sessionbackend "github.com/ybz21/Roami/internal/session/backend"
	sessionipc "github.com/ybz21/Roami/internal/session/ipc"
	sessmeta "github.com/ybz21/Roami/internal/session/store"
	"github.com/ybz21/Roami/internal/storage"
)

// ConnectNativeTerminal connects new sessions to roami-term.
func ConnectNativeTerminal(roamiBin, instanceRoot string) (sessionbackend.SessionBackend, func()) {
	termBin := sessionipc.ResolveTerminalBinary(roamiBin)
	mgr := sessionipc.NewManager(instanceRoot, termBin, config.ResolvePath())
	ctx, cancel := context.WithTimeout(context.Background(), 6*time.Second)
	defer cancel()
	router, err := mgr.Router(ctx)
	if paths, pErr := storage.ResolvePaths("", instanceRoot); pErr == nil {
		meta := sessmeta.New(paths.Home)
		meta.DataDir = paths.Data
		reconcileRetiredNativeHosts(mgr, meta)
	}
	if err != nil {
		log.Printf("原生终端宿主未就绪: %v", err)
		return sessionbackend.NewDeferredRouter(mgr.Router), mgr.Close
	}
	log.Printf("原生终端已启用（roami-term=%s）", termBin)
	return router, mgr.Close
}
