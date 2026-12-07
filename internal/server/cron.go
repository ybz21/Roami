package server

import (
	"context"
	"log"

	"github.com/ybz21/Roami/internal/cron"
)

func startCron(ctx context.Context, cfg Config) (*cron.Service, <-chan struct{}) {
	done := make(chan struct{})
	if cfg.DataDir == "" {
		close(done)
		return nil, done
	}
	service, err := cron.Open("", cfg.DataDir, cfg.ConfigPath)
	if err != nil {
		log.Printf("cron: initialize: %v", err)
		close(done)
		return nil, done
	}
	go func() {
		defer close(done)
		service.Serve(ctx)
	}()
	return service, done
}
