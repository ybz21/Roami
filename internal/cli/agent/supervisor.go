package agent

import (
	"context"
	"fmt"
	"log"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"

	agentruntime "github.com/ybz21/Roami/internal/agent/runtime"
	"github.com/ybz21/Roami/internal/modelgateway"
	apidriver "github.com/ybz21/Roami/internal/session/driver/api"
)

func agentEnvironment() []string {
	var result []string
	for _, value := range os.Environ() {
		key, _, _ := strings.Cut(value, "=")
		switch key {
		case "PYTHONHOME", "PYTHONPATH", "VIRTUAL_ENV", "ROAMI_AGENT_CLI", "ROAMI_MODEL_GATEWAY_SOCKET":
			continue
		}
		result = append(result, value)
	}
	return result
}

func agentReady(socket string) bool {
	ctx, cancel := context.WithTimeout(context.Background(), time.Second)
	defer cancel()
	return apidriver.ProbeReady(ctx, socket)
}

// StartGateway hosts the Go model gateway inside the calling process unless an
// externally managed agent runtime already owns the instance's gateway.
func StartGateway() (func(), error) {
	paths, err := agentruntime.Resolve("", "")
	if err != nil {
		return func() {}, err
	}
	if agentReady(paths.Socket) {
		return func() {}, nil // A manually managed runtime retains its own gateway lifecycle.
	}
	stop, err := modelgateway.Start(paths.Storage, modelgateway.Socket(paths.Socket))
	if err != nil {
		return func() {}, err
	}
	return stop, nil
}

// The pipe belongs only to this web process; EOF also shuts down Python after a crash.
func (build Build) StartSupervisor() (func(), error) {
	dir, err := agentRuntimeDir("")
	if err != nil {
		return func() {}, err
	}
	bridge, err := apidriver.New().ResolveRuntime()
	if err != nil {
		return func() {}, err
	}
	paths := bridge.Paths
	if agentReady(paths.Socket) {
		return func() {}, nil // A manually managed runtime retains its own lifecycle.
	}
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	ready := make(chan error, 1)
	var first sync.Once
	report := func(err error) { first.Do(func() { ready <- err }) }
	go func() {
		defer close(done)
		delay := time.Second
		for ctx.Err() == nil {
			if err := build.initializeContext(ctx, dir); err != nil {
				if ctx.Err() != nil {
					return
				}
				log.Printf("智能体初始化失败，稍后重试: %v", err)
			} else {
				cmd, err := build.pythonCommandContext(ctx, dir, paths, false)
				if err != nil {
					report(err)
					return
				}
				closePipe, afterStart, err := attachParentLifetime(cmd)
				if err != nil {
					report(err)
					return
				}
				startedAt := time.Now()
				err = cmd.Start()
				if err != nil {
					closeChildReaderOnStartFailure(cmd)
					closePipe()
					report(err)
					return
				}
				releaseJob := afterStart(cmd.Process)
				exited := make(chan error, 1)
				go func() { exited <- cmd.Wait() }()
				started := false
				deadline := time.NewTimer(20 * time.Second)
				ticker := time.NewTicker(100 * time.Millisecond)
			running:
				for {
					select {
					case <-ctx.Done():
						closePipe()
						select {
						case <-exited:
						case <-time.After(10 * time.Second):
							signalGracefulStop(cmd.Process)
							select {
							case <-exited:
							case <-time.After(5 * time.Second):
								_ = cmd.Process.Kill()
								<-exited
							}
						}
						break running
					case err := <-exited:
						log.Printf("智能体服务退出，稍后重试: %v", err)
						break running
					case <-deadline.C:
						if !started {
							closePipe()
						}
					case <-ticker.C:
						if !started && agentReady(paths.Socket) {
							started = true
							ticker.Stop()
							deadline.Stop()
							report(nil)
						}
					}
				}
				ticker.Stop()
				deadline.Stop()
				closePipe()
				releaseJob()
				if time.Since(startedAt) >= 30*time.Second {
					delay = time.Second
				}
			}
			select {
			case <-ctx.Done():
				return
			case <-time.After(delay):
			}
			if delay < 30*time.Second {
				delay *= 2
			}
		}
	}()
	stop := func() { cancel(); <-done }
	// For single-binary embedded runtimes (no release manifest.json), first-time offline
	// wheel venv creation can exceed the 30s startup wait; let the supervisor bootstrap in
	// the background while preserving fail-fast behavior for complete release bundles.
	if os.Getenv("ROAMI_AGENT_PYTHON") == "" && os.Getenv("ROAMI_AGENT_VENV") == "" {
		_, hasReq := os.Stat(filepath.Join(dir, "requirements.txt"))
		_, hasManifest := os.Stat(filepath.Join(filepath.Dir(dir), "manifest.json"))
		if hasReq == nil && hasManifest != nil {
			if venvDir, err := resolveVenvDir(dir, ""); err == nil && !venvIsReady(dir, venvDir) {
				log.Printf("智能体运行环境正在后台离线初始化（%s），Web 服务先行启动", venvDir)
				return stop, nil
			}
		}
	}
	select {
	case err := <-ready:
		if err != nil {
			stop()
			return func() {}, err
		}
		return stop, nil
	case <-time.After(30 * time.Second):
		stop()
		return func() {}, fmt.Errorf("AGENT_RUNTIME_START_TIMEOUT")
	}
}
