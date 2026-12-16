//go:build windows

package agentruntime

import (
	"context"
	"fmt"
	"net"
	"net/http"
	"time"
)

func Transport(socket string) *LocalTransport {
	base := &http.Transport{
		DialContext: func(ctx context.Context, _, _ string) (net.Conn, error) {
			ep, err := ReadLocalEndpoint(socket)
			if err != nil {
				return nil, err
			}
			addr := fmt.Sprintf("%s:%d", ep.Host, ep.Port)
			return (&net.Dialer{Timeout: 3 * time.Second}).DialContext(ctx, "tcp", addr)
		},
		ResponseHeaderTimeout: 15 * time.Second,
	}
	return &LocalTransport{Transport: base, socket: socket}
}

func (t *LocalTransport) RoundTrip(req *http.Request) (*http.Response, error) {
	ep, err := ReadLocalEndpoint(t.socket)
	if err != nil {
		return nil, err
	}
	cloned := req.Clone(req.Context())
	cloned.Header.Set(LocalTokenHeader, ep.Token)
	return t.Transport.RoundTrip(cloned)
}
