package auth

import (
	"context"
	"crypto/hmac"
	"crypto/rand"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"net/http"
	"strings"
	"sync"
	"time"
)

const sdkTokenPrefix = "sdk1."

// SDKClaims defines the server-enforced capability boundary for a remote SDK client.
type SDKClaims struct {
	Subject              string            `json:"sub"`
	AppID                string            `json:"appId,omitempty"`
	TenantID             string            `json:"tenantId,omitempty"`
	ExpiresAt            int64             `json:"exp"`
	Scopes               []string          `json:"scopes,omitempty"`
	AllowedAgents        []string          `json:"allowedAgents,omitempty"`
	DefaultAgent         string            `json:"defaultAgent,omitempty"`
	AllowedRoots         []string          `json:"allowedRoots,omitempty"`
	AllowCreateEphemeral bool              `json:"allowCreateEphemeral,omitempty"`
	AllowWorktree        bool              `json:"allowWorktree,omitempty"`
	MaxUploadBytes       int64             `json:"maxUploadBytes,omitempty"`
	ReadOnly             bool              `json:"readOnly,omitempty"`
	AllowInlineSkills    bool              `json:"allowInlineSkills,omitempty"`
	AllowedMCPHosts      []string          `json:"allowedMcpHosts,omitempty"`
	AllowedStdioTemplate []string          `json:"allowedStdioTemplates,omitempty"`
	PinnedSkills         []string          `json:"pinnedSkills,omitempty"`
	PinnedMCPs           []string          `json:"pinnedMcps,omitempty"`
	SecretBindings       map[string]string `json:"secretBindings,omitempty"`
}

func (c *SDKClaims) HasScope(scope string) bool {
	if c == nil {
		return true
	}
	if len(c.Scopes) == 0 {
		return true
	}
	for _, s := range c.Scopes {
		if s == "*" || s == scope {
			return true
		}
	}
	return false
}

func (c *SDKClaims) AllowsAgent(kind string) bool {
	if c == nil || len(c.AllowedAgents) == 0 {
		return true
	}
	for _, a := range c.AllowedAgents {
		if a == "*" || strings.EqualFold(a, kind) {
			return true
		}
	}
	return false
}

type sdkClaimsKey struct{}

// WithSDKClaims attaches verified SDK claims to the request context.
func WithSDKClaims(r *http.Request, claims *SDKClaims) *http.Request {
	return r.WithContext(context.WithValue(r.Context(), sdkClaimsKey{}, claims))
}

// SDKClaimsFromContext returns verified SDK claims when the request used an EmbedToken or WS ticket.
func SDKClaimsFromContext(ctx context.Context) (*SDKClaims, bool) {
	if ctx == nil {
		return nil, false
	}
	claims, ok := ctx.Value(sdkClaimsKey{}).(*SDKClaims)
	return claims, ok && claims != nil
}

type wsTicketEntry struct {
	claims    *SDKClaims
	expiresAt time.Time
}

type wsTicketStore struct {
	mu      sync.Mutex
	entries map[string]wsTicketEntry
}

func newWSTicketStore() *wsTicketStore {
	return &wsTicketStore{entries: make(map[string]wsTicketEntry)}
}

func (s *wsTicketStore) issue(claims *SDKClaims, ttl time.Duration) string {
	if ttl <= 0 {
		ttl = 30 * time.Second
	}
	raw := make([]byte, 24)
	if _, err := rand.Read(raw); err != nil {
		raw = []byte(time.Now().Format(time.RFC3339Nano))
	}
	tok := hex.EncodeToString(raw)
	now := time.Now()
	s.mu.Lock()
	for k, v := range s.entries {
		if now.After(v.expiresAt) {
			delete(s.entries, k)
		}
	}
	var cloned *SDKClaims
	if claims != nil {
		cp := *claims
		cloned = &cp
	}
	s.entries[tok] = wsTicketEntry{claims: cloned, expiresAt: now.Add(ttl)}
	s.mu.Unlock()
	return tok
}

func (s *wsTicketStore) consume(tok string) (*SDKClaims, bool) {
	tok = strings.TrimSpace(tok)
	if tok == "" {
		return nil, false
	}
	now := time.Now()
	s.mu.Lock()
	entry, ok := s.entries[tok]
	if ok {
		delete(s.entries, tok)
	}
	s.mu.Unlock()
	if !ok || now.After(entry.expiresAt) {
		return nil, false
	}
	return entry.claims, true
}

// SetSDKAPIKey sets the master key used by third-party BFFs to mint scoped EmbedTokens.
func (a *Auth) SetSDKAPIKey(key string) {
	a.mu.Lock()
	a.sdkAPIKey = strings.TrimSpace(key)
	a.mu.Unlock()
}

// VerifyCookieToken verifies a signed admin session cookie value.
func (a *Auth) VerifyCookieToken(tok string) bool {
	return a.verify(tok)
}

// VerifySDKAPIKey performs a constant-time check against the configured master SDK API key.
func (a *Auth) VerifySDKAPIKey(candidate string) bool {
	candidate = strings.TrimSpace(candidate)
	if candidate == "" {
		return false
	}
	a.mu.Lock()
	key := a.sdkAPIKey
	a.mu.Unlock()
	return key != "" && subtle.ConstantTimeCompare([]byte(candidate), []byte(key)) == 1
}

// IssueSDKToken signs a scoped EmbedToken for remote SDK clients.
func (a *Auth) IssueSDKToken(claims SDKClaims, ttl time.Duration) (string, int64, error) {
	if ttl <= 0 {
		ttl = 30 * time.Minute
	}
	if ttl > 24*time.Hour {
		ttl = 24 * time.Hour
	}
	if claims.ExpiresAt <= 0 {
		claims.ExpiresAt = time.Now().Add(ttl).Unix()
	}
	if strings.TrimSpace(claims.Subject) == "" {
		claims.Subject = "sdk-client"
	}
	raw, err := json.Marshal(claims)
	if err != nil {
		return "", 0, err
	}
	encoded := base64.RawURLEncoding.EncodeToString(raw)
	sig := a.sdkSign(encoded)
	return sdkTokenPrefix + encoded + "." + sig, claims.ExpiresAt, nil
}

// VerifySDKToken validates signature and expiry of a scoped EmbedToken.
func (a *Auth) VerifySDKToken(tok string) (*SDKClaims, error) {
	if !strings.HasPrefix(tok, sdkTokenPrefix) {
		return nil, errors.New("invalid token prefix")
	}
	rest := strings.TrimPrefix(tok, sdkTokenPrefix)
	parts := strings.Split(rest, ".")
	if len(parts) != 2 || parts[0] == "" || parts[1] == "" {
		return nil, errors.New("malformed token")
	}
	expected := a.sdkSign(parts[0])
	if !hmac.Equal([]byte(expected), []byte(parts[1])) {
		return nil, errors.New("invalid signature")
	}
	raw, err := base64.RawURLEncoding.DecodeString(parts[0])
	if err != nil {
		return nil, err
	}
	var claims SDKClaims
	if err := json.Unmarshal(raw, &claims); err != nil {
		return nil, err
	}
	if claims.ExpiresAt <= time.Now().Unix() {
		return nil, errors.New("token expired")
	}
	return &claims, nil
}

func (a *Auth) sdkSign(payload string) string {
	m := hmac.New(sha256.New, a.secret)
	m.Write([]byte("roami-sdk-v1:"))
	m.Write([]byte(payload))
	return hex.EncodeToString(m.Sum(nil))
}

// IssueWSTicket mints a single-use short-lived WebSocket connection ticket.
func (a *Auth) IssueWSTicket(claims *SDKClaims, ttl time.Duration) string {
	return a.wsTickets.issue(claims, ttl)
}

// ConsumeWSTicket validates and invalidates a single-use WebSocket ticket.
func (a *Auth) ConsumeWSTicket(tok string) (*SDKClaims, bool) {
	return a.wsTickets.consume(tok)
}

// extractBearerToken reads a Bearer token from Authorization header.
func extractBearerToken(r *http.Request) string {
	h := strings.TrimSpace(r.Header.Get("Authorization"))
	if len(h) > 7 && strings.EqualFold(h[:7], "Bearer ") {
		return strings.TrimSpace(h[7:])
	}
	return ""
}

// extractWSTicket reads a single-use ticket from Sec-WebSocket-Protocol or query parameter.
func extractWSTicket(r *http.Request) string {
	for _, proto := range strings.Split(r.Header.Get("Sec-WebSocket-Protocol"), ",") {
		p := strings.TrimSpace(proto)
		if strings.HasPrefix(p, "roami-ticket.") {
			return strings.TrimPrefix(p, "roami-ticket.")
		}
	}
	return strings.TrimSpace(r.URL.Query().Get("ws_ticket"))
}
