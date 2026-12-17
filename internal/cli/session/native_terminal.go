package session

import (
	"context"
	"log"
	"time"

	"github.com/ybz21/Roami/internal/server/config"
	sessionbackend "github.com/ybz21/Roami/internal/session/backend"
	"github.com/ybz21/Roami/internal/session/backend/agentapi"
	sessionipc "github.com/ybz21/Roami/internal/session/ipc"
	sessmeta "github.com/ybz21/Roami/internal/session/store"
	"github.com/ybz21/Roami/internal/storage"
)

// ConnectNativeTerminal wires the dynamic roami-term Manager and the built-in
// API agent adapter behind a single Router.
func ConnectNativeTerminal(roamiBin, instanceRoot string) (sessionbackend.SessionBackend, func()) {
	termBin := sessionipc.ResolveTerminalBinary(roamiBin)
	mgr := sessionipc.NewManager(instanceRoot, termBin, config.ResolvePath())
	apiBackend := agentapi.New("", instanceRoot)
	ctx, cancel := context.WithTimeout(context.Background(), 6*time.Second)
	defer cancel()
	if _, _, err := mgr.ConnectActive(ctx); err != nil {
		log.Printf("原生终端宿主未就绪: %v", err)
	} else {
		log.Printf("原生终端已启用（roami-term=%s）", termBin)
	}
	if paths, pErr := storage.ResolvePaths("", instanceRoot); pErr == nil {
		meta := sessmeta.New(paths.Home)
		meta.DataDir = paths.Data
		reconcileRetiredNativeHosts(mgr, meta)
	}
	router := sessionbackend.NewRouter(string(sessionbackend.BackendNative), map[string]sessionbackend.SessionBackend{
		string(sessionbackend.BackendNative):   mgr.Backend(),
		string(sessionbackend.BackendAgentAPI): apiBackend,
	})
	return router, mgr.Close
}
