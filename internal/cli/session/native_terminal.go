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
	var liveHosts map[string]bool
	if _, ptr, err := mgr.ConnectActive(ctx); err != nil {
		log.Printf("原生终端宿主未就绪: %v", err)
	} else {
		if up, upgraded, upErr := mgr.UpgradeHostIfBinaryChanged(ctx); upErr != nil {
			log.Printf("原生终端宿主自动切换新版失败（继续沿用当前宿主）: %v", upErr)
		} else if upgraded {
			log.Printf("原生终端宿主已平滑切换至新版（old=%s new=%s pid=%d）", up.PreviousHost, up.CurrentHost, up.PID)
			ptr.CurrentHost = up.CurrentHost
		}
		log.Printf("原生终端已启用（roami-term=%s）", termBin)
		if ptr.CurrentHost != "" {
			liveHosts = map[string]bool{ptr.CurrentHost: true}
		}
	}
	router := sessionbackend.NewDynamicRouter(mgr)
	router.Register(string(sessionbackend.BackendAgentAPI), apiBackend)
	if paths, pErr := storage.ResolvePaths("", instanceRoot); pErr == nil {
		meta := sessmeta.New(paths.Home)
		meta.DataDir = paths.Data
		if rows, listErr := router.List(ctx); listErr == nil {
			liveByHost := make(map[string][]string)
			for _, row := range rows {
				if row.Backend == sessionbackend.BackendNative && row.HostInstanceID != "" && row.Status == sessionbackend.StatusAlive {
					if liveHosts == nil {
						liveHosts = make(map[string]bool)
					}
					liveHosts[row.HostInstanceID] = true
					liveByHost[row.HostInstanceID] = append(liveByHost[row.HostInstanceID], row.ID)
				}
			}
			for hostID, ids := range liveByHost {
				meta.ReconcileHostRestartAlive(string(sessionbackend.BackendNative), hostID, ids)
			}
		}
		reconcileRetiredNativeHosts(mgr, meta, liveHosts)
	}
	return router, mgr.Close
}
