package main

import (
	"context"
	"crypto/tls"
	"crypto/x509"
	"encoding/json"
	"errors"
	"fmt"
	"log"
	"net"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"testing"
	"time"

	agentruntime "github.com/ybz21/Roami/internal/agent/runtime"
	"github.com/ybz21/Roami/internal/cli/webclient"
	metadb "github.com/ybz21/Roami/internal/storage"
)

func configureLocalWebFixture(t *testing.T, bind string) string {
	t.Helper()
	root := t.TempDir()
	configPath := filepath.Join(root, "config.yaml")
	data := filepath.Join(root, "data")
	t.Setenv("ROAMI_HOME", root)
	t.Setenv("ROAMI_DATA", data)
	t.Setenv("ROAMI_CONFIG", configPath)
	t.Setenv("ROAMI_DATABASE_DIR", filepath.Join(data, "database"))
	t.Setenv("ROAMI_BACKUP_DIR", filepath.Join(data, "backups"))
	t.Setenv("ROAMI_SERVER", "")
	for _, prefix := range []string{"ROAMI_", "ROAM_", "TTMUX_"} {
		for _, suffix := range []string{"WEB_BIND", "WEB_TLS", "WEB_TLS_CERT"} {
			t.Setenv(prefix+suffix, "")
		}
	}
	if err := os.WriteFile(configPath, []byte(fmt.Sprintf("web:\n  bind: %q\n  tls: false\n", bind)), 0600); err != nil {
		t.Fatal(err)
	}
	return root
}

func TestLocalWebClientsUseIPv6HTTPSBeforeCredentials(t *testing.T) {
	ln, err := net.Listen("tcp6", "[::1]:0")
	if err != nil {
		t.Skipf("IPv6 loopback unavailable: %v", err)
	}
	defer ln.Close()
	_, port, err := net.SplitHostPort(ln.Addr().String())
	if err != nil {
		t.Fatal(err)
	}
	root := configureLocalWebFixture(t, net.JoinHostPort("::", port))
	certPath, keyPath := filepath.Join(root, "deployed", "leaf.pem"), filepath.Join(root, "deployed", "key.pem")
	if _, err := ensureSelfSignedCert(certPath, keyPath, nil); err != nil {
		t.Fatal(err)
	}
	t.Setenv("ROAMI_WEB_TLS_CERT", certPath)
	cert, err := tls.LoadX509KeyPair(certPath, keyPath)
	if err != nil {
		t.Fatal(err)
	}
	web := &http.Server{
		TLSConfig: &tls.Config{Certificates: []tls.Certificate{cert}},
		Handler: http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
			if req.URL.Path == "/api/version" {
				_ = json.NewEncoder(w).Encode(map[string]any{"data": map[string]string{"version": version}})
				return
			}
			if cookie, err := req.Cookie("fixture"); err != nil || cookie.Value != "https-session" || req.TLS == nil || req.Method != http.MethodPost {
				t.Error("API request did not use its HTTPS session")
			}
			_, _ = w.Write([]byte(`{"ok":true}`))
		}),
	}
	diagnostics := &tlsHandshakeLog{sink: log.Default(), window: time.Second}
	done := make(chan error, 1)
	go func() { done <- serveTLSListenerWithRedirect(ln, web, diagnostics) }()
	t.Cleanup(func() {
		_ = ln.Close()
		_ = web.Close()
		<-done
	})

	httpsOrigin := "https://" + ln.Addr().String()
	credentials := filepath.Join(root, "credentials")
	if err := os.MkdirAll(credentials, 0700); err != nil {
		t.Fatal(err)
	}
	session, err := json.Marshal(map[string]any{
		"origin": httpsOrigin, "cookies": []*http.Cookie{{Name: "fixture", Value: "https-session", Secure: true}},
	})
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(credentials, url.QueryEscape(httpsOrigin)+".json"), session, 0600); err != nil {
		t.Fatal(err)
	}
	api, err := webclient.Connect("")
	if err != nil {
		t.Fatal(err)
	}
	defer api.Client.CloseIdleConnections()
	if api.Origin != httpsOrigin {
		t.Fatalf("origin=%s, want %s", api.Origin, httpsOrigin)
	}
	if _, err := api.Request(http.MethodPost, "/api/local", nil); err != nil {
		t.Fatal(err)
	}
	t.Log("API maps [::] to [::1], discovers server TLS and selects the HTTPS session")

	p, err := metadb.ResolvePaths("", "")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := p.Ensure(); err != nil {
		t.Fatal(err)
	}
	paths, err := agentruntime.Resolve("", "")
	if err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Dir(paths.Socket), 0700); err != nil {
		t.Fatal(err)
	}
	agent, err := net.Listen("unix", paths.Socket)
	if err != nil {
		t.Fatal(err)
	}
	runtime := &http.Server{Handler: http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
		switch req.URL.Path {
		case "/v1/status":
			_ = json.NewEncoder(w).Encode(map[string]any{"data": map[string]any{"managed": true, "version": version}})
		case "/v1/model-settings":
			_, _ = w.Write([]byte(`{"data":{}}`))
		default:
			t.Errorf("unexpected private Agent endpoint: %s", req.URL.Path)
			w.WriteHeader(http.StatusNotFound)
		}
	})}
	defer runtime.Close()
	go runtime.Serve(agent)
	if err := agentBuild.InstalledStatus(); err != nil {
		t.Fatalf("installed-status: %v", err)
	}
	t.Log("installed-status verifies the same deployed CA and IPv6 host")

	wrongCert := filepath.Join(root, "different", "leaf.pem")
	if _, err := ensureSelfSignedCert(wrongCert, filepath.Join(root, "different", "key.pem"), nil); err != nil {
		t.Fatal(err)
	}
	t.Setenv("ROAMI_WEB_TLS_CERT", wrongCert)
	var unknownCA x509.UnknownAuthorityError
	if err := agentBuild.InstalledStatus(); !errors.As(err, &unknownCA) {
		t.Fatalf("installed-status should reject the wrong issuer: %v", err)
	}
	t.Log("installed-status rejects the wrong issuer")
}

func TestAPIClientUsesConfiguredLoopbackCA(t *testing.T) {
	root := t.TempDir()
	t.Setenv("ROAMI_HOME", root)
	t.Setenv("ROAMI_DATA", filepath.Join(root, "data"))
	t.Setenv("ROAM_WEB_TLS_CERT", "")
	t.Setenv("TTMUX_WEB_TLS_CERT", "")
	certPath := filepath.Join(root, "deployed", "leaf.pem")
	keyPath := filepath.Join(root, "deployed", "key.pem")
	if _, err := ensureSelfSignedCert(certPath, keyPath, []string{"external.invalid"}); err != nil {
		t.Fatal(err)
	}
	cert, err := tls.LoadX509KeyPair(certPath, keyPath)
	if err != nil {
		t.Fatal(err)
	}
	srv := httptest.NewUnstartedServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		_, _ = w.Write([]byte(`{"version":"fixture"}`))
	}))
	srv.TLS = &tls.Config{Certificates: []tls.Certificate{cert}}
	srv.StartTLS()
	defer srv.Close()

	t.Setenv("ROAMI_WEB_TLS_CERT", "")
	unconfigured, err := webclient.Connect(srv.URL)
	if err != nil {
		t.Fatal(err)
	}
	var unknownCA x509.UnknownAuthorityError
	if _, err := unconfigured.Request(http.MethodGet, "/api/version", nil); !errors.As(err, &unknownCA) {
		t.Fatalf("expected failure without the deployed CA: %v", err)
	}
	t.Log("Default data directory has no issuing CA: client rejects certificate")

	t.Setenv("ROAMI_WEB_TLS_CERT", certPath)
	configured, err := webclient.Connect(srv.URL)
	if err != nil {
		t.Fatal(err)
	}
	if version, err := configured.Request(http.MethodGet, "/api/version", nil); err != nil || string(version) != `{"version":"fixture"}` {
		t.Fatalf("local API with deployed CA: %s, %v", version, err)
	}
	t.Log("Configured certificate directory supplies the CA: local API succeeds")

	dialFixture := func(host string) error {
		_, port, _ := net.SplitHostPort(srv.Listener.Addr().String())
		api, err := webclient.Connect("https://" + net.JoinHostPort(host, port))
		if err != nil {
			t.Fatal(err)
		}
		transport := api.Client.Transport.(*http.Transport)
		transport.Proxy = nil
		transport.DialContext = func(ctx context.Context, network, _ string) (net.Conn, error) {
			return (&net.Dialer{}).DialContext(ctx, network, srv.Listener.Addr().String())
		}
		defer transport.CloseIdleConnections()
		_, err = api.Request(http.MethodGet, "/api/version", nil)
		return err
	}
	var wrongHost x509.HostnameError
	if err := dialFixture("127.0.0.2"); !errors.As(err, &wrongHost) {
		t.Fatalf("expected name mismatch with the configured CA: %v", err)
	}
	if err := dialFixture("external.invalid"); !errors.As(err, &unknownCA) {
		t.Fatalf("the configured loopback CA was trusted for an external origin: %v", err)
	}
	t.Log("Wrong loopback IP is rejected and the configured CA is not used for external origins")
}
