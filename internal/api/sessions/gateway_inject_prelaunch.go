package sessions

import (
	"context"
	"encoding/json"
	"log"
	"net/http"
	"net/url"
	"os"
	"time"

	agentproviders "github.com/ybz21/Roami/internal/agent/providers"
	agentruntime "github.com/ybz21/Roami/internal/agent/runtime"
	"github.com/ybz21/Roami/internal/modelgateway"
)

const preLaunchInjectTimeout = 5 * time.Second

// runPreLaunchGatewayInject invokes the local model gateway's pre-launch injection hook
// for the agent kind when the gateway socket is live. Failures are logged and never block
// launching a session whose existing native config is still usable.
func runPreLaunchGatewayInject(ctx context.Context, homeDir, dataDir, kind string) {
	if kind == "" || !agentproviders.HasNativeSettings(kind) {
		return
	}
	paths, err := agentruntime.Resolve(homeDir, dataDir)
	if err != nil {
		return
	}
	socket := modelgateway.Socket(paths.Socket)
	if _, err := os.Stat(socket); err != nil {
		return
	}
	callCtx, cancel := context.WithTimeout(ctx, preLaunchInjectTimeout)
	defer cancel()
	client := &http.Client{Transport: agentruntime.Transport(socket), Timeout: preLaunchInjectTimeout}
	endpoint := "http://roami-agent/v1/model-gateway/inject-scripts/" + url.PathEscape(kind) + "/pre-launch"
	req, err := http.NewRequestWithContext(callCtx, http.MethodPost, endpoint, nil)
	if err != nil {
		return
	}
	resp, err := client.Do(req)
	if err != nil {
		log.Printf("pre-launch gateway inject (%s) skipped: %v", kind, err)
		return
	}
	defer resp.Body.Close()
	if resp.StatusCode >= 400 {
		log.Printf("pre-launch gateway inject (%s) status %d", kind, resp.StatusCode)
		return
	}
	var outcome struct {
		Error       string `json:"error"`
		ErrorCode   string `json:"errorCode"`
		ErrorDetail string `json:"errorDetail"`
	}
	if json.NewDecoder(resp.Body).Decode(&outcome) == nil {
		if outcome.ErrorCode != "" || outcome.Error != "" {
			log.Printf("pre-launch gateway inject (%s) reported %s %s %s", kind, outcome.ErrorCode, outcome.ErrorDetail, outcome.Error)
		}
	}
}
