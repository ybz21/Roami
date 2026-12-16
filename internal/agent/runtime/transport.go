package agentruntime

import (
	"encoding/json"
	"fmt"
	"net/http"
	"os"
)

const LocalTokenHeader = "X-Roami-Local-Token"

type LocalEndpoint struct {
	Host  string `json:"host"`
	Port  int    `json:"port"`
	Token string `json:"token"`
}

func ReadLocalEndpoint(path string) (LocalEndpoint, error) {
	raw, err := os.ReadFile(path)
	if err != nil {
		return LocalEndpoint{}, err
	}
	var ep LocalEndpoint
	if err := json.Unmarshal(raw, &ep); err != nil {
		return LocalEndpoint{}, err
	}
	if ep.Host != "127.0.0.1" || ep.Port <= 0 || ep.Port > 65535 || len(ep.Token) < 32 {
		return LocalEndpoint{}, fmt.Errorf("AGENT_ENDPOINT_INVALID")
	}
	return ep, nil
}

// LocalTransport embeds *http.Transport so callers can tune timeouts and close idle connections
// identically across Unix sockets and Windows loopback TCP endpoints.
type LocalTransport struct {
	*http.Transport
	socket string
}
