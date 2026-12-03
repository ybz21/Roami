package webclient

import (
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"testing"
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
	if api, err := Connect(""); err == nil {
		api.Client.CloseIdleConnections()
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
	api, err := Connect("")
	if err != nil {
		t.Fatal(err)
	}
	defer api.Client.CloseIdleConnections()
	if api.Origin != web.URL {
		t.Fatalf("origin=%q, want %q", api.Origin, web.URL)
	}
	if _, err := api.Request(http.MethodGet, "/api/local", nil); err != nil {
		t.Fatal(err)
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
	client, e := Connect(origin.URL)
	if e != nil {
		t.Fatal(e)
	}
	if _, e = client.Request("POST", "/api/login", map[string]string{"password": "test"}); e == nil {
		t.Fatal("redirect reported as success")
	}
}
