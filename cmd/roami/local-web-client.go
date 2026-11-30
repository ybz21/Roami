package main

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

func localWebOrigin(bind string, secure bool) (*url.URL, error) {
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

func webClientTLSConfig(caPath string) *tls.Config {
	roots, _ := x509.SystemCertPool()
	if roots == nil {
		roots = x509.NewCertPool()
	}
	if ca, err := os.ReadFile(caPath); err == nil {
		roots.AppendCertsFromPEM(ca)
	}
	return &tls.Config{RootCAs: roots, MinVersion: tls.VersionTLS12}
}

func stopAtWebRedirect(*http.Request, []*http.Request) error {
	return http.ErrUseLastResponse
}

func upgradeLocalWebOrigin(origin *url.URL, transport http.RoundTripper) error {
	if origin.Scheme != "http" {
		return nil
	}
	// Resolve the server's HTTPS redirect before loading any credentials for the origin.
	probe := &http.Client{Transport: transport, CheckRedirect: stopAtWebRedirect, Timeout: 2 * time.Second}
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
