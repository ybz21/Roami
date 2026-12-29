package townrelay

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/gin-gonic/gin"
	"github.com/gorilla/websocket"
)

func init() {
	gin.SetMode(gin.TestMode)
}

func wsURLFromHTTP(httpURL, path string) string {
	return "ws" + strings.TrimPrefix(httpURL, "http") + path
}

func readJSONTimeout(t *testing.T, conn *websocket.Conn, timeout time.Duration) map[string]any {
	t.Helper()
	_ = conn.SetReadDeadline(time.Now().Add(timeout))
	_, raw, err := conn.ReadMessage()
	if err != nil {
		t.Fatalf("read ws frame: %v", err)
	}
	var m map[string]any
	if err := json.Unmarshal(raw, &m); err != nil {
		t.Fatalf("unmarshal frame %q: %v", string(raw), err)
	}
	return m
}

func listPublicCitiesHTTP(t *testing.T, baseURL string) []PublicCityEntry {
	t.Helper()
	resp, err := http.Get(baseURL + "/api/city-relay/cities")
	if err != nil {
		t.Fatalf("GET /cities: %v", err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("GET /cities status = %d", resp.StatusCode)
	}
	var body struct {
		Data struct {
			Cities []PublicCityEntry `json:"cities"`
		} `json:"data"`
	}
	if err := json.NewDecoder(resp.Body).Decode(&body); err != nil {
		t.Fatalf("decode /cities: %v", err)
	}
	return body.Data.Cities
}

func TestRelayPublicDirectoryInviteAuthAndOfflineRemoval(t *testing.T) {
	relay := NewRelay(Config{
		HeartbeatInterval: 30 * time.Second,
		HostTimeout:       10 * time.Second,
	})
	defer relay.Close()
	srv := httptest.NewServer(relay.Handler())
	defer srv.Close()

	// 1. Register a public city host.
	pubHost, _, err := websocket.DefaultDialer.Dial(wsURLFromHTTP(srv.URL, "/api/city-relay/host/register"), nil)
	if err != nil {
		t.Fatalf("dial public host: %v", err)
	}
	defer pubHost.Close()
	if err := pubHost.WriteJSON(map[string]any{
		"type":        MsgHostHello,
		"cityId":      "city-pub-1",
		"token":       "tok-pub-1",
		"cityName":    "Emerald Bay",
		"handle":      "alice",
		"cityLevel":   6,
		"livability":  88,
		"mode":        ModePublic,
		"maxVisitors": 10,
		"version":     1,
	}); err != nil {
		t.Fatalf("write pub hello: %v", err)
	}
	welcome := readJSONTimeout(t, pubHost, 2*time.Second)
	if welcome["type"] != MsgRelayWelcome {
		t.Fatalf("expected relay.welcome, got %+v", welcome)
	}

	// 2. Register an invite-only city host.
	invHost, _, err := websocket.DefaultDialer.Dial(wsURLFromHTTP(srv.URL, "/api/city-relay/host/register"), nil)
	if err != nil {
		t.Fatalf("dial invite host: %v", err)
	}
	defer invHost.Close()
	if err := invHost.WriteJSON(map[string]any{
		"type":        MsgHostHello,
		"cityId":      "city-inv-1",
		"token":       "tok-inv-1",
		"cityName":    "Secret Garden",
		"handle":      "bob",
		"cityLevel":   4,
		"livability":  92,
		"mode":        ModeInvite,
		"inviteCode":  "open-sesame",
		"maxVisitors": 5,
		"version":     1,
	}); err != nil {
		t.Fatalf("write inv hello: %v", err)
	}
	if w2 := readJSONTimeout(t, invHost, 2*time.Second); w2["type"] != MsgRelayWelcome {
		t.Fatalf("expected relay.welcome for invite city, got %+v", w2)
	}

	// 3. GET /api/city-relay/cities must list ONLY public cities (never invite cities or secrets).
	cities := listPublicCitiesHTTP(t, srv.URL)
	if len(cities) != 1 || cities[0].CityID != "city-pub-1" || cities[0].CityName != "Emerald Bay" {
		t.Fatalf("unexpected public directory: %+v", cities)
	}

	// 4. Invite city rejects missing or wrong inviteCode with HTTP 403.
	for _, path := range []string{
		"/api/city-relay/visit/city-inv-1",
		"/api/city-relay/visit/city-inv-1?inviteCode=wrong-code",
	} {
		_, resp, err := websocket.DefaultDialer.Dial(wsURLFromHTTP(srv.URL, path), nil)
		if err == nil {
			t.Fatalf("expected dial to %s to fail", path)
		}
		if resp == nil || resp.StatusCode != http.StatusForbidden {
			status := 0
			if resp != nil {
				status = resp.StatusCode
			}
			t.Fatalf("dial %s status = %d, want 403", path, status)
		}
	}

	// 5. Unknown/offline city returns HTTP 404.
	_, resp404, err := websocket.DefaultDialer.Dial(wsURLFromHTTP(srv.URL, "/api/city-relay/visit/city-nonexistent"), nil)
	if err == nil || resp404 == nil || resp404.StatusCode != http.StatusNotFound {
		t.Fatalf("expected 404 for unknown city, got err=%v resp=%v", err, resp404)
	}

	// 6. Correct invite code succeeds and triggers snapshot request on invite host.
	invVisitor, _, err := websocket.DefaultDialer.Dial(wsURLFromHTTP(srv.URL, "/api/city-relay/visit/city-inv-1?inviteCode=open-sesame"), nil)
	if err != nil {
		t.Fatalf("dial invite visitor with valid code: %v", err)
	}
	defer invVisitor.Close()

	// Host responds to relay.snapshot_req.
	for {
		msg := readJSONTimeout(t, invHost, 2*time.Second)
		if msg["type"] == MsgRelaySnapshotReq {
			_ = invHost.WriteJSON(map[string]any{
				"type":      MsgCitySnapshot,
				"requestId": msg["requestId"],
				"version":   1,
				"snapshot": map[string]any{
					"cityName": "Secret Garden",
					"handle":   "bob",
				},
			})
			break
		}
	}
	snapMsg := readJSONUntilType(t, invVisitor, MsgCitySnapshot, 2*time.Second)
	if snapMsg["type"] != MsgCitySnapshot {
		t.Fatalf("expected city.snapshot, got %+v", snapMsg)
	}

	// 7. Closing public host removes it from directory immediately.
	_ = pubHost.Close()
	deadline := time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) {
		if len(listPublicCitiesHTTP(t, srv.URL)) == 0 {
			break
		}
		time.Sleep(20 * time.Millisecond)
	}
	if remaining := listPublicCitiesHTTP(t, srv.URL); len(remaining) != 0 {
		t.Fatalf("expected empty public directory after host disconnect, got %+v", remaining)
	}
}

func TestRelayMultiVisitorFanOutMaxVisitorsReactRateLimitAndDisconnect(t *testing.T) {
	relay := NewRelay(Config{
		HeartbeatInterval: 30 * time.Second,
		HostTimeout:       10 * time.Second,
		ReactWindow:       5 * time.Second,
		ReactMaxPerWindow: 2,
		ReactMinInterval:  10 * time.Millisecond,
	})
	defer relay.Close()
	srv := httptest.NewServer(relay.Handler())
	defer srv.Close()

	const maxVisitors = 8
	hostConn, _, err := websocket.DefaultDialer.Dial(wsURLFromHTTP(srv.URL, "/api/city-relay/host/register"), nil)
	if err != nil {
		t.Fatalf("dial host: %v", err)
	}
	defer hostConn.Close()
	if err := hostConn.WriteJSON(map[string]any{
		"type":        MsgHostHello,
		"cityId":      "city-fanout",
		"token":       "tok-fanout",
		"cityName":    "Metro Plaza",
		"handle":      "carol",
		"cityLevel":   8,
		"livability":  90,
		"mode":        ModePublic,
		"maxVisitors": maxVisitors,
		"version":     1,
	}); err != nil {
		t.Fatalf("write hello: %v", err)
	}
	if w := readJSONTimeout(t, hostConn, 2*time.Second); w["type"] != MsgRelayWelcome {
		t.Fatalf("expected welcome, got %+v", w)
	}

	var snapshotReqs atomic.Int32
	var unexpectedHostMsgs atomic.Int32
	var hostWriteMu sync.Mutex
	hostDone := make(chan struct{})
	go func() {
		defer close(hostDone)
		for {
			_, raw, err := hostConn.ReadMessage()
			if err != nil {
				return
			}
			var msg map[string]any
			if err := json.Unmarshal(raw, &msg); err != nil {
				continue
			}
			switch msg["type"] {
			case MsgRelaySnapshotReq:
				snapshotReqs.Add(1)
				hostWriteMu.Lock()
				_ = hostConn.WriteJSON(map[string]any{
					"type":      MsgCitySnapshot,
					"requestId": msg["requestId"],
					"version":   1,
					"snapshot": map[string]any{
						"cityName":   "Metro Plaza",
						"handle":     "carol",
						"placements": []any{},
					},
				})
				hostWriteMu.Unlock()
			case MsgRelayVisitorCount, MsgRelayPong:
			default:
				unexpectedHostMsgs.Add(1)
			}
		}
	}()

	// Connect maxVisitors concurrent visitors and verify every single one receives city.snapshot.
	visitors := make([]*websocket.Conn, maxVisitors)
	var wg sync.WaitGroup
	errCh := make(chan error, maxVisitors)
	for i := 0; i < maxVisitors; i++ {
		wg.Add(1)
		go func(idx int) {
			defer wg.Done()
			vc, _, err := websocket.DefaultDialer.Dial(wsURLFromHTTP(srv.URL, "/api/city-relay/visit/city-fanout"), nil)
			if err != nil {
				errCh <- err
				return
			}
			visitors[idx] = vc
			_ = vc.SetReadDeadline(time.Now().Add(3 * time.Second))
			_, raw, err := vc.ReadMessage()
			if err != nil {
				errCh <- err
				return
			}
			var m map[string]any
			if err := json.Unmarshal(raw, &m); err != nil || m["type"] != MsgCitySnapshot {
				errCh <- err
			}
		}(i)
	}
	wg.Wait()
	close(errCh)
	for err := range errCh {
		if err != nil {
			t.Fatalf("visitor join/snapshot failed: %v", err)
		}
	}
	defer func() {
		for _, vc := range visitors {
			if vc != nil {
				_ = vc.Close()
			}
		}
	}()

	// Single-connection memory fan-out: host should have received far fewer snapshot requests than total visitors.
	if reqs := snapshotReqs.Load(); reqs == 0 || reqs >= int32(maxVisitors) {
		t.Fatalf("expected coalesced/cached snapshot requests in [1, %d), got %d", maxVisitors, reqs)
	}

	// (maxVisitors + 1)-th visitor must be rejected with HTTP 429 CITY_FULL.
	_, respFull, err := websocket.DefaultDialer.Dial(wsURLFromHTTP(srv.URL, "/api/city-relay/visit/city-fanout"), nil)
	if err == nil || respFull == nil || respFull.StatusCode != http.StatusTooManyRequests {
		t.Fatalf("expected 429 CITY_FULL, got err=%v resp=%v", err, respFull)
	}

	// Host pushes 1 city.delta -> ALL 8 visitors receive it in real time.
	hostWriteMu.Lock()
	err = hostConn.WriteJSON(map[string]any{
		"type":       MsgCityDelta,
		"version":    2,
		"cityLevel":  8,
		"livability": 94,
		"addedPlacements": []map[string]any{
			{"id": "bld-new-1", "x": 51, "z": 52, "w": 1, "h": 1, "modelId": "parques/praca_central", "tier": 1, "rot": 0},
		},
		"ts": time.Now().Unix(),
	})
	hostWriteMu.Unlock()
	if err != nil {
		t.Fatalf("write city.delta: %v", err)
	}
	for i, vc := range visitors {
		delta := readJSONUntilType(t, vc, MsgCityDelta, 2*time.Second)
		if delta["type"] != MsgCityDelta || int(delta["version"].(float64)) != 2 {
			t.Fatalf("visitor %d expected city.delta v2, got %+v", i, delta)
		}
	}

	// Forged write command from visitor is rejected with READ_ONLY_VISITOR and NEVER reaches host.
	if err := visitors[0].WriteJSON(map[string]any{"type": "town.buy", "modelId": "residencial/casa_simples"}); err != nil {
		t.Fatalf("write forged visitor cmd: %v", err)
	}
	errFrame := readJSONUntilType(t, visitors[0], MsgRelayError, 2*time.Second)
	if errFrame["type"] != MsgRelayError || errFrame["code"] != "READ_ONLY_VISITOR" {
		t.Fatalf("expected READ_ONLY_VISITOR error, got %+v", errFrame)
	}

	// Ephemeral visit.react fans out to visitors and enforces rate limiting.
	if err := visitors[0].WriteJSON(map[string]any{"type": MsgVisitReact, "kind": "firework", "x": 51, "z": 52}); err != nil {
		t.Fatalf("write react 1: %v", err)
	}
	for i, vc := range visitors {
		rf := readJSONUntilType(t, vc, MsgVisitReact, 2*time.Second)
		if rf["type"] != MsgVisitReact || rf["kind"] != "firework" {
			t.Fatalf("visitor %d expected visit.react firework, got %+v", i, rf)
		}
	}
	// Spam 3 more reacts immediately -> hits rate limit.
	rateLimited := false
	for attempt := 0; attempt < 4; attempt++ {
		_ = visitors[0].WriteJSON(map[string]any{"type": MsgVisitReact, "kind": "like"})
		msg := readJSONTimeout(t, visitors[0], 2*time.Second)
		if msg["type"] == MsgRelayError && msg["code"] == "RATE_LIMITED" {
			rateLimited = true
			break
		}
	}
	if !rateLimited {
		t.Fatal("expected visit.react spam to trigger RATE_LIMITED")
	}
	if unexpectedHostMsgs.Load() != 0 {
		t.Fatalf("host received %d unexpected/visitor messages", unexpectedHostMsgs.Load())
	}

	// Host disconnects -> all visitors receive relay.city_offline and close promptly.
	_ = hostConn.Close()
	<-hostDone
	for i, vc := range visitors {
		gotOffline := false
		for step := 0; step < 5; step++ {
			_ = vc.SetReadDeadline(time.Now().Add(2 * time.Second))
			_, raw, err := vc.ReadMessage()
			if err != nil {
				gotOffline = true
				break
			}
			var m map[string]any
			if json.Unmarshal(raw, &m) == nil && m["type"] == MsgRelayCityOffline {
				gotOffline = true
			}
		}
		if !gotOffline {
			t.Fatalf("visitor %d did not observe city offline / disconnect", i)
		}
	}
}

func TestRelayHostHeartbeatTimeoutAndCityIDHijackProtection(t *testing.T) {
	relay := NewRelay(Config{
		HeartbeatInterval: 50 * time.Millisecond,
		HostTimeout:       220 * time.Millisecond,
	})
	defer relay.Close()
	srv := httptest.NewServer(relay.Handler())
	defer srv.Close()

	// Legitimate host registers.
	host1, _, err := websocket.DefaultDialer.Dial(wsURLFromHTTP(srv.URL, "/api/city-relay/host/register"), nil)
	if err != nil {
		t.Fatalf("dial host1: %v", err)
	}
	defer host1.Close()
	_ = host1.WriteJSON(map[string]any{
		"type":       MsgHostHello,
		"cityId":     "city-owned",
		"token":      "secret-owner-token",
		"cityName":   "Owned City",
		"handle":     "owner",
		"cityLevel":  3,
		"livability": 70,
		"mode":       ModePublic,
		"version":    1,
	})
	_ = readJSONTimeout(t, host1, 2*time.Second)

	// Hijacker with different token must be rejected without removing owner's city.
	hijack, _, err := websocket.DefaultDialer.Dial(wsURLFromHTTP(srv.URL, "/api/city-relay/host/register"), nil)
	if err != nil {
		t.Fatalf("dial hijacker: %v", err)
	}
	defer hijack.Close()
	_ = hijack.WriteJSON(map[string]any{
		"type":       MsgHostHello,
		"cityId":     "city-owned",
		"token":      "attacker-token",
		"cityName":   "Hijacked",
		"handle":     "evil",
		"cityLevel":  99,
		"livability": 100,
		"mode":       ModePublic,
		"version":    1,
	})
	rej := readJSONTimeout(t, hijack, 2*time.Second)
	if rej["type"] != MsgRelayError || rej["code"] != "CITY_ID_IN_USE" {
		t.Fatalf("expected CITY_ID_IN_USE, got %+v", rej)
	}

	// Owner remains listed while silent -> then expires after HostTimeout.
	if cities := listPublicCitiesHTTP(t, srv.URL); len(cities) != 1 || cities[0].CityName != "Owned City" {
		t.Fatalf("owner city disrupted by hijacker: %+v", cities)
	}
	deadline := time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) {
		if len(listPublicCitiesHTTP(t, srv.URL)) == 0 {
			return
		}
		time.Sleep(30 * time.Millisecond)
	}
	t.Fatal("expected silent host to be reaped after HostTimeout")
}

func readJSONUntilType(t *testing.T, conn *websocket.Conn, wantType string, d time.Duration) map[string]any {
	t.Helper()
	deadline := time.Now().Add(d)
	for time.Now().Before(deadline) {
		msg := readJSONTimeout(t, conn, time.Until(deadline))
		if msg["type"] == wantType {
			return msg
		}
	}
	t.Fatalf("timed out waiting for ws message type %q", wantType)
	return nil
}
