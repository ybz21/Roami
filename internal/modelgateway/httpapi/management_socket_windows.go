//go:build windows

package httpapi

import (
	"crypto/rand"
	"crypto/subtle"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"strings"

	agentruntime "github.com/ybz21/Roami/internal/agent/runtime"
	"github.com/ybz21/Roami/internal/filelock"
	"github.com/ybz21/Roami/internal/fsguard"
)

func Socket(agentSocket string) string {
	return filepath.Join(filepath.Dir(agentSocket), "model-"+strings.TrimPrefix(filepath.Base(agentSocket), "agent-"))
}

func AgentSocket(modelSocket string) string {
	return filepath.Join(filepath.Dir(modelSocket), "agent-"+strings.TrimPrefix(filepath.Base(modelSocket), "model-"))
}

func ListenManagement(socket string) (net.Listener, func(), error) {
	if err := os.MkdirAll(filepath.Dir(socket), 0700); err != nil {
		return nil, nil, err
	}
	lockFile, err := fsguard.OpenNoFollow(socket+".lock", true, false, 0600)
	if err != nil {
		return nil, nil, err
	}
	var unlockLock func() error
	locked := false
	defer func() {
		if !locked {
			if unlockLock != nil {
				_ = unlockLock()
			}
			_ = lockFile.Close()
		}
	}()
	unlockLock, err = filelock.Lock(lockFile, false, true)
	if err != nil {
		return nil, nil, fmt.Errorf("MODEL_GATEWAY_ALREADY_RUNNING: %w", err)
	}
	listener, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		return nil, nil, err
	}
	tokenBytes := make([]byte, 32)
	if _, err := rand.Read(tokenBytes); err != nil {
		listener.Close()
		return nil, nil, err
	}
	ep := agentruntime.LocalEndpoint{
		Host:  "127.0.0.1",
		Port:  listener.Addr().(*net.TCPAddr).Port,
		Token: hex.EncodeToString(tokenBytes),
	}
	raw, err := json.Marshal(ep)
	if err != nil {
		listener.Close()
		return nil, nil, err
	}
	tmpPath := socket + ".tmp"
	if err := os.WriteFile(tmpPath, raw, 0600); err != nil {
		listener.Close()
		return nil, nil, err
	}
	if err := os.Rename(tmpPath, socket); err != nil {
		_ = os.Remove(tmpPath)
		listener.Close()
		return nil, nil, err
	}
	locked = true
	return listener, func() {
		_ = os.Remove(socket)
		_ = unlockLock()
		_ = lockFile.Close()
	}, nil
}

func ProtectManagement(socket string, handler http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		ep, err := agentruntime.ReadLocalEndpoint(socket)
		if err != nil {
			http.Error(w, "forbidden", http.StatusForbidden)
			return
		}
		got := r.Header.Get(agentruntime.LocalTokenHeader)
		if subtle.ConstantTimeCompare([]byte(got), []byte(ep.Token)) != 1 {
			http.Error(w, "forbidden", http.StatusForbidden)
			return
		}
		handler.ServeHTTP(w, r)
	})
}
