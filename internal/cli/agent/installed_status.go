package agent

import (
	"encoding/json"
	"fmt"
	"net/http"
	"time"

	agentruntime "github.com/ybz21/Roami/internal/agent/runtime"
	"github.com/ybz21/Roami/internal/cli/agent/daemon"
	"github.com/ybz21/Roami/internal/cli/instance"
	"github.com/ybz21/Roami/internal/cli/webclient"
	"github.com/ybz21/Roami/internal/server/config"
)

func (build Build) InstalledStatus() error {
	paths, err := agentruntime.Resolve("", "")
	if err != nil {
		return err
	}
	data, err := daemon.Request(paths.Socket, "GET", "/v1/status", nil)
	if err != nil {
		return err
	}
	var status struct {
		Data struct {
			Managed bool   `json:"managed"`
			Version string `json:"version"`
		} `json:"data"`
	}
	if err := json.Unmarshal(data, &status); err != nil {
		return err
	}
	if !status.Data.Managed || status.Data.Version != build.Version {
		return fmt.Errorf("AGENT_RELEASE_NOT_READY")
	}
	if _, err := daemon.Request(paths.Socket, "GET", "/v1/model-settings", nil); err != nil {
		return err
	}
	cfg, err := config.Load(config.ResolvePath())
	if err != nil {
		return err
	}
	origin, err := webclient.LocalOrigin(cfg.Web.Bind, cfg.Web.TLS)
	if err != nil {
		return err
	}
	transport := &http.Transport{TLSClientConfig: webclient.TLSConfig(instance.TLSCAPath(instance.TLSCertPath("")))}
	defer transport.CloseIdleConnections()
	if err := webclient.UpgradeLocalOrigin(origin, transport); err != nil {
		return err
	}
	client := &http.Client{Transport: transport, Timeout: 2 * time.Second, CheckRedirect: webclient.StopAtRedirect}
	response, err := client.Get(origin.String() + "/api/version")
	if err != nil {
		return err
	}
	defer response.Body.Close()
	var web struct {
		Data struct {
			Version string `json:"version"`
		} `json:"data"`
	}
	if response.StatusCode != 200 {
		return fmt.Errorf("WEB_RELEASE_NOT_READY")
	}
	if err := json.NewDecoder(response.Body).Decode(&web); err != nil {
		return err
	}
	if web.Data.Version != build.Version {
		return fmt.Errorf("WEB_RELEASE_MISMATCH")
	}
	return nil
}
