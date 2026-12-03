package webclient

import (
	"crypto/tls"
	"crypto/x509"
	"fmt"
	"net"
	"net/http"
	"net/url"
	"os"
	"strings"
	"time"
)

func LocalOrigin(bind string, secure bool) (*url.URL, error) {
	host, port, err := net.SplitHostPort(bind)
	if err != nil {
		return nil, err
	}
	switch host {
	case "", "0.0.0.0":
		host = "127.0.0.1"
	case "::":
		host = "::1"
	}
	scheme := "http"
	if secure {
		scheme = "https"
	}
	return &url.URL{Scheme: scheme, Host: net.JoinHostPort(host, port)}, nil
}

func isLoopbackWebHost(host string) bool {
	return strings.EqualFold(strings.TrimSuffix(host, "."), "localhost") || net.ParseIP(host).IsLoopback()
}

func TLSConfig(caPath string) *tls.Config {
	roots, _ := x509.SystemCertPool()
	if roots == nil {
		roots = x509.NewCertPool()
	}
	if ca, err := os.ReadFile(caPath); err == nil {
		roots.AppendCertsFromPEM(ca)
	}
	return &tls.Config{RootCAs: roots, MinVersion: tls.VersionTLS12}
}

func StopAtRedirect(*http.Request, []*http.Request) error {
	return http.ErrUseLastResponse
}

func UpgradeLocalOrigin(origin *url.URL, transport http.RoundTripper) error {
	if origin.Scheme != "http" {
		return nil
	}
	// Resolve the server's HTTPS redirect before loading any credentials for the origin.
	probe := &http.Client{Transport: transport, CheckRedirect: StopAtRedirect, Timeout: 2 * time.Second}
	versionURL := origin.ResolveReference(&url.URL{Path: "/api/version"})
	response, err := probe.Head(versionURL.String())
	if err != nil {
		return err
	}
	defer response.Body.Close()
	if response.StatusCode < 300 || response.StatusCode >= 400 {
		return nil
	}
	location, err := response.Location()
	versionURL.Scheme = "https"
	if response.StatusCode != http.StatusMovedPermanently || err != nil || location.String() != versionURL.String() {
		return fmt.Errorf("本地服务返回了意外的 HTTPS 跳转")
	}
	origin.Scheme = "https"
	return nil
}
