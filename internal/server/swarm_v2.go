package server

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/gin-gonic/gin"
	agentruntime "github.com/ybz21/Roami/internal/agent/runtime"
	"github.com/ybz21/Roami/internal/api"
	swarmapi "github.com/ybz21/Roami/internal/api/swarm"
	"github.com/ybz21/Roami/internal/modelgateway"
	"github.com/ybz21/Roami/internal/modelgateway/httpapi"
	"github.com/ybz21/Roami/internal/storage"
	"github.com/ybz21/Roami/internal/swarm"
)

const (
	swarmV2SockFileName = "swarm-v2.sock"
	maxUnixSocketLen    = 103
)

type swarmV2Runtime struct {
	service   *swarm.Service
	lifecycle context.Context
	streams   *swarmapi.StreamTracker
}

func (r *swarmV2Runtime) mount(g *gin.RouterGroup) {
	if r == nil {
		swarmapi.Mount(g, nil)
		return
	}
	swarmapi.MountWithOptions(g, r.service, swarmapi.Options{
		Lifecycle: r.lifecycle,
		Streams:   r.streams,
	})
}

func startSwarmV2(ctx context.Context, cfg Config, h *api.API) (*swarmV2Runtime, <-chan struct{}) {
	done := make(chan struct{})
	if cfg.DataDir == "" {
		close(done)
		return nil, done
	}

	paths, err := storage.ResolvePaths("", cfg.DataDir)
	if err != nil {
		log.Printf("swarm v2: resolve storage paths: %v", err)
		close(done)
		return nil, done
	}
	store, err := swarm.OpenStore(paths)
	if err != nil {
		log.Printf("swarm v2: open store: %v", err)
		close(done)
		return nil, done
	}
	if h != nil && h.ProjectOKR != nil {
		h.ProjectOKR.SetSwarmSlugResolver(func(swarmID string) string {
			entry, getErr := store.GetSwarm(swarmID)
			if getErr != nil {
				return ""
			}
			return entry.Slug
		})
	}

	sockPath := resolveSwarmV2SocketPath(paths)
	var gateway swarm.GatewaySyncer
	if h != nil && h.AgentProviders != nil {
		gateway = swarm.NewProviderGatewaySyncer(h.AgentProviders).
			WithPublishedModelResolver(buildGatewayPublishedModelResolver(paths.Home, paths.Data)).
			WithPreLaunchHook(func(hookCtx context.Context, executor, _ string) error {
				modelgateway.TriggerPreLaunchInject(hookCtx, paths.Home, paths.Data, executor)
				return nil
			})
	}
	driver := swarm.NewTerminalDriver(swarm.TerminalDriverConfig{
		Backend:   cfg.NativeSessionBackend,
		Gateway:   gateway,
		SwarmSock: sockPath,
	})
	svc := swarm.NewService(swarm.ServiceOptions{
		Store:        store,
		Driver:       driver,
		OnHumanAlert: buildSwarmHumanAlertHandler(h),
	})
	streams := &swarmapi.StreamTracker{}

	schedDone := make(chan struct{})
	go func() {
		defer close(schedDone)
		svc.Serve(ctx)
	}()

	sockDone := startSwarmV2UnixServer(ctx, sockPath, svc, streams)

	go func() {
		defer close(done)
		<-ctx.Done()
		// Stop accepting and drain all SSE streams (both main HTTP and Unix socket)
		// and wait for the local HTTP server + scheduler to stop before closing Store.
		streams.CloseAndWait()
		<-sockDone
		<-schedDone
		if h != nil && h.ProjectOKR != nil {
			h.ProjectOKR.SetSwarmSlugResolver(nil)
		}
		if closeErr := store.Close(); closeErr != nil {
			log.Printf("swarm v2: close store: %v", closeErr)
		}
	}()

	return &swarmV2Runtime{
		service:   svc,
		lifecycle: ctx,
		streams:   streams,
	}, done
}

func resolveSwarmV2SocketPath(paths storage.Paths) string {
	baseDir := paths.Data
	if baseDir == "" {
		baseDir = paths.Home
	}
	sockPath := filepath.Join(baseDir, "run", swarmV2SockFileName)
	if len(sockPath) <= maxUnixSocketLen {
		return sockPath
	}
	// Fall back to a shorter per-user temp directory when DataDir exceeds sun_path limits (e.g. deep test TempDirs).
	sum := sha256.Sum256([]byte(baseDir))
	shortDir := filepath.Join(os.TempDir(), fmt.Sprintf("roami-swarm-%d", os.Geteuid()))
	return filepath.Join(shortDir, "swarm-v2-"+hex.EncodeToString(sum[:6])+".sock")
}

func startSwarmV2UnixServer(ctx context.Context, sockPath string, svc *swarm.Service, streams *swarmapi.StreamTracker) <-chan struct{} {
	done := make(chan struct{})
	if sockPath == "" || svc == nil {
		close(done)
		return done
	}
	if err := os.MkdirAll(filepath.Dir(sockPath), 0o700); err != nil {
		log.Printf("swarm v2: create socket dir %s: %v", filepath.Dir(sockPath), err)
		close(done)
		return done
	}
	if info, err := os.Lstat(sockPath); err == nil {
		if info.Mode()&os.ModeSocket != 0 {
			_ = os.Remove(sockPath)
		}
	}
	ln, err := net.Listen("unix", sockPath)
	if err != nil {
		log.Printf("swarm v2: listen unix %s: %v", sockPath, err)
		close(done)
		return done
	}
	if err := os.Chmod(sockPath, 0o600); err != nil {
		log.Printf("swarm v2: chmod socket %s: %v", sockPath, err)
		_ = ln.Close()
		_ = os.Remove(sockPath)
		close(done)
		return done
	}

	localEngine := gin.New()
	localEngine.Use(gin.Recovery())
	swarmapi.MountLocalWithOptions(localEngine, svc, swarmapi.Options{
		Lifecycle: ctx,
		Streams:   streams,
	})

	srv := &http.Server{
		Handler:           localEngine,
		ReadHeaderTimeout: 10 * time.Second,
		BaseContext:       func(net.Listener) context.Context { return ctx },
	}

	serveErrCh := make(chan error, 1)
	go func() {
		if err := srv.Serve(ln); err != nil && !errors.Is(err, http.ErrServerClosed) && !errors.Is(err, net.ErrClosed) {
			serveErrCh <- err
		}
		close(serveErrCh)
	}()

	go func() {
		defer close(done)
		select {
		case <-ctx.Done():
			shutdownCtx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
			if err := srv.Shutdown(shutdownCtx); err != nil {
				// Force-close lingering connections (e.g. stalled clients) so Serve returns cleanly before Store.Close.
				_ = srv.Close()
			}
			cancel()
			<-serveErrCh
		case err := <-serveErrCh:
			if err != nil {
				log.Printf("swarm v2: unix server error on %s: %v", sockPath, err)
			}
		}
		_ = os.Remove(sockPath)
	}()

	return done
}

func buildSwarmHumanAlertHandler(h *api.API) func(context.Context, swarm.HumanAlert) {
	if h == nil {
		return nil
	}
	return func(_ context.Context, alert swarm.HumanAlert) {
		title := strings.TrimSpace(alert.SwarmName)
		if title == "" {
			title = alert.SwarmID
		}
		if name := strings.TrimSpace(alert.MemberName); name != "" {
			title = fmt.Sprintf("%s · %s", title, name)
		}
		body := strings.TrimSpace(alert.Body)
		if body == "" {
			body = strings.TrimSpace(alert.Reason)
		}
		sessionRef := "swarm:" + alert.SwarmID

		var id int64
		var badge int
		if h.Inbox != nil {
			id = h.Inbox.Publish("session.waiting", sessionRef, title, body)
			badge = h.Inbox.Unread()
		}
		payload := api.PushPayload{
			ID:      id,
			Type:    "session.waiting",
			Session: sessionRef,
			Label:   title,
			Title:   title,
			Body:    body,
			Badge:   badge,
		}
		if h.Push != nil {
			h.Push.Broadcast(payload)
		}
		h.Events.Broadcast(payload)
	}
}

func buildGatewayPublishedModelResolver(homeDir, dataDir string) func(context.Context, string) string {
	return func(ctx context.Context, model string) string {
		model = strings.TrimSpace(model)
		if model == "" || strings.HasPrefix(model, "roami.gateway/") || strings.HasPrefix(model, "custom_provider:") || strings.Contains(model, "/") {
			return model
		}
		paths, err := agentruntime.Resolve(homeDir, dataDir)
		if err != nil {
			return model
		}
		socket, err := httpapi.PrivateSocket(paths.Socket)
		if err != nil {
			return model
		}
		transport := agentruntime.Transport(socket)
		defer transport.CloseIdleConnections()
		reqCtx, cancel := context.WithTimeout(ctx, 5*time.Second)
		defer cancel()
		req, err := http.NewRequestWithContext(reqCtx, http.MethodGet, "http://roami-gateway/v1/model-gateway/catalog", nil)
		if err != nil {
			return model
		}
		req.Header.Set("X-Roami-Owner", "local")
		resp, err := (&http.Client{Transport: transport}).Do(req)
		if err != nil {
			return model
		}
		defer resp.Body.Close()
		const limit = 4 << 20
		body, err := io.ReadAll(io.LimitReader(resp.Body, limit+1))
		if resp.StatusCode != http.StatusOK || err != nil || len(body) > limit {
			return model
		}
		var payload struct {
			Data struct {
				PublishedModelIDs map[string]string `json:"publishedModelIds"`
			} `json:"data"`
		}
		if json.Unmarshal(body, &payload) != nil {
			return model
		}
		if published := strings.TrimSpace(payload.Data.PublishedModelIDs[model]); published != "" {
			return published
		}
		return model
	}
}
