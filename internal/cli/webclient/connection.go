package webclient

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/http/cookiejar"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/ybz21/Roami/internal/cli/instance"
	"github.com/ybz21/Roami/internal/server/config"
)

type Connection struct {
	Client      *http.Client
	Origin      string
	credentials string
	proxyToken  string
}

type savedCookie struct {
	Origin  string         `json:"origin"`
	Cookies []*http.Cookie `json:"cookies"`
}

func Connect(server string) (*Connection, error) {
	return connect(server, true)
}

func ConnectFresh(server string) (*Connection, error) {
	return connect(server, false)
}

func connect(server string, loadSavedLogin bool) (*Connection, error) {
	if server == "" {
		server = os.Getenv("ROAMI_SERVER")
	}
	unixSocket := ""
	if strings.HasPrefix(server, "unix://") {
		unixSocket = strings.TrimPrefix(server, "unix://")
	} else if server == "" {
		unixSocket = strings.TrimSpace(os.Getenv("ROAMI_UNIX_SOCKET"))
	}
	if unixSocket != "" {
		transport := http.DefaultTransport.(*http.Transport).Clone()
		transport.DialContext = func(ctx context.Context, _, _ string) (net.Conn, error) {
			return (&net.Dialer{Timeout: 5 * time.Second}).DialContext(ctx, "unix", unixSocket)
		}
		var proxyToken string
		if tokenFile := strings.TrimSpace(os.Getenv("ROAMI_TRUST_PROXY_TOKEN_FILE")); tokenFile != "" {
			if raw, err := os.ReadFile(tokenFile); err == nil {
				proxyToken = strings.TrimSpace(string(raw))
			}
		}
		client := &http.Client{Timeout: 30 * time.Second, Transport: transport, CheckRedirect: StopAtRedirect}
		return &Connection{Client: client, Origin: "http://roami.local", proxyToken: proxyToken}, nil
	}
	inferred := server == ""
	if inferred {
		// Reading CLI connection settings must not create or rewrite config.yaml.
		content, err := os.ReadFile(config.ResolvePath())
		if err != nil {
			return nil, fmt.Errorf("读取服务配置: %w", err)
		}
		conf, err := config.Parse(content, config.ResolvePath())
		if err != nil {
			return nil, err
		}
		local, err := LocalOrigin(conf.Web.Bind, conf.Web.TLS)
		if err != nil {
			return nil, err
		}
		server = local.String()
	}
	u, err := url.Parse(server)
	if err != nil || u.Host == "" || u.User != nil || (u.Scheme != "https" && u.Scheme != "http") || (u.Path != "" && u.Path != "/") || u.RawQuery != "" || u.Fragment != "" {
		return nil, fmt.Errorf("无效服务地址")
	}
	u.Path = ""
	transport := http.DefaultTransport.(*http.Transport).Clone()
	caPath := filepath.Join(instance.DataDir(), "tls", "ca-cert.pem")
	loopback := isLoopbackWebHost(u.Hostname())
	if loopback {
		caPath = instance.TLSCAPath(instance.TLSCertPath(""))
	}
	transport.TLSClientConfig = TLSConfig(caPath)
	if inferred && loopback {
		if err := UpgradeLocalOrigin(u, transport); err != nil {
			transport.CloseIdleConnections()
			return nil, fmt.Errorf("连接失败（先运行 roami server）: %w", err)
		}
	}
	origin := strings.TrimRight(u.String(), "/")
	jar, _ := cookiejar.New(nil)
	client := &http.Client{Timeout: 30 * time.Second, Jar: jar, Transport: transport, CheckRedirect: StopAtRedirect}
	path := filepath.Join(config.Home(), "credentials", url.QueryEscape(origin)+".json")
	var saved savedCookie
	if loadSavedLogin {
		if b, e := os.ReadFile(path); e == nil {
			if json.Unmarshal(b, &saved) == nil && saved.Origin == origin {
				jar.SetCookies(u, saved.Cookies)
			}
		}
	}
	return &Connection{Client: client, Origin: origin, credentials: path}, nil
}

func (a *Connection) Request(method, path string, body any) (json.RawMessage, error) {
	var input io.Reader
	if body != nil {
		b, err := json.Marshal(body)
		if err != nil {
			return nil, err
		}
		input = bytes.NewReader(b)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, method, a.Origin+path, input)
	if err != nil {
		return nil, err
	}
	if body != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	if a.proxyToken != "" {
		req.Header.Set("X-Roami-Proxy-Token", a.proxyToken)
	}
	res, err := a.Client.Do(req)
	if err != nil {
		return nil, fmt.Errorf("连接失败（先运行 roami server）: %w", err)
	}
	defer res.Body.Close()
	b, err := io.ReadAll(io.LimitReader(res.Body, 8<<20))
	if err != nil {
		return nil, err
	}
	if !json.Valid(b) {
		return nil, fmt.Errorf("服务返回非 JSON 响应（HTTP %d）", res.StatusCode)
	}
	if res.StatusCode < 200 || res.StatusCode >= 300 {
		return nil, &Failure{Raw: b, status: res.StatusCode}
	}
	return b, nil
}

type Failure struct {
	Raw    []byte
	status int
}

func (e *Failure) Error() string { return fmt.Sprintf("HTTP %d: %s", e.status, e.Raw) }

func (a *Connection) SaveCredentials() error {
	u, _ := url.Parse(a.Origin)
	b, _ := json.Marshal(savedCookie{Origin: a.Origin, Cookies: a.Client.Jar.Cookies(u)})
	if e := os.MkdirAll(filepath.Dir(a.credentials), 0700); e != nil {
		return e
	}
	f, e := os.CreateTemp(filepath.Dir(a.credentials), "cookie-*")
	if e != nil {
		return e
	}
	defer os.Remove(f.Name())
	if _, e = f.Write(b); e != nil {
		f.Close()
		return e
	}
	if e := f.Close(); e != nil {
		return e
	}
	if e := os.Rename(f.Name(), a.credentials); e != nil {
		return e
	}
	return nil
}

func (a *Connection) RemoveCredentials() {
	_ = os.Remove(a.credentials)
}
