package main

import (
	"context"
	"log"
	"time"

	"github.com/ybz21/Roami/internal/server/config"
	"github.com/ybz21/Roami/internal/session/backend"
	"github.com/ybz21/Roami/internal/session/ipc"
)

// connectNativeTerminal connects new sessions to roami-term.
func connectNativeTerminal(roamiBin, instanceRoot string) (sessionbackend.SessionBackend, func()) {
	termBin := sessionipc.ResolveTerminalBinary(roamiBin)
	mgr := sessionipc.NewManager(instanceRoot, termBin, config.ResolvePath())
	ctx, cancel := context.WithTimeout(context.Background(), 6*time.Second)
	defer cancel()
	router, err := mgr.Router(ctx)
	if err != nil {
		log.Printf("原生终端宿主未就绪: %v", err)
		return sessionbackend.NewDeferredRouter(mgr.Router), mgr.Close
	}
	log.Printf("原生终端已启用（roami-term=%s）", termBin)
	return router, mgr.Close
}
