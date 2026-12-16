//go:build !windows

package agentruntime

import (
	"context"
	"net"
	"net/http"
	"time"
)

func Transport(socket string) *LocalTransport {
	base := &http.Transport{
		DialContext: func(ctx context.Context, _, _ string) (net.Conn, error) {
			return (&net.Dialer{Timeout: 3 * time.Second}).DialContext(ctx, "unix", socket)
		},
		ResponseHeaderTimeout: 15 * time.Second,
	}
	return &LocalTransport{Transport: base, socket: socket}
}

func (t *LocalTransport) RoundTrip(req *http.Request) (*http.Response, error) {
	return t.Transport.RoundTrip(req)
}
