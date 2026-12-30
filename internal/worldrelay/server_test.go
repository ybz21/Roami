package worldrelay

import (
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/gorilla/websocket"
)

func newTestRelayServer(t *testing.T, opts ServerOptions) (*Server, *httptest.Server) {
	t.Helper()
	srv := NewServer(opts)
	ts := httptest.NewServer(srv)
	t.Cleanup(func() {
		srv.Close()
		ts.Close()
	})
	return srv, ts
}

func wsURL(ts *httptest.Server, path string) string {
	return "ws" + strings.TrimPrefix(ts.URL, "http") + path
}

func dialWS(t *testing.T, rawURL string) *websocket.Conn {
	t.Helper()
	conn, _, err := websocket.DefaultDialer.Dial(rawURL, nil)
	if err != nil {
		t.Fatalf("dial %s: %v", rawURL, err)
	}
	t.Cleanup(func() { _ = conn.Close() })
	return conn
}

func writeJSONFrame(t *testing.T, conn *websocket.Conn, v any) {
	t.Helper()
	_ = conn.SetWriteDeadline(time.Now().Add(3 * time.Second))
	if err := conn.WriteJSON(v); err != nil {
		t.Fatalf("write json: %v", err)
	}
}

func readJSONFrame(t *testing.T, conn *websocket.Conn) map[string]any {
	t.Helper()
	_ = conn.SetReadDeadline(time.Now().Add(3 * time.Second))
	_, data, err := conn.ReadMessage()
	if err != nil {
		t.Fatalf("read json frame: %v", err)
	}
	var out map[string]any
	if err := json.Unmarshal(data, &out); err != nil {
		t.Fatalf("unmarshal frame %q: %v", string(data), err)
	}
	return out
}

func readUntilType(t *testing.T, conn *websocket.Conn, wantType string) map[string]any {
	t.Helper()
	deadline := time.Now().Add(3 * time.Second)
	for {
		_ = conn.SetReadDeadline(deadline)
		_, data, err := conn.ReadMessage()
		if err != nil {
			t.Fatalf("waiting for %q: %v", wantType, err)
		}
		var out map[string]any
		if err := json.Unmarshal(data, &out); err != nil {
			t.Fatalf("unmarshal frame %q: %v", string(data), err)
		}
		if out["type"] == wantType {
			return out
		}
	}
}

func expectCloseCode(t *testing.T, conn *websocket.Conn, wantCode int) {
	t.Helper()
	deadline := time.Now().Add(3 * time.Second)
	for {
		_ = conn.SetReadDeadline(deadline)
		_, _, err := conn.ReadMessage()
		if err == nil {
			continue
		}
		var ce *websocket.CloseError
		if errors.As(err, &ce) {
			if ce.Code != wantCode {
				t.Fatalf("close code = %d (%q), want %d", ce.Code, ce.Text, wantCode)
			}
			return
		}
		t.Fatalf("expected close code %d, got error: %v", wantCode, err)
	}
}

func sampleSnapshot(cityID, cityName, handle string) json.RawMessage {
	raw, _ := json.Marshal(map[string]any{
		"cityId":            cityID,
		"cityName":          cityName,
		"handle":            handle,
		"seed":              42,
		"version":           1,
		"level":             5,
		"livability":        88,
		"unlockedDistricts": []string{"chunk_3_3", "chunk_3_4"},
		"roads":             []map[string]any{{"x": 52, "z": 52, "kind": "asphalt"}},
		"placements": []map[string]any{
			{"id": "b1", "x": 50, "z": 50, "w": 2, "h": 2, "modelId": "residencial/casa_simples", "tier": 1, "rot": 0},
			{"id": "b2", "x": 54, "z": 50, "w": 2, "h": 3, "modelId": "comercial/loja_simples", "tier": 2, "rot": 1},
		},
	})
	return raw
}

func registerHost(t *testing.T, ts *httptest.Server, hello HostHelloMsg, sendSnap bool) *websocket.Conn {
	t.Helper()
	conn := dialWS(t, wsURL(ts, "/api/city-relay/host/register"))
	writeJSONFrame(t, conn, hello)

	welcome := readJSONFrame(t, conn)
	if welcome["type"] != MsgRelayWelcome || welcome["cityId"] != hello.CityID {
		t.Fatalf("unexpected welcome frame: %#v", welcome)
	}
	snapReq := readJSONFrame(t, conn)
	if snapReq["type"] != MsgRelaySnapshotReq {
		t.Fatalf("expected relay.snapshot_req, got: %#v", snapReq)
	}
	if reqID, _ := snapReq["requestId"].(string); reqID == "" {
		t.Fatalf("expected non-empty requestId in relay.snapshot_req")
	}

	if sendSnap {
		writeJSONFrame(t, conn, map[string]any{
			"type":      MsgCitySnapshot,
			"requestId": snapReq["requestId"],
			"version":   1,
			"snapshot":  sampleSnapshot(hello.CityID, hello.CityName, hello.Handle),
		})
	}
	return conn
}

func TestHTTPHealthAndEmbeddedAssets(t *testing.T) {
	_, ts := newTestRelayServer(t, ServerOptions{
		PublicURL: "https://world.roami.test/",
	})

	// GET /healthz
	resp, err := http.Get(ts.URL + "/healthz")
	if err != nil {
		t.Fatalf("GET /healthz: %v", err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("GET /healthz status = %d, want 200", resp.StatusCode)
	}
	if got := resp.Header.Get("Access-Control-Allow-Origin"); got != "*" {
		t.Fatalf("CORS header = %q, want *", got)
	}
	var health HealthResponse
	if err := json.NewDecoder(resp.Body).Decode(&health); err != nil {
		t.Fatalf("decode healthz: %v", err)
	}
	if !health.OK || health.Service != "roami-world-server" || health.OnlineCities != 0 {
		t.Fatalf("unexpected healthz payload: %+v", health)
	}

	// GET /
	indexResp, err := http.Get(ts.URL + "/")
	if err != nil {
		t.Fatalf("GET /: %v", err)
	}
	defer indexResp.Body.Close()
	if indexResp.StatusCode != http.StatusOK {
		t.Fatalf("GET / status = %d, want 200", indexResp.StatusCode)
	}
	if ct := indexResp.Header.Get("Content-Type"); !strings.Contains(ct, "text/html") {
		t.Fatalf("GET / Content-Type = %q", ct)
	}
	indexBytes, _ := io.ReadAll(indexResp.Body)
	indexHTML := string(indexBytes)
	if strings.Contains(indexHTML, relayConfigPlaceholder) {
		t.Fatalf("index.html still contains unreplaced placeholder")
	}
	if !strings.Contains(indexHTML, "https://world.roami.test") {
		t.Fatalf("index.html missing injected publicUrl")
	}
	for _, assetRef := range []string{"/assets/style.css", "/assets/diorama.js", "/assets/plaza.js"} {
		if !strings.Contains(indexHTML, assetRef) {
			t.Fatalf("index.html missing asset reference %q", assetRef)
		}
	}

	// GET /assets/*
	assetChecks := []struct {
		path        string
		wantCT      string
		wantSnippet string
	}{
		{"/assets/style.css", "text/css", ".plaza-view"},
		{"/assets/plaza.js", "application/javascript", "/api/city-relay/cities"},
		{"/assets/diorama.js", "application/javascript", "RoamiDiorama"},
	}
	for _, tc := range assetChecks {
		r, err := http.Get(ts.URL + tc.path)
		if err != nil {
			t.Fatalf("GET %s: %v", tc.path, err)
		}
		body, _ := io.ReadAll(r.Body)
		r.Body.Close()
		if r.StatusCode != http.StatusOK {
			t.Fatalf("GET %s status = %d, want 200", tc.path, r.StatusCode)
		}
		if ct := r.Header.Get("Content-Type"); !strings.Contains(ct, tc.wantCT) {
			t.Fatalf("GET %s Content-Type = %q, want %q", tc.path, ct, tc.wantCT)
		}
		if !strings.Contains(string(body), tc.wantSnippet) {
			t.Fatalf("GET %s missing expected content %q", tc.path, tc.wantSnippet)
		}
	}

	// Unknown and traversal asset paths must 404
	for _, bad := range []string{"/assets/missing.js", "/assets/../hub.go"} {
		r, err := http.Get(ts.URL + bad)
		if err != nil {
			t.Fatalf("GET %s: %v", bad, err)
		}
		r.Body.Close()
		if r.StatusCode != http.StatusNotFound {
			t.Fatalf("GET %s status = %d, want 404", bad, r.StatusCode)
		}
	}
}

func TestHostHelloPublicListingAndNoSecretLeak(t *testing.T) {
	_, ts := newTestRelayServer(t, ServerOptions{})

	hostConn := registerHost(t, ts, HostHelloMsg{
		Type:        MsgHostHello,
		CityID:      "city-alpha",
		Token:       "top-secret-host-token-123",
		CityName:    "Bayfront Alpha",
		Handle:      "@alice",
		CityLevel:   3,
		Livability:  75,
		Mode:        ModePublic,
		InviteCode:  "SHOULD-NOT-LEAK",
		MaxVisitors: 15,
		Version:     1,
	}, true)

	// Heartbeat synchronizes snapshot processing and verifies relay.pong.
	writeJSONFrame(t, hostConn, map[string]any{"type": MsgHostHeartbeat, "version": 1})
	pong := readJSONFrame(t, hostConn)
	if pong["type"] != MsgRelayPong {
		t.Fatalf("expected relay.pong, got %#v", pong)
	}

	resp, err := http.Get(ts.URL + "/api/city-relay/cities")
	if err != nil {
		t.Fatalf("GET /api/city-relay/cities: %v", err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("status = %d, want 200", resp.StatusCode)
	}
	rawBody, _ := io.ReadAll(resp.Body)
	bodyStr := string(rawBody)

	for _, forbidden := range []string{"top-secret-host-token-123", "SHOULD-NOT-LEAK", `"token"`, `"inviteCode"`} {
		if strings.Contains(bodyStr, forbidden) {
			t.Fatalf("/cities response leaked sensitive data %q: %s", forbidden, bodyStr)
		}
	}

	var parsed CitiesResponse
	if err := json.Unmarshal(rawBody, &parsed); err != nil {
		t.Fatalf("decode cities: %v", err)
	}
	if len(parsed.Cities) != 1 {
		t.Fatalf("len(cities) = %d, want 1", len(parsed.Cities))
	}
	c := parsed.Cities[0]
	if c.CityID != "city-alpha" || c.CityName != "Bayfront Alpha" || c.Handle != "alice" ||
		c.Level != 5 || c.Livability != 88 || c.BuildingCount != 2 || c.UnlockedDistrictCount != 2 || !c.Online {
		t.Fatalf("unexpected city summary: %+v", c)
	}
}

func TestVisitorSnapshotCachedOnDemandAndLiveDeltaFanout(t *testing.T) {
	_, ts := newTestRelayServer(t, ServerOptions{})

	// Register host without sending initial snapshot so Visitor 1 tests on-demand snapshot delivery.
	hostConn := registerHost(t, ts, HostHelloMsg{
		Type:        MsgHostHello,
		CityID:      "city-live",
		Token:       "tok-live",
		CityName:    "Harbor Live",
		Handle:      "bob",
		CityLevel:   4,
		Livability:  82,
		Mode:        ModePublic,
		MaxVisitors: 10,
		Version:     1,
	}, false)

	// Visitor 1 joins before snapshot is cached.
	v1 := dialWS(t, wsURL(ts, "/api/city-relay/visit/city-live"))
	joined1 := readUntilType(t, v1, MsgRelayJoined)
	if joined1["cityId"] != "city-live" {
		t.Fatalf("unexpected relay.joined: %#v", joined1)
	}
	_ = readUntilType(t, v1, MsgVisitPresence)

	// Host should receive visitor_count=1 and an on-demand snapshot_req.
	vc := readUntilType(t, hostConn, MsgRelayVisitorCount)
	if int(vc["visitorCount"].(float64)) != 1 {
		t.Fatalf("host visitorCount = %v, want 1", vc["visitorCount"])
	}
	onDemandReq := readUntilType(t, hostConn, MsgRelaySnapshotReq)
	writeJSONFrame(t, hostConn, map[string]any{
		"type":      MsgCitySnapshot,
		"requestId": onDemandReq["requestId"],
		"version":   1,
		"snapshot":  sampleSnapshot("city-live", "Harbor Live", "bob"),
	})

	snap1 := readUntilType(t, v1, MsgCitySnapshot)
	if int(snap1["version"].(float64)) != 1 {
		t.Fatalf("v1 snapshot version = %v, want 1", snap1["version"])
	}

	// Visitor 2 joins and should immediately get the cached snapshot without another host send.
	v2 := dialWS(t, wsURL(ts, "/api/city-relay/visit/city-live"))
	_ = readUntilType(t, v2, MsgRelayJoined)
	_ = readUntilType(t, v2, MsgVisitPresence)
	snap2 := readUntilType(t, v2, MsgCitySnapshot)
	if int(snap2["version"].(float64)) != 1 {
		t.Fatalf("v2 cached snapshot version = %v, want 1", snap2["version"])
	}

	// Visitor 1 receives updated presence=2.
	p1 := readUntilType(t, v1, MsgVisitPresence)
	if int(p1["visitorCount"].(float64)) != 2 {
		t.Fatalf("v1 presence visitorCount = %v, want 2", p1["visitorCount"])
	}

	// Live city.delta fanout to both visitors.
	writeJSONFrame(t, hostConn, map[string]any{
		"type":       MsgCityDelta,
		"cityId":     "city-live",
		"version":    2,
		"op":         "place",
		"livability": 91,
		"addedPlacements": []map[string]any{
			{"id": "b3", "x": 56, "z": 52, "w": 2, "h": 2, "modelId": "parques/praca", "tier": 1, "rot": 0},
		},
		"ts": time.Now().UnixMilli(),
	})

	d1 := readUntilType(t, v1, MsgCityDelta)
	d2 := readUntilType(t, v2, MsgCityDelta)
	if int(d1["version"].(float64)) != 2 || int(d2["version"].(float64)) != 2 {
		t.Fatalf("unexpected delta versions: v1=%v v2=%v", d1["version"], d2["version"])
	}
}

func TestVisitorReactFanoutRateLimitAndHostIsolation(t *testing.T) {
	_, ts := newTestRelayServer(t, ServerOptions{
		HubConfig: HubConfig{
			ReactCooldown: 180 * time.Millisecond,
		},
	})

	hostConn := registerHost(t, ts, HostHelloMsg{
		Type:        MsgHostHello,
		CityID:      "city-react",
		Token:       "tok-react",
		CityName:    "Festive Bay",
		Handle:      "carol",
		CityLevel:   2,
		Livability:  80,
		Mode:        ModePublic,
		MaxVisitors: 10,
		Version:     1,
	}, true)

	// Drain initial heartbeat to ensure snapshot is stored.
	writeJSONFrame(t, hostConn, map[string]any{"type": MsgHostHeartbeat})
	_ = readUntilType(t, hostConn, MsgRelayPong)

	v1 := dialWS(t, wsURL(ts, "/api/city-relay/visit/city-react"))
	_ = readUntilType(t, v1, MsgCitySnapshot)
	v2 := dialWS(t, wsURL(ts, "/api/city-relay/visit/city-react"))
	_ = readUntilType(t, v2, MsgCitySnapshot)
	_ = readUntilType(t, v1, MsgVisitPresence)

	// Drain host visitor_count updates.
	for i := 0; i < 2; i++ {
		_ = readUntilType(t, hostConn, MsgRelayVisitorCount)
	}

	// First reaction fans out to both visitors.
	writeJSONFrame(t, v1, map[string]any{
		"type":   MsgVisitReact,
		"cityId": "city-react",
		"kind":   "firework",
		"ts":     time.Now().UnixMilli(),
	})
	r1 := readUntilType(t, v1, MsgVisitReact)
	r2 := readUntilType(t, v2, MsgVisitReact)
	if r1["kind"] != "firework" || r2["kind"] != "firework" {
		t.Fatalf("unexpected react frames: v1=%#v v2=%#v", r1, r2)
	}

	// Second reaction within cooldown must be dropped, and invalid kind must be dropped.
	writeJSONFrame(t, v1, map[string]any{"type": MsgVisitReact, "cityId": "city-react", "kind": "heart"})
	writeJSONFrame(t, v1, map[string]any{"type": MsgVisitReact, "cityId": "city-react", "kind": "unknown_kind"})

	// After cooldown, sparkle should be the very next react frame received (proving heart was dropped).
	time.Sleep(220 * time.Millisecond)
	writeJSONFrame(t, v1, map[string]any{"type": MsgVisitReact, "cityId": "city-react", "kind": "sparkle"})
	next1 := readUntilType(t, v1, MsgVisitReact)
	next2 := readUntilType(t, v2, MsgVisitReact)
	if next1["kind"] != "sparkle" || next2["kind"] != "sparkle" {
		t.Fatalf("rate-limited/invalid reaction leaked: v1=%#v v2=%#v", next1, next2)
	}

	// Host must NEVER receive any visit.react frame: send heartbeat and confirm next frame is relay.pong.
	writeJSONFrame(t, hostConn, map[string]any{"type": MsgHostHeartbeat})
	hostNext := readJSONFrame(t, hostConn)
	if hostNext["type"] == MsgVisitReact {
		t.Fatalf("zero-trust violation: host received visit.react: %#v", hostNext)
	}
	if hostNext["type"] != MsgRelayPong {
		t.Fatalf("expected relay.pong on host, got %#v", hostNext)
	}
}

func TestInviteOnlyCityAccess(t *testing.T) {
	_, ts := newTestRelayServer(t, ServerOptions{})

	hostConn := registerHost(t, ts, HostHelloMsg{
		Type:        MsgHostHello,
		CityID:      "city-secret",
		Token:       "tok-secret",
		CityName:    "Hidden Cove",
		Handle:      "dave",
		CityLevel:   6,
		Livability:  93,
		Mode:        ModeInvite,
		InviteCode:  "INV-2026",
		MaxVisitors: 5,
		Version:     1,
	}, true)
	writeJSONFrame(t, hostConn, map[string]any{"type": MsgHostHeartbeat})
	_ = readUntilType(t, hostConn, MsgRelayPong)

	// Hidden from public /cities listing.
	resp, err := http.Get(ts.URL + "/api/city-relay/cities")
	if err != nil {
		t.Fatalf("GET /cities: %v", err)
	}
	rawBody, _ := io.ReadAll(resp.Body)
	resp.Body.Close()
	if strings.Contains(string(rawBody), "city-secret") || strings.Contains(string(rawBody), "INV-2026") {
		t.Fatalf("invite-only city leaked into /cities: %s", string(rawBody))
	}

	// Wrong invite code in query -> visit.error + close 4003.
	badQuery := dialWS(t, wsURL(ts, "/api/city-relay/visit/city-secret?inviteCode=WRONG"))
	errFrame := readJSONFrame(t, badQuery)
	if errFrame["type"] != MsgVisitError || errFrame["code"] != "INVITE_REJECTED" {
		t.Fatalf("expected INVITE_REJECTED, got %#v", errFrame)
	}
	expectCloseCode(t, badQuery, CloseInviteRejected)

	// Wrong invite code via visit.join -> visit.error + close 4003.
	badJoin := dialWS(t, wsURL(ts, "/api/city-relay/visit/city-secret"))
	writeJSONFrame(t, badJoin, map[string]any{
		"type":       MsgVisitJoin,
		"cityId":     "city-secret",
		"inviteCode": "NOPE",
	})
	errFrame2 := readJSONFrame(t, badJoin)
	if errFrame2["type"] != MsgVisitError || errFrame2["code"] != "INVITE_REJECTED" {
		t.Fatalf("expected INVITE_REJECTED on join, got %#v", errFrame2)
	}
	expectCloseCode(t, badJoin, CloseInviteRejected)

	// Valid invite code via query -> snapshot delivered.
	okQuery := dialWS(t, wsURL(ts, "/api/city-relay/visit/city-secret?inviteCode=INV-2026"))
	snapQ := readUntilType(t, okQuery, MsgCitySnapshot)
	if int(snapQ["version"].(float64)) != 1 {
		t.Fatalf("unexpected snapshot via query invite: %#v", snapQ)
	}

	// Valid invite code via visit.join -> snapshot delivered.
	okJoin := dialWS(t, wsURL(ts, "/api/city-relay/visit/city-secret"))
	writeJSONFrame(t, okJoin, map[string]any{
		"type":       MsgVisitJoin,
		"cityId":     "city-secret",
		"inviteCode": "INV-2026",
	})
	snapJ := readUntilType(t, okJoin, MsgCitySnapshot)
	if int(snapJ["version"].(float64)) != 1 {
		t.Fatalf("unexpected snapshot via visit.join invite: %#v", snapJ)
	}
}

func TestMaxVisitorsCapacity(t *testing.T) {
	_, ts := newTestRelayServer(t, ServerOptions{})

	hostConn := registerHost(t, ts, HostHelloMsg{
		Type:        MsgHostHello,
		CityID:      "city-cap",
		Token:       "tok-cap",
		CityName:    "Small Island",
		Handle:      "erin",
		CityLevel:   2,
		Livability:  70,
		Mode:        ModePublic,
		MaxVisitors: 2,
		Version:     1,
	}, true)
	writeJSONFrame(t, hostConn, map[string]any{"type": MsgHostHeartbeat})
	_ = readUntilType(t, hostConn, MsgRelayPong)

	v1 := dialWS(t, wsURL(ts, "/api/city-relay/visit/city-cap"))
	_ = readUntilType(t, v1, MsgCitySnapshot)
	v2 := dialWS(t, wsURL(ts, "/api/city-relay/visit/city-cap"))
	_ = readUntilType(t, v2, MsgCitySnapshot)

	v3 := dialWS(t, wsURL(ts, "/api/city-relay/visit/city-cap"))
	errFrame := readJSONFrame(t, v3)
	if errFrame["type"] != MsgVisitError || errFrame["code"] != "CITY_FULL" {
		t.Fatalf("expected CITY_FULL, got %#v", errFrame)
	}
	expectCloseCode(t, v3, CloseCityFull)
}

func TestHostDisconnectNotifiesVisitorsOffline(t *testing.T) {
	_, ts := newTestRelayServer(t, ServerOptions{})

	hostConn := registerHost(t, ts, HostHelloMsg{
		Type:        MsgHostHello,
		CityID:      "city-drop",
		Token:       "tok-drop",
		CityName:    "Sunset Pier",
		Handle:      "frank",
		CityLevel:   3,
		Livability:  78,
		Mode:        ModePublic,
		MaxVisitors: 5,
		Version:     1,
	}, true)
	writeJSONFrame(t, hostConn, map[string]any{"type": MsgHostHeartbeat})
	_ = readUntilType(t, hostConn, MsgRelayPong)

	v1 := dialWS(t, wsURL(ts, "/api/city-relay/visit/city-drop"))
	_ = readUntilType(t, v1, MsgCitySnapshot)
	v2 := dialWS(t, wsURL(ts, "/api/city-relay/visit/city-drop"))
	_ = readUntilType(t, v2, MsgCitySnapshot)
	_ = readUntilType(t, v1, MsgVisitPresence)

	// Host disconnects.
	_ = hostConn.Close()

	off1 := readUntilType(t, v1, MsgHostOffline)
	if off1["cityId"] != "city-drop" {
		t.Fatalf("unexpected v1 host.offline: %#v", off1)
	}
	expectCloseCode(t, v1, CloseCityOffline)

	off2 := readUntilType(t, v2, MsgHostOffline)
	if off2["cityId"] != "city-drop" {
		t.Fatalf("unexpected v2 host.offline: %#v", off2)
	}
	expectCloseCode(t, v2, CloseCityOffline)

	// New visitor after disconnect gets host.offline + close 4004.
	vLate := dialWS(t, wsURL(ts, "/api/city-relay/visit/city-drop"))
	offLate := readJSONFrame(t, vLate)
	if offLate["type"] != MsgHostOffline {
		t.Fatalf("expected host.offline for late visitor, got %#v", offLate)
	}
	expectCloseCode(t, vLate, CloseCityOffline)
}

func TestHostReconnectSameTokenVsDifferentToken(t *testing.T) {
	_, ts := newTestRelayServer(t, ServerOptions{})

	hostA := registerHost(t, ts, HostHelloMsg{
		Type:        MsgHostHello,
		CityID:      "city-recon",
		Token:       "tok-owner",
		CityName:    "Reconn Port",
		Handle:      "grace",
		CityLevel:   4,
		Livability:  85,
		Mode:        ModePublic,
		MaxVisitors: 10,
		Version:     1,
	}, true)
	writeJSONFrame(t, hostA, map[string]any{"type": MsgHostHeartbeat})
	_ = readUntilType(t, hostA, MsgRelayPong)

	visitor := dialWS(t, wsURL(ts, "/api/city-relay/visit/city-recon"))
	_ = readUntilType(t, visitor, MsgCitySnapshot)

	// Different token must be rejected with CITY_ID_IN_USE.
	hostWrong := dialWS(t, wsURL(ts, "/api/city-relay/host/register"))
	writeJSONFrame(t, hostWrong, HostHelloMsg{
		Type:        MsgHostHello,
		CityID:      "city-recon",
		Token:       "tok-intruder",
		CityName:    "Hijack",
		Handle:      "mallory",
		Mode:        ModePublic,
		MaxVisitors: 10,
	})
	errFrame := readJSONFrame(t, hostWrong)
	if errFrame["type"] != MsgRelayError || errFrame["code"] != "CITY_ID_IN_USE" {
		t.Fatalf("expected CITY_ID_IN_USE, got %#v", errFrame)
	}
	expectCloseCode(t, hostWrong, websocket.ClosePolicyViolation)

	// Same token reconnect replaces hostA cleanly without disconnecting visitor.
	hostB := dialWS(t, wsURL(ts, "/api/city-relay/host/register"))
	writeJSONFrame(t, hostB, HostHelloMsg{
		Type:        MsgHostHello,
		CityID:      "city-recon",
		Token:       "tok-owner",
		CityName:    "Reconn Port v2",
		Handle:      "grace",
		CityLevel:   5,
		Livability:  90,
		Mode:        ModePublic,
		MaxVisitors: 10,
		Version:     2,
	})
	welcome := readJSONFrame(t, hostB)
	if welcome["type"] != MsgRelayWelcome || welcome["cityId"] != "city-recon" {
		t.Fatalf("unexpected reconnect welcome: %#v", welcome)
	}
	_ = readUntilType(t, hostB, MsgRelaySnapshotReq)
	vc := readUntilType(t, hostB, MsgRelayVisitorCount)
	if int(vc["visitorCount"].(float64)) != 1 {
		t.Fatalf("reconnected host visitorCount = %v, want 1", vc["visitorCount"])
	}

	// Old host connection is closed cleanly.
	expectCloseCode(t, hostA, websocket.CloseNormalClosure)

	// Existing visitor remains attached and receives deltas from hostB.
	writeJSONFrame(t, hostB, map[string]any{
		"type":    MsgCityDelta,
		"cityId":  "city-recon",
		"version": 3,
		"op":      "meta",
		"ts":      time.Now().UnixMilli(),
	})
	delta := readUntilType(t, visitor, MsgCityDelta)
	if int(delta["version"].(float64)) != 3 {
		t.Fatalf("visitor delta version after host reconnect = %v, want 3", delta["version"])
	}
}
