package server

import (
	"context"
	"errors"
	"io"
	"net"
	"net/http"
	"net/http/httptrace"
	"net/http/httputil"
	"os"
	"strings"
	"sync"
	"sync/atomic"
	"syscall"
	"time"

	"github.com/gin-gonic/gin"
	"github.com/ybz21/Roami/internal/agent/runtime"
	"github.com/ybz21/Roami/internal/modelgateway"
	"github.com/ybz21/Roami/internal/server/agentproxy"
	"github.com/ybz21/Roami/internal/server/config"
)

const agentProxyRetryWindow = 2500 * time.Millisecond

var agentProxyRetryBackoffs = []time.Duration{
	150 * time.Millisecond,
	300 * time.Millisecond,
	600 * time.Millisecond,
	1200 * time.Millisecond,
}

type trackingReadCloser struct {
	rc   io.ReadCloser
	read atomic.Bool
}

func (t *trackingReadCloser) Read(p []byte) (int, error) {
	t.read.Store(true)
	return t.rc.Read(p)
}

// Close is deferred to agentRetryTransport.RoundTrip so pre-dial retries keep the unread body.
func (t *trackingReadCloser) Close() error { return nil }

type agentNonIdempotentTransport struct {
	standard, marketplace, models, recovery *http.Transport
}

func newAgentNonIdempotentTransport(socket string) http.RoundTripper {
	noKeepAlive := func(sock string, headerTimeout time.Duration) *http.Transport {
		tr := agentruntime.Transport(sock)
		tr.ResponseHeaderTimeout = headerTimeout
		// Disable keep-alives so net/http never internally replays empty-body idempotency-keyed writes on a reused socket.
		tr.DisableKeepAlives = true
		return tr
	}
	return agentNonIdempotentTransport{
		standard:    noKeepAlive(socket, 15*time.Second),
		marketplace: noKeepAlive(socket, 100*time.Second),
		models:      noKeepAlive(modelgateway.Socket(socket), 100*time.Second),
		recovery:    noKeepAlive(socket, 0),
	}
}

func (t agentNonIdempotentTransport) RoundTrip(r *http.Request) (*http.Response, error) {
	if strings.HasPrefix(r.URL.Path, "/v1/model-gateway/") {
		return t.models.RoundTrip(r)
	}
	if r.Method == http.MethodPost && strings.HasPrefix(r.URL.Path, "/v1/swarms/") &&
		strings.HasSuffix(r.URL.Path, "/recovery/run") && strings.Count(r.URL.Path, "/") == 5 {
		return t.recovery.RoundTrip(r)
	}
	if r.URL.Path == "/v1/model-settings/verify" || strings.HasPrefix(r.URL.Path, "/v1/capability-markets") ||
		(strings.HasPrefix(r.URL.Path, "/v1/capability-imports/mcp/") && strings.HasSuffix(r.URL.Path, "/connect")) {
		return t.marketplace.RoundTrip(r)
	}
	return t.standard.RoundTrip(r)
}

type agentRetryTransport struct {
	base          http.RoundTripper
	nonIdempotent http.RoundTripper
	backoffs      []time.Duration
	maxWindow     time.Duration
}

func wrapAgentRuntimeProxy(handler http.Handler, socket string) http.Handler {
	rp, ok := handler.(*httputil.ReverseProxy)
	if !ok || rp.Transport == nil {
		return handler
	}
	rp.Transport = &agentRetryTransport{
		base:          rp.Transport,
		nonIdempotent: newAgentNonIdempotentTransport(socket),
		backoffs:      agentProxyRetryBackoffs,
		maxWindow:     agentProxyRetryWindow,
	}
	return rp
}

func isIdempotentAgentMethod(method string) bool {
	return method == http.MethodGet || method == http.MethodHead || method == http.MethodOptions
}

func isAgentDialError(err error) bool {
	var opErr *net.OpError
	if !errors.As(err, &opErr) || opErr.Op != "dial" {
		return false
	}
	return errors.Is(err, syscall.ECONNREFUSED) ||
		errors.Is(err, syscall.ENOENT) ||
		errors.Is(err, os.ErrNotExist) ||
		errors.Is(err, syscall.EAGAIN) ||
		errors.Is(err, syscall.ECONNRESET) ||
		errors.Is(err, syscall.EPIPE)
}

func isTransientAgentConnError(err error) bool {
	return isAgentDialError(err) ||
		errors.Is(err, io.EOF) ||
		errors.Is(err, io.ErrUnexpectedEOF) ||
		errors.Is(err, syscall.ECONNRESET) ||
		errors.Is(err, syscall.EPIPE) ||
		errors.Is(err, syscall.ECONNABORTED)
}

func canRetryAgentProxyError(method string, err error, gotConn, wroteHeaders, wroteRequest, bodyRead bool) bool {
	if err == nil || errors.Is(err, context.Canceled) || errors.Is(err, context.DeadlineExceeded) {
		return false
	}
	if bodyRead {
		return false
	}
	if isAgentDialError(err) && !gotConn && !wroteHeaders && !wroteRequest {
		return true
	}
	return isIdempotentAgentMethod(method) && isTransientAgentConnError(err)
}

func (t *agentRetryTransport) RoundTrip(req *http.Request) (*http.Response, error) {
	var tracked *trackingReadCloser
	if req.Body != nil && req.Body != http.NoBody {
		origBody := req.Body
		defer origBody.Close()
		tracked = &trackingReadCloser{rc: origBody}
	}
	deadline := time.Now().Add(t.maxWindow)
	for attempt := 0; ; attempt++ {
		var gotConn, wroteHeaders, wroteRequest atomic.Bool
		trace := &httptrace.ClientTrace{
			GotConn:      func(httptrace.GotConnInfo) { gotConn.Store(true) },
			WroteHeaders: func() { wroteHeaders.Store(true) },
			WroteRequest: func(httptrace.WroteRequestInfo) { wroteRequest.Store(true) },
		}
		attemptReq := req.Clone(httptrace.WithClientTrace(req.Context(), trace))
		if tracked != nil {
			attemptReq.Body = tracked
		}
		upstream := t.base
		if !isIdempotentAgentMethod(req.Method) && t.nonIdempotent != nil {
			upstream = t.nonIdempotent
		}
		resp, err := upstream.RoundTrip(attemptReq)
		if err == nil {
			return resp, nil
		}
		if attempt >= len(t.backoffs) || req.Context().Err() != nil {
			return nil, err
		}
		bodyRead := tracked != nil && tracked.read.Load()
		if !canRetryAgentProxyError(req.Method, err, gotConn.Load(), wroteHeaders.Load(), wroteRequest.Load(), bodyRead) {
			return nil, err
		}
		remaining := time.Until(deadline)
		delay := t.backoffs[attempt]
		if remaining <= 0 || delay > remaining {
			return nil, err
		}
		timer := time.NewTimer(delay)
		select {
		case <-timer.C:
		case <-req.Context().Done():
			timer.Stop()
			return nil, req.Context().Err()
		}
	}
}

func mountAgentRuntime(g *gin.RouterGroup, cfg Config) {
	var mu sync.Mutex
	var handler http.Handler
	forward := func(c *gin.Context) {
		mu.Lock()
		if handler == nil {
			paths, err := agentruntime.Resolve(config.Home(), cfg.DataDir)
			if err != nil {
				mu.Unlock()
				c.JSON(http.StatusServiceUnavailable, gin.H{"error": gin.H{"code": "AGENT_RUNTIME_UNAVAILABLE"}})
				return
			}
			handler = wrapAgentRuntimeProxy(agentproxy.Proxy(paths.Socket), paths.Socket)
		}
		h := handler
		mu.Unlock()
		h.ServeHTTP(c.Writer, c.Request)
	}
	for _, route := range []struct{ method, path string }{
		{"GET", "/agent/model-gateway/plugins/packages"}, {"POST", "/agent/model-gateway/plugins/import"}, {"POST", "/agent/model-gateway/plugins/inspect"}, {"POST", "/agent/model-gateway/plugins/sources"}, {"GET", "/agent/model-gateway/plugins/sources/:source/info"}, {"POST", "/agent/model-gateway/plugins/sources/:source/options"}, {"POST", "/agent/model-gateway/plugins/sources/:source/auth"}, {"GET", "/agent/model-gateway/plugins/sources/:source/auth-jobs/:job"}, {"DELETE", "/agent/model-gateway/plugins/sources/:source/auth-jobs/:job"},
		{"GET", "/agent/model-gateway/plugins/community"}, {"POST", "/agent/model-gateway/plugins/community"},
		{"GET", "/agent/model-gateway/plugins/sources/:source/usage"}, {"POST", "/agent/model-gateway/plugins/sources/:source/check-in"}, {"GET", "/agent/model-gateway/plugins/sources/:source/calls"},
		{"GET", "/agent/model-gateway/access-keys"}, {"POST", "/agent/model-gateway/access-keys"}, {"PATCH", "/agent/model-gateway/access-keys/:id"}, {"DELETE", "/agent/model-gateway/access-keys/:id"}, {"POST", "/agent/model-gateway/access-keys/:id/rotate"},
		{"GET", "/agent/model-gateway/access-key"}, {"PUT", "/agent/model-gateway/access-key"}, {"DELETE", "/agent/model-gateway/access-key"},
		{"POST", "/agent/model-gateway/monitor/check"}, {"GET", "/agent/model-gateway/monitor"}, {"GET", "/agent/model-gateway/monitor/requests/:request"}, {"GET", "/agent/model-gateway/settings/sources/:source"}, {"PUT", "/agent/model-gateway/settings/sources/:source"},
		{"GET", "/agent/model-gateway/allowance"}, {"GET", "/agent/model-gateway/settings"}, {"PUT", "/agent/model-gateway/settings"},
		{"GET", "/agent/model-gateway/models"}, {"GET", "/agent/model-gateway/catalog/routing"}, {"GET", "/agent/model-gateway/catalog"}, {"PUT", "/agent/model-gateway/catalog"}, {"POST", "/agent/model-gateway/catalog/apply"},
		{"GET", "/agent/model-gateway/network"}, {"PUT", "/agent/model-gateway/network"},
		{"POST", "/agent/model-gateway/catalog/discover"}, {"POST", "/agent/model-gateway/catalog/roles"}, {"POST", "/agent/model-gateway/catalog/source-models"},
		{"GET", "/agent/model-gateway/catalog/local-sources"}, {"POST", "/agent/model-gateway/catalog/local-sources"},
		{"GET", "/agent/model-gateway/usage"}, {"PUT", "/agent/model-gateway/calls/:call"},
		{"GET", "/agent/capability-markets"}, {"PUT", "/agent/capability-markets"},
		{"GET", "/agent/capability-markets/:source/search"}, {"POST", "/agent/capability-markets/preview"},
		{"POST", "/agent/capability-markets/prepare"}, {"POST", "/agent/capability-markets/install"},
		{"PUT", "/agent/capability-imports/:kind/:name"}, {"DELETE", "/agent/capability-imports/:kind/:name"}, {"POST", "/agent/capability-imports/mcp/:name/connect"}, {"GET", "/agent/capability-imports"}, {"POST", "/agent/capability-imports/:kind"}, {"GET", "/agent/capability-settings"}, {"PUT", "/agent/capability-settings"}, {"POST", "/agent/main-conversation"}, {"GET", "/agent/swarms"}, {"POST", "/agent/swarms"}, {"GET", "/agent/swarms/:sid"}, {"GET", "/agent/swarms/:sid/posts"}, {"GET", "/agent/swarms/:sid/inbox"}, {"GET", "/agent/swarms/:sid/members"}, {"POST", "/agent/swarms/:sid/execution-migrations"}, {"POST", "/agent/swarms/:sid/members"}, {"POST", "/agent/swarms/:sid/members/lifecycle"}, {"GET", "/agent/swarms/:sid/members/:member"}, {"GET", "/agent/swarms/:sid/members/:member/messages"}, {"POST", "/agent/swarms/:sid/plan"}, {"POST", "/agent/swarms/:sid/dependencies"}, {"POST", "/agent/swarms/:sid/control"}, {"POST", "/agent/swarms/:sid/messages"}, {"GET", "/agent/swarms/:sid/events"}, {"GET", "/agent/status"}, {"GET", "/agent/conversations"}, {"POST", "/agent/conversations"},
		{"POST", "/agent/attachments"},
		{"PUT", "/agent/swarms/:sid/memory"}, {"PUT", "/agent/swarms/:sid/profile"}, {"PATCH", "/agent/swarms/:sid/members/:member"}, {"PUT", "/agent/swarms/:sid/members/:member/execution"}, {"POST", "/agent/swarms/:sid/members/:member/model"}, {"DELETE", "/agent/swarms/:sid/members/:member/model"}, {"POST", "/agent/swarms/:sid/members/:member/model/reconcile"}, {"POST", "/agent/swarms/:sid/members/:member/context-rollover"},
		{"GET", "/agent/traces"},
		{"GET", "/agent/improvement/cycles"}, {"GET", "/agent/improvement/cycles/:cycle_id"},
		{"GET", "/agent/improvement"}, {"PUT", "/agent/improvement/preferences"},
		{"GET", "/agent/improvement/cases"},
		{"POST", "/agent/improvement/machines"}, {"POST", "/agent/improvement/requests"},
		{"POST", "/agent/improvement/requests/:request_id/cancel"},
		{"POST", "/agent/improvement/releases"}, {"POST", "/agent/improvement/rollback"},
		{"POST", "/agent/improvement/prepare"},
		{"GET", "/agent/improvement/research"},
		{"PUT", "/agent/improvement/research"}, {"POST", "/agent/improvement/preview"},
		{"PUT", "/agent/improvement/pipeline/settings"}, {"POST", "/agent/improvement/pipeline/requests"},
		{"GET", "/agent/improvement/pipeline/runs/:run_id"},
		{"GET", "/agent/improvement/pipeline/runs/:run_id/results"},
		{"GET", "/agent/improvement/pipeline/runs/:run_id/artifacts/:artifact_id"},
		{"POST", "/agent/improvement/pipeline/runs/:run_id/resume"}, {"POST", "/agent/improvement/pipeline/runs/:run_id/publish"},
		{"POST", "/agent/improvement/research/:action_id/resume"},
		{"GET", "/agent/conversations/:cid/identity"}, {"POST", "/agent/conversations/:cid/preflight"}, {"GET", "/agent/conversations/:cid/debug"}, {"GET", "/agent/conversations/:cid/debug/trace"},
		{"GET", "/agent/conversations/:cid/execution"}, {"PUT", "/agent/conversations/:cid/execution"}, {"PATCH", "/agent/conversations/:cid/execution"},
		{"POST", "/agent/conversations/:cid/execution/model"}, {"DELETE", "/agent/conversations/:cid/execution/model"}, {"POST", "/agent/conversations/:cid/execution/model/reconcile"},
		{"PUT", "/agent/conversations/:cid/execution/review-model"}, {"PATCH", "/agent/conversations/:cid/execution/review-model"}, {"POST", "/agent/conversations/:cid/execution/retry"}, {"POST", "/agent/swarms/:sid/goal/wake"}, {"POST", "/agent/swarms/:sid/recovery/run"},
		{"GET", "/agent/swarms/:sid/schedule"}, {"PUT", "/agent/swarms/:sid/schedule"},
		{"GET", "/agent/swarms/:sid/pulse"}, {"GET", "/agent/swarms/:sid/approvals"}, {"POST", "/agent/swarms/:sid/approvals/:intent/decision"},
		{"DELETE", "/agent/attachments/:attachment"},
		{"GET", "/agent/model-settings"}, {"PUT", "/agent/model-settings"}, {"POST", "/agent/model-settings/verify"}, {"GET", "/agent/model-usage"}, {"GET", "/agent/models"}, {"POST", "/agent/models"},
		{"GET", "/agent/conversations/:cid/messages/:mid"}, {"DELETE", "/agent/conversations/:cid/messages/:mid"},
		{"GET", "/agent/conversations/:cid/activities/:aid"}, {"GET", "/agent/conversations/:cid/messages"}, {"POST", "/agent/conversations/:cid/messages"}, {"POST", "/agent/conversations/:cid/wake"},
		{"GET", "/agent/conversations/:cid/events"}, {"POST", "/agent/conversations/:cid/fork"},
		{"GET", "/agent/conversations/:cid/context"}, {"GET", "/agent/conversations/:cid/context/snapshots/:snapshot"},
		{"POST", "/agent/conversations/:cid/compact"}, {"GET", "/agent/conversations/:cid/compactions/:operation"},
		{"POST", "/agent/conversations/:cid/compactions/:operation/cancel"}, {"POST", "/agent/conversations/:cid/read"},
		{"GET", "/agent/notification-deliveries"},
		{"GET", "/agent/notification-preferences"}, {"PUT", "/agent/notification-preferences"},
		{"GET", "/agent/reminders"}, {"POST", "/agent/reminders"}, {"DELETE", "/agent/reminders/:reminder"},
		{"GET", "/agent/notifications/summary"}, {"POST", "/agent/notifications/read"},
		{"GET", "/agent/notification-list"}, {"GET", "/agent/task-list"},
		{"GET", "/agent/notifications"}, {"GET", "/agent/tasks/:task"}, {"GET", "/agent/tasks"}, {"POST", "/agent/tasks"},
		{"GET", "/agent/artifacts"}, {"GET", "/agent/artifacts/:artifact"}, {"GET", "/agent/artifacts/:artifact/content"}, {"DELETE", "/agent/artifacts/:artifact"},
		{"POST", "/agent/tasks/:task/steer"}, {"GET", "/agent/tasks/:task/steering/:operation"},
		{"POST", "/agent/native-sessions"}, {"GET", "/agent/native-sessions"}, {"GET", "/agent/native-sessions/:session"}, {"PATCH", "/agent/native-sessions/:session"}, {"GET", "/agent/native-sessions/:session/conversation"}, {"GET", "/agent/native-sessions/:session/events"},
		{"POST", "/agent/tasks/:task/close-session"},
		{"POST", "/agent/tasks/:task/cancel"}, {"POST", "/agent/tasks/:task/verify"},
		{"POST", "/agent/tasks/:task/reconcile"},
		{"GET", "/agent/tasks/:task/activities"}, {"GET", "/agent/tasks/:task/activities/:activity"}, {"GET", "/agent/tasks/:task/conversation"},
		{"GET", "/agent/tasks/:task/resources"}, {"GET", "/agent/resources/:resource"},
		{"POST", "/agent/resources/:resource/pause"}, {"POST", "/agent/resources/:resource/resume"},
		{"GET", "/agent/memories/:memory"}, {"GET", "/agent/memories"}, {"POST", "/agent/memories"}, {"DELETE", "/agent/memories/:memory"},
		{"POST", "/agent/memories/:memory/confirm"},
		{"GET", "/agent/memories/:memory/sources"}, {"GET", "/agent/memories/:memory/detail"}, {"GET", "/agent/memories/:memory/history"},
	} {
		g.Handle(route.method, route.path, forward)
	}
}
