package main

import (
	"context"
	"errors"
	"flag"
	"log"
	"net/http"
	"os"
	"os/signal"
	"strings"
	"syscall"
	"time"

	"github.com/ybz21/Roami/internal/worldrelay"
)

func envOrDefault(key, fallback string) string {
	if v := strings.TrimSpace(os.Getenv(key)); v != "" {
		return v
	}
	return fallback
}

func main() {
	addrFlag := flag.String("addr", envOrDefault("ROAMI_WORLD_RELAY_ADDR", ":18590"), "HTTP/WebSocket listen address (env: ROAMI_WORLD_RELAY_ADDR)")
	publicURLFlag := flag.String("public-url", envOrDefault("ROAMI_WORLD_RELAY_PUBLIC_URL", ""), "Optional public display URL (env: ROAMI_WORLD_RELAY_PUBLIC_URL)")
	maxCitiesFlag := flag.Int("max-cities", worldrelay.DefaultMaxCities, "Maximum simultaneous online cities")
	maxVisitorsFlag := flag.Int("max-visitors-per-city", worldrelay.DefaultMaxVisitors, "Maximum simultaneous visitors per city")
	heartbeatTimeoutFlag := flag.Duration("heartbeat-timeout", 90*time.Second, "Host heartbeat expiration timeout")
	flag.Parse()

	relayServer := worldrelay.NewServer(worldrelay.ServerOptions{
		PublicURL: *publicURLFlag,
		HubConfig: worldrelay.HubConfig{
			MaxCities:          *maxCitiesFlag,
			MaxVisitorsPerCity: *maxVisitorsFlag,
			HeartbeatTimeout:   *heartbeatTimeoutFlag,
		},
	})

	httpServer := &http.Server{
		Addr:              *addrFlag,
		Handler:           relayServer,
		ReadHeaderTimeout: 10 * time.Second,
	}

	ctx, stop := signal.NotifyContext(context.Background(), syscall.SIGINT, syscall.SIGTERM)
	defer stop()

	errCh := make(chan error, 1)
	go func() {
		log.Printf("roami-world-server listening on %s (maxCities=%d maxVisitorsPerCity=%d heartbeatTimeout=%s)",
			*addrFlag, *maxCitiesFlag, *maxVisitorsFlag, *heartbeatTimeoutFlag)
		if *publicURLFlag != "" {
			log.Printf("roami-world-server public URL: %s", strings.TrimRight(*publicURLFlag, "/"))
		}
		if err := httpServer.ListenAndServe(); err != nil && !errors.Is(err, http.ErrServerClosed) {
			errCh <- err
			return
		}
		errCh <- nil
	}()

	select {
	case err := <-errCh:
		relayServer.Close()
		if err != nil {
			log.Fatalf("server error: %v", err)
		}
	case <-ctx.Done():
		log.Printf("shutting down roami-world-server...")
		shutdownCtx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
		defer cancel()
		_ = httpServer.Shutdown(shutdownCtx)
		relayServer.Close()
		<-errCh
		log.Printf("roami-world-server stopped cleanly")
	}
}
