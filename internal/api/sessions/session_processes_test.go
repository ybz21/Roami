//go:build linux

package sessions

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/gin-gonic/gin"
	"github.com/ybz21/Roami/internal/api/internal/apitest"
	"github.com/ybz21/Roami/internal/memguard"
	sessionbackend "github.com/ybz21/Roami/internal/session/backend"
	sessionhost "github.com/ybz21/Roami/internal/session/host"
)

func TestNativeSessionProcessesIncludesBackgroundWindows(t *testing.T) {
	if apitest.RunInLifecycleInstance(t) {
		return
	}
	root := t.TempDir()
	apitest.IsolateStorage(t, root)
	ctx := context.Background()
	host := sessionhost.NewHost(sessionhost.Config{TerminateGrace: 50 * time.Millisecond})
	t.Cleanup(func() { host.Shutdown(ctx) })
	ref, err := host.Create(ctx, sessionbackend.CreateSpec{
		Exe: "/bin/sh", Args: []string{"-c", "sleep 60 & wait"}, Dir: root,
	})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := host.NewWindow(ctx, ref.SessionID, sessionbackend.WindowSpec{
		Exe: "/bin/sh", Args: []string{"-c", "sleep 60 & wait"}, Dir: root,
	}); err != nil {
		t.Fatal(err)
	}

	a := newSessionFixture(root)
	a.NativeBackend = host
	router := gin.New()
	router.GET("/sessions/:name/processes", a.SessionProcesses)
	router.POST("/sessions/:name/processes/:pid/stop", a.SessionProcessStop)
	url := "/sessions/" + ref.SessionID + "/processes"
	var snapshot memguard.ProcessSnapshot
	deadline := time.Now().Add(5 * time.Second)
	for time.Now().Before(deadline) {
		response := httptest.NewRecorder()
		router.ServeHTTP(response, httptest.NewRequest(http.MethodGet, url, nil))
		if response.Code != http.StatusOK || json.Unmarshal(response.Body.Bytes(), &snapshot) != nil {
			t.Fatalf("snapshot: %d %s", response.Code, response.Body.String())
		}
		if len(snapshot.Processes) >= 4 {
			break
		}
		time.Sleep(50 * time.Millisecond)
	}
	var roots, leaves int
	for _, process := range snapshot.Processes {
		switch {
		case process.Protected:
			roots++
		case process.Name == "sleep":
			leaves++
			if !process.ReadOnly {
				t.Fatalf("unscoped child offered stop: %+v", process)
			}
		}
	}
	if roots != 2 || leaves != 2 || snapshot.Partial || !snapshot.Usage.MemoryEstimated ||
		snapshot.Usage.MemoryBytes <= 0 || len(snapshot.Usage.CPU) != len(snapshot.Processes) {
		t.Fatalf("incomplete native process and usage snapshot: %+v", snapshot)
	}
	request := httptest.NewRequest(http.MethodPost, url+"/1/stop", strings.NewReader(`{"start":"1"}`))
	request.Header.Set("Content-Type", "application/json")
	response := httptest.NewRecorder()
	router.ServeHTTP(response, request)
	if response.Code != http.StatusBadRequest {
		t.Fatalf("unsafe process stop: %d %s", response.Code, response.Body.String())
	}
}
