package main

import (
	"context"
	"crypto/tls"
	"crypto/x509"
	"encoding/json"
	"errors"
	"net"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"testing"
)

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
	unconfigured, err := connectAPI(srv.URL)
	if err != nil {
		t.Fatal(err)
	}
	var unknownCA x509.UnknownAuthorityError
	if _, err := unconfigured.request(http.MethodGet, "/api/version", nil); !errors.As(err, &unknownCA) {
		t.Fatalf("expected failure without the deployed CA: %v", err)
	}
	t.Log("Default data directory has no issuing CA: client rejects certificate")

	t.Setenv("ROAMI_WEB_TLS_CERT", certPath)
	configured, err := connectAPI(srv.URL)
	if err != nil {
		t.Fatal(err)
	}
	if version, err := configured.request(http.MethodGet, "/api/version", nil); err != nil || string(version) != `{"version":"fixture"}` {
		t.Fatalf("local API with deployed CA: %s, %v", version, err)
	}
	t.Log("Configured certificate directory supplies the CA: local API succeeds")

	dialFixture := func(host string) error {
		_, port, _ := net.SplitHostPort(srv.Listener.Addr().String())
		api, err := connectAPI("https://" + net.JoinHostPort(host, port))
		if err != nil {
			t.Fatal(err)
		}
		transport := api.client.Transport.(*http.Transport)
		transport.Proxy = nil
		transport.DialContext = func(ctx context.Context, network, _ string) (net.Conn, error) {
			return (&net.Dialer{}).DialContext(ctx, network, srv.Listener.Addr().String())
		}
		defer transport.CloseIdleConnections()
		_, err = api.request(http.MethodGet, "/api/version", nil)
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

func TestProjectShowUsesProjectsEnvelope(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		if r.URL.Path != "/api/projects" {
			t.Errorf("path=%s", r.URL.Path)
		}
		_, _ = w.Write([]byte(`{"data":{"projects":[{"key":"p1","name":"project"}],"loose":[]}}`))
	}))
	defer server.Close()
	t.Setenv("ROAMI_HOME", t.TempDir())
	if code := runAPICommand("project", []string{"show", "p1", "--json", "--server", server.URL}); code != 0 {
		t.Fatalf("show exit=%d", code)
	}
}
func TestAPIClientDoesNotFollowCredentialRedirect(t *testing.T) {
	destination := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { t.Error("followed cross-origin redirect") }))
	defer destination.Close()
	origin := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		http.Redirect(w, r, destination.URL, http.StatusTemporaryRedirect)
	}))
	defer origin.Close()
	t.Setenv("ROAMI_HOME", t.TempDir())
	client, e := connectAPI(origin.URL)
	if e != nil {
		t.Fatal(e)
	}
	if _, e = client.request("POST", "/api/login", map[string]string{"password": "test"}); e == nil {
		t.Fatal("redirect reported as success")
	}
}

func TestProjectProvisionCLIAllowsNameWithoutExistingDirectory(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/api/projects" || r.Method != "POST" {
			t.Errorf("unexpected request %s %s", r.Method, r.URL.Path)
		}
		var body map[string]string
		if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
			t.Error(err)
		}
		if body["dir"] != "" || body["displayName"] != "New App" || body["provisionKey"] != "stable-key" || body["baseDir"] != "/projects" {
			t.Errorf("wrong provisioning request: %v", body)
		}
		w.Header().Set("Content-Type", "application/json")
		w.Write([]byte(`{"data":{"key":"project-id","dir":"/projects/New App","created":true}}`))
	}))
	defer server.Close()
	t.Setenv("ROAMI_HOME", t.TempDir())
	if code := runAPICommand("project", []string{"create", "--name", "New App", "--provision-key", "stable-key", "--base-dir", "/projects", "--json", "--server", server.URL}); code != 0 {
		t.Fatalf("create exit=%d", code)
	}
}

func TestProjectSessionsUsesCompleteMembershipQuery(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/api/projects" || r.URL.Query().Get("sessionProject") != "p & 1" {
			t.Errorf("unexpected membership query: %s", r.URL)
		}
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"data":{"projectId":"p & 1","sessions":[{"name":"s4","label":"Fourth Codex","agent":"codex"}]}}`))
	}))
	defer server.Close()
	t.Setenv("ROAMI_HOME", t.TempDir())
	if code := runAPICommand("project", []string{"sessions", "p & 1", "--json", "--server", server.URL}); code != 0 {
		t.Fatalf("sessions exit=%d", code)
	}
}

func TestProjectShortHelpNeedsNoServer(t *testing.T) {
	t.Setenv("ROAMI_CONFIG", t.TempDir()+"/missing.yaml")
	t.Setenv("ROAMI_SERVER", "http://127.0.0.1:1")
	for _, args := range [][]string{{"-h"}, {"ls", "--help"}, {"show", "--help"}, {"okr", "-h"}, {"okr", "record", "-h"}, {"okr", "memory", "-h"}} {
		if code := runAPICommand("project", args); code != 0 {
			t.Fatalf("help %v must exit without contacting a server: %d", args, code)
		}
	}
}

func TestProjectIdentitySkipsAggregateDiscovery(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/api/projects" || r.URL.Query().Get("identity") != "p & 1" {
			t.Errorf("unexpected identity query: %s", r.URL)
		}
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"data":{"projects":[{"key":"p & 1","dir":"/projects/one","archived":false}],"loose":[]}}`))
	}))
	defer server.Close()
	t.Setenv("ROAMI_HOME", t.TempDir())
	if code := runAPICommand("project", []string{"show", "--identity", "p & 1", "--json", "--server", server.URL}); code != 0 {
		t.Fatalf("identity exit=%d", code)
	}
}
