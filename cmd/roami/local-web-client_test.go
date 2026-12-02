package main

import (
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

	"github.com/ybz21/Roami/internal/agent/runtime"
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
	session, err := json.Marshal(savedCookie{
		Origin: httpsOrigin, Cookies: []*http.Cookie{{Name: "fixture", Value: "https-session", Secure: true}},
	})
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(credentials, url.QueryEscape(httpsOrigin)+".json"), session, 0600); err != nil {
		t.Fatal(err)
	}
	api, err := connectAPI("")
	if err != nil {
		t.Fatal(err)
	}
	defer api.client.CloseIdleConnections()
	if api.origin != httpsOrigin {
		t.Fatalf("origin=%s, want %s", api.origin, httpsOrigin)
	}
	if _, err := api.request(http.MethodPost, "/api/local", nil); err != nil {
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
	if err := agentInstalledStatus(); err != nil {
		t.Fatalf("installed-status: %v", err)
	}
	t.Log("installed-status verifies the same deployed CA and IPv6 host")

	wrongCert := filepath.Join(root, "different", "leaf.pem")
	if _, err := ensureSelfSignedCert(wrongCert, filepath.Join(root, "different", "key.pem"), nil); err != nil {
		t.Fatal(err)
	}
	t.Setenv("ROAMI_WEB_TLS_CERT", wrongCert)
	var unknownCA x509.UnknownAuthorityError
	if err := agentInstalledStatus(); !errors.As(err, &unknownCA) {
		t.Fatalf("installed-status should reject the wrong issuer: %v", err)
	}
	t.Log("installed-status rejects the wrong issuer")
}

func TestLocalWebUpgradeDoesNotFollowAnotherOrigin(t *testing.T) {
	other := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
		t.Error("scheme discovery followed a different authority")
	}))
	defer other.Close()
	origin := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
		if req.Method != http.MethodHead || req.URL.Path != "/api/version" ||
			req.Header.Get("Authorization") != "" || req.Header.Get("Cookie") != "" {
			t.Error("scheme discovery did not use a credential-free version probe")
		}
		w.Header().Set("Location", "https://"+other.Listener.Addr().String()+req.URL.Path)
		w.WriteHeader(http.StatusMovedPermanently)
	}))
	defer origin.Close()
	configureLocalWebFixture(t, origin.Listener.Addr().String())
	if api, err := connectAPI(""); err == nil {
		api.client.CloseIdleConnections()
		t.Fatal("scheme discovery accepted a redirect to a different authority")
	}
	t.Log("Cross-origin redirect rejected before an API request")
}

func TestLocalWebClientsKeepPlainHTTP(t *testing.T) {
	web := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
		if req.Method == http.MethodHead {
			w.WriteHeader(http.StatusNoContent)
			return
		}
		_, _ = w.Write([]byte(`{"ok":true}`))
	}))
	defer web.Close()
	configureLocalWebFixture(t, web.Listener.Addr().String())
	api, err := connectAPI("")
	if err != nil {
		t.Fatal(err)
	}
	defer api.client.CloseIdleConnections()
	if api.origin != web.URL {
		t.Fatalf("origin=%q, want %q", api.origin, web.URL)
	}
	if _, err := api.request(http.MethodGet, "/api/local", nil); err != nil {
		t.Fatal(err)
	}
}
