package agentinventory

import (
	"bytes"
	"cmp"
	"context"
	"crypto/sha256"
	"encoding/json"
	"io"
	"net/http"
	"net/url"
	"os"
	"os/exec"
	"strings"
	"sync"
	"time"

	"golang.org/x/net/http/httpproxy"
	"golang.org/x/sync/singleflight"
)

type AgentQuota struct {
	Reason     string        `json:"reason,omitempty"`
	ObservedAt string        `json:"observedAt,omitempty"`
	Source     string        `json:"source,omitempty"`
	State      string        `json:"state"`
	Refreshing bool          `json:"refreshing,omitempty"`
	Windows    []quotaWindow `json:"windows,omitempty"`
}

type quotaWindow struct {
	Remaining float64 `json:"remainingPercent"`
	WindowMin int     `json:"windowMinutes,omitempty"`
	ResetsAt  int64   `json:"resetsAt,omitempty"`
	Label     string  `json:"label,omitempty"`
}

type QuotaConnection struct {
	Provider, BaseURL, Key string
	Custom, Gateway        bool
}

type nonBlockingQuotaKey struct{}
type quotaEnvKey struct{}

func withNonBlockingQuota(ctx context.Context) context.Context {
	return context.WithValue(ctx, nonBlockingQuotaKey{}, true)
}

func isNonBlockingQuota(ctx context.Context) bool {
	enabled, _ := ctx.Value(nonBlockingQuotaKey{}).(bool)
	return enabled
}

// WithQuotaEnv attaches Roami's global env pairs (e.g. ~/.roami/env proxy settings)
// so background service quota probes reach external APIs even when systemd omits shell aliases.
func WithQuotaEnv(ctx context.Context, pairs []string) context.Context {
	if len(pairs) == 0 {
		return ctx
	}
	cloned := append([]string(nil), pairs...)
	return context.WithValue(ctx, quotaEnvKey{}, cloned)
}

func quotaEnvPairs(ctx context.Context) []string {
	pairs, _ := ctx.Value(quotaEnvKey{}).([]string)
	return pairs
}

func quotaEnvValue(ctx context.Context, key string) string {
	for i := len(quotaEnvPairs(ctx)) - 1; i >= 0; i-- {
		if k, v, ok := strings.Cut(quotaEnvPairs(ctx)[i], "="); ok && strings.TrimSpace(k) == key {
			return strings.TrimSpace(v)
		}
	}
	return os.Getenv(key)
}

func quotaProcessEnv(ctx context.Context) []string {
	extra := quotaEnvPairs(ctx)
	if len(extra) == 0 {
		return nil
	}
	return mergeQuotaEnv(os.Environ(), extra)
}

func mergeQuotaEnv(base, extra []string) []string {
	out := make([]string, 0, len(base)+len(extra))
	index := make(map[string]int, len(base)+len(extra))
	put := func(entry string) {
		k, _, ok := strings.Cut(entry, "=")
		if !ok || strings.TrimSpace(k) == "" {
			return
		}
		k = strings.TrimSpace(k)
		if pos, exists := index[k]; exists {
			out[pos] = entry
			return
		}
		index[k] = len(out)
		out = append(out, entry)
	}
	for _, entry := range base {
		put(entry)
	}
	for _, entry := range extra {
		put(entry)
	}
	return out
}

func quotaProxyConfig(ctx context.Context) *httpproxy.Config {
	config := httpproxy.FromEnvironment()
	extra := quotaEnvPairs(ctx)
	if len(extra) == 0 {
		return config
	}
	saved := make(map[string]string, len(extra))
	for _, entry := range extra {
		if k, v, ok := strings.Cut(entry, "="); ok {
			saved[strings.TrimSpace(k)] = strings.TrimSpace(v)
		}
	}
	config.HTTPProxy = cmp.Or(saved["HTTP_PROXY"], saved["http_proxy"], config.HTTPProxy)
	config.HTTPSProxy = cmp.Or(saved["HTTPS_PROXY"], saved["https_proxy"], config.HTTPSProxy)
	config.NoProxy = cmp.Or(saved["NO_PROXY"], saved["no_proxy"], config.NoProxy)
	return config
}

func quotaProxyIdentity(ctx context.Context) string {
	cfg := quotaProxyConfig(ctx)
	return cfg.HTTPProxy + "\x00" + cfg.HTTPSProxy + "\x00" + cfg.NoProxy
}

// ReadQuotaFast returns cached or stale quota immediately and caps cold-miss waits
// so list endpoints never stall behind slow external CLI probes.
func ReadQuotaFast(ctx context.Context, row ProfessionalAgent, connection QuotaConnection) AgentQuota {
	return ReadQuota(withNonBlockingQuota(ctx), row, connection)
}

func ReadQuota(ctx context.Context, row ProfessionalAgent, connection QuotaConnection) AgentQuota {
	if connection.Gateway {
		return unavailableQuota("gateway")
	}
	switch row.Kind {
	case "antigravity":
		return antigravityQuota(ctx, row.Binary)
	case "codex":
		return codexQuota(ctx, row.Binary, connection)
	case "claude":
		return claudeQuota(ctx, connection)
	case "mcode":
		return miniMaxQuota(ctx, connection)
	case "opencode":
		return openCodeQuota(ctx, row.Binary, row.Version, connection)
	case "pi":
		return piQuota(ctx, connection)
	default:
		return unavailableQuota("provider_managed")
	}
}

func unavailableQuota(reason string) AgentQuota { return AgentQuota{State: "unknown", Reason: reason} }

func quotaWithWindows(source string, windows []quotaWindow) AgentQuota {
	if len(windows) == 0 {
		return unavailableQuota("no_snapshot")
	}
	return AgentQuota{State: "available", Source: source, Windows: windows, ObservedAt: time.Now().UTC().Format(time.RFC3339)}
}

func appendQuotaWindow(windows []quotaWindow, remaining float64, minutes int, reset int64, label string) []quotaWindow {
	if reset > 0 && reset <= time.Now().Unix() || remaining < 0 || remaining > 100 {
		return windows
	}
	return append(windows, quotaWindow{Remaining: remaining, WindowMin: minutes, ResetsAt: reset, Label: label})
}

func resetTime(value string) int64 {
	reset, err := time.Parse(time.RFC3339Nano, value)
	if err != nil {
		return 0
	}
	return reset.Unix()
}

const quotaOutputLimit = 1 << 20

func readQuotaJSON(path string, result any) error {
	file, err := os.Open(path)
	if err != nil {
		return err
	}
	defer file.Close()
	return json.NewDecoder(io.LimitReader(file, quotaOutputLimit)).Decode(result)
}

type quotaOutput struct{ bytes.Buffer }

func (out *quotaOutput) Write(data []byte) (int, error) {
	if out.Len()+len(data) > quotaOutputLimit {
		return 0, io.ErrShortWrite
	}
	return out.Buffer.Write(data)
}

func quotaCommand(ctx context.Context, binary string, args ...string) ([]byte, error) {
	command := exec.CommandContext(ctx, binary, args...)
	command.Dir, _ = os.UserHomeDir()
	if env := quotaProcessEnv(ctx); len(env) > 0 {
		command.Env = env
	}
	command.WaitDelay = time.Second
	var output quotaOutput
	command.Stdout = &output
	err := command.Run()
	return output.Bytes(), err
}

func requestQuota(ctx context.Context, client *http.Client, endpoint, key string, headers map[string]string, result any) string {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, endpoint, nil)
	if err != nil {
		return "request_failed"
	}
	req.Header.Set("Authorization", "Bearer "+key)
	for name, value := range headers {
		req.Header.Set(name, value)
	}
	guarded := *client
	if client == http.DefaultClient && len(quotaEnvPairs(ctx)) > 0 {
		if base, ok := http.DefaultTransport.(*http.Transport); ok {
			transport := base.Clone()
			proxyFunc := quotaProxyConfig(ctx).ProxyFunc()
			transport.Proxy = func(r *http.Request) (*url.URL, error) {
				return proxyFunc(r.URL)
			}
			guarded.Transport = transport
		}
	}
	guarded.CheckRedirect = func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }
	res, err := guarded.Do(req)
	if err != nil {
		return "request_failed"
	}
	defer res.Body.Close()
	switch res.StatusCode {
	case http.StatusUnauthorized:
		return "login_expired"
	case http.StatusForbidden:
		return "plan_unavailable"
	case http.StatusTooManyRequests:
		return "rate_limited"
	case http.StatusOK:
		if json.NewDecoder(io.LimitReader(res.Body, quotaOutputLimit)).Decode(result) == nil {
			return ""
		}
	}
	return "request_failed"
}

var (
	quotaProbes           singleflight.Group
	nonBlockingQuotaGrace = 150 * time.Millisecond
	quotaStaleWindow      = 15 * time.Minute
	quotaProbeTimeout     = 25 * time.Second
)

var quotaResults = struct {
	sync.Mutex
	entries map[[32]byte]quotaResult
}{entries: make(map[[32]byte]quotaResult)}

type quotaResult struct {
	quota      AgentQuota
	freshUntil time.Time
	staleUntil time.Time
}

func cachedQuota(ctx context.Context, identity string, ttl time.Duration, query func(context.Context) AgentQuota) AgentQuota {
	key := sha256.Sum256([]byte(identity + "\x00" + quotaProxyIdentity(ctx)))
	now := time.Now()
	quotaResults.Lock()
	entry, ok := quotaResults.entries[key]
	quotaResults.Unlock()
	if ok && now.Before(entry.freshUntil) {
		return entry.quota
	}

	ch := quotaProbes.DoChan(string(key[:]), func() (any, error) {
		start := time.Now()
		quotaResults.Lock()
		cached, exists := quotaResults.entries[key]
		quotaResults.Unlock()
		if exists && start.Before(cached.freshUntil) {
			return cached.quota, nil
		}
		probe, cancel := context.WithTimeout(context.WithoutCancel(ctx), quotaProbeTimeout)
		defer cancel()
		q := query(probe)
		effectiveTTL := ttl
		if q.State != "available" && q.Reason != "rate_limited" {
			effectiveTTL = min(effectiveTTL, 30*time.Second)
		}
		doneAt := time.Now()
		freshUntil := doneAt.Add(effectiveTTL)
		for _, window := range q.Windows {
			if window.ResetsAt > 0 && time.Unix(window.ResetsAt, 0).Before(freshUntil) {
				freshUntil = time.Unix(window.ResetsAt, 0)
			}
		}
		staleUntil := doneAt.Add(quotaStaleWindow)
		if candidate := freshUntil.Add(quotaStaleWindow); candidate.After(staleUntil) {
			staleUntil = candidate
		}
		quotaResults.Lock()
		for id, result := range quotaResults.entries {
			if !doneAt.Before(result.staleUntil) {
				delete(quotaResults.entries, id)
			}
		}
		quotaResults.entries[key] = quotaResult{quota: q, freshUntil: freshUntil, staleUntil: staleUntil}
		quotaResults.Unlock()
		return q, nil
	})

	if isNonBlockingQuota(ctx) {
		if ok && now.Before(entry.staleUntil) {
			select {
			case result := <-ch:
				return result.Val.(AgentQuota)
			default:
				stale := entry.quota
				stale.Refreshing = true
				return stale
			}
		}
		timer := time.NewTimer(nonBlockingQuotaGrace)
		defer timer.Stop()
		select {
		case result := <-ch:
			return result.Val.(AgentQuota)
		case <-timer.C:
			return AgentQuota{State: "unknown", Reason: "loading", Refreshing: true}
		case <-ctx.Done():
			return unavailableQuota("request_failed")
		}
	}

	select {
	case result := <-ch:
		return result.Val.(AgentQuota)
	case <-ctx.Done():
		return unavailableQuota("request_failed")
	}
}
