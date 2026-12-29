package api

import (
	"bytes"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/gin-gonic/gin"
	"github.com/gorilla/websocket"
)

func TestTownReverseTunnelEndToEndWithRelay(t *testing.T) {
	gin.SetMode(gin.TestMode)
	dataDir := t.TempDir()
	a := New("", dataDir)

	r := gin.New()
	apiGroup := r.Group("/api")
	stopTown := a.MountTown(apiGroup, dataDir)
	defer stopTown()
	stopRelay := a.MountTownRelay(apiGroup)
	defer stopRelay()

	srv := httptest.NewServer(r)
	defer srv.Close()

	doHTTP := func(method, path string, body any) *http.Response {
		t.Helper()
		var buf bytes.Buffer
		if body != nil {
			if err := json.NewEncoder(&buf).Encode(body); err != nil {
				t.Fatalf("encode: %v", err)
			}
		}
		req, err := http.NewRequest(method, srv.URL+path, &buf)
		if err != nil {
			t.Fatalf("new request: %v", err)
		}
		if body != nil {
			req.Header.Set("Content-Type", "application/json")
		}
		resp, err := http.DefaultClient.Do(req)
		if err != nil {
			t.Fatalf("%s %s: %v", method, path, err)
		}
		return resp
	}

	// 1. Read initial town state and find two buildable flat grass tiles in chunk_3_3.
	getState := func() (int64, map[[2]int]bool) {
		resp := doHTTP(http.MethodGet, "/api/town/state", nil)
		defer resp.Body.Close()
		var body struct {
			Data struct {
				Version int64 `json:"version"`
				Roads   []struct {
					X int `json:"x"`
					Z int `json:"z"`
				} `json:"roads"`
				Placements []struct {
					X int `json:"x"`
					Z int `json:"z"`
				} `json:"placements"`
			} `json:"data"`
		}
		if err := json.NewDecoder(resp.Body).Decode(&body); err != nil {
			t.Fatalf("decode state: %v", err)
		}
		busy := map[[2]int]bool{}
		for _, rd := range body.Data.Roads {
			busy[[2]int{rd.X, rd.Z}] = true
		}
		for _, pl := range body.Data.Placements {
			busy[[2]int{pl.X, pl.Z}] = true
		}
		return body.Data.Version, busy
	}

	getFreeTiles := func(busy map[[2]int]bool, count int) [][2]int {
		resp := doHTTP(http.MethodGet, "/api/town/chunks/3/3/terrain", nil)
		defer resp.Body.Close()
		var body struct {
			Data struct {
				Cells []struct {
					Terrain   string  `json:"terrain"`
					Elevation float64 `json:"elevation"`
				} `json:"cells"`
			} `json:"data"`
		}
		if err := json.NewDecoder(resp.Body).Decode(&body); err != nil {
			t.Fatalf("decode terrain: %v", err)
		}
		var coords [][2]int
		for lz := 0; lz < 16; lz++ {
			for lx := 0; lx < 16; lx++ {
				c := body.Data.Cells[lz*16+lx]
				x, z := 48+lx, 48+lz
				if c.Terrain == "grass" && c.Elevation == 0 && !busy[[2]int{x, z}] {
					coords = append(coords, [2]int{x, z})
					if len(coords) == count {
						return coords
					}
				}
			}
		}
		t.Fatalf("could not find %d free grass tiles", count)
		return nil
	}

	ver, busy := getState()
	tiles := getFreeTiles(busy, 2)

	// 2. Place a building with sensitive label + private bindings.
	buyResp := doHTTP(http.MethodPost, "/api/town/buy", map[string]any{
		"operationId": "e2e-buy-1",
		"version":     ver,
		"modelId":     "residencial/casa_simples",
		"x":           tiles[0][0],
		"z":           tiles[0][1],
		"label":       "SENSITIVE-SESSION-LABEL-999",
	})
	var buyBody struct {
		Data struct {
			State struct {
				Version int64 `json:"version"`
			} `json:"state"`
			Placement struct {
				ID string `json:"id"`
			} `json:"placement"`
		} `json:"data"`
	}
	if err := json.NewDecoder(buyResp.Body).Decode(&buyBody); err != nil || buyResp.StatusCode != http.StatusOK {
		t.Fatalf("seed buy status=%d err=%v", buyResp.StatusCode, err)
	}
	buyResp.Body.Close()
	ver = buyBody.Data.State.Version

	bindResp := doHTTP(http.MethodPut, "/api/town/bindings/districts/chunk_3_3", map[string]any{
		"version":   ver,
		"projectId": "proj-secret-e2e",
	})
	bindResp.Body.Close()
	ver++

	bldBindResp := doHTTP(http.MethodPut, "/api/town/bindings/buildings/"+buyBody.Data.Placement.ID, map[string]any{
		"version":    ver,
		"targetKind": "swarm",
		"targetId":   "swarm-e2e-007",
	})
	bldBindResp.Body.Close()
	ver++

	// 3. Enable public visiting pointing to our mounted relay.
	relayWS := "ws" + strings.TrimPrefix(srv.URL, "http") + "/api/city-relay/host/register"
	visResp := doHTTP(http.MethodPut, "/api/town/visiting", map[string]any{
		"version":     ver,
		"mode":        "public",
		"relayUrl":    relayWS,
		"cityName":    "E2E Harbor",
		"handle":      "bob",
		"maxVisitors": 8,
	})
	var visBody struct {
		Data struct {
			Version int64 `json:"version"`
			Config  struct {
				CityID string `json:"cityId"`
			} `json:"config"`
		} `json:"data"`
	}
	if err := json.NewDecoder(visResp.Body).Decode(&visBody); err != nil || visResp.StatusCode != http.StatusOK {
		t.Fatalf("PUT /visiting status=%d err=%v", visResp.StatusCode, err)
	}
	visResp.Body.Close()
	ver = visBody.Data.Version
	cityID := visBody.Data.Config.CityID

	// Wait until the outbound reverse WS registers the city in the public directory.
	deadline := time.Now().Add(3 * time.Second)
	listed := false
	for time.Now().Before(deadline) {
		cResp := doHTTP(http.MethodGet, "/api/city-relay/cities", nil)
		var cBody struct {
			Data struct {
				Cities []struct {
					CityID   string `json:"cityId"`
					CityName string `json:"cityName"`
				} `json:"cities"`
			} `json:"data"`
		}
		_ = json.NewDecoder(cResp.Body).Decode(&cBody)
		cResp.Body.Close()
		if len(cBody.Data.Cities) == 1 && cBody.Data.Cities[0].CityID == cityID {
			listed = true
			break
		}
		time.Sleep(25 * time.Millisecond)
	}
	if !listed {
		t.Fatal("city did not appear in /api/city-relay/cities")
	}

	// 4. Connect 4 concurrent visitors and verify each receives a strictly sanitized city.snapshot.
	visitURL := "ws" + strings.TrimPrefix(srv.URL, "http") + "/api/city-relay/visit/" + cityID
	visitors := make([]*websocket.Conn, 4)
	for i := range visitors {
		vc, _, err := websocket.DefaultDialer.Dial(visitURL, nil)
		if err != nil {
			t.Fatalf("dial visitor %d: %v", i, err)
		}
		visitors[i] = vc
		defer vc.Close()

		_ = vc.SetReadDeadline(time.Now().Add(3 * time.Second))
		_, raw, err := vc.ReadMessage()
		if err != nil {
			t.Fatalf("visitor %d read snapshot: %v", i, err)
		}
		text := string(raw)
		if !strings.Contains(text, `"type":"city.snapshot"`) || !strings.Contains(text, `"E2E Harbor"`) {
			t.Fatalf("visitor %d unexpected snapshot: %s", i, text)
		}
		for _, forbidden := range []string{"SENSITIVE-SESSION-LABEL-999", "proj-secret-e2e", "swarm-e2e-007", "settledDays", "districtBindings", "buildingBindings"} {
			if strings.Contains(text, forbidden) {
				t.Fatalf("visitor %d snapshot leaked %q: %s", i, forbidden, text)
			}
		}
	}

	// 5. Place a second building on the local host -> all visitors receive real-time city.delta.
	buy2Resp := doHTTP(http.MethodPost, "/api/town/buy", map[string]any{
		"operationId": "e2e-buy-2",
		"version":     ver,
		"modelId":     "comercial/loja_simples",
		"x":           tiles[1][0],
		"z":           tiles[1][1],
		"label":       "DO-NOT-LEAK-DELTA",
	})
	if buy2Resp.StatusCode != http.StatusOK {
		t.Fatalf("buy #2 status = %d", buy2Resp.StatusCode)
	}
	buy2Resp.Body.Close()
	ver++

	for i, vc := range visitors {
		_ = vc.SetReadDeadline(time.Now().Add(3 * time.Second))
		_, raw, err := vc.ReadMessage()
		if err != nil {
			t.Fatalf("visitor %d read delta: %v", i, err)
		}
		text := string(raw)
		if !strings.Contains(text, `"type":"city.delta"`) || !strings.Contains(text, `"comercial/loja_simples"`) {
			t.Fatalf("visitor %d unexpected delta: %s", i, text)
		}
		if strings.Contains(text, "DO-NOT-LEAK-DELTA") {
			t.Fatalf("visitor %d delta leaked private label: %s", i, text)
		}
	}

	// 6. Switch to invite mode -> vanishes from public directory, wrong code gets 403, right code succeeds.
	invResp := doHTTP(http.MethodPut, "/api/town/visiting", map[string]any{
		"version":    ver,
		"mode":       "invite",
		"inviteCode": "e2e-pass",
	})
	if invResp.StatusCode != http.StatusOK {
		t.Fatalf("PUT /visiting invite status = %d", invResp.StatusCode)
	}
	invResp.Body.Close()
	ver++

	// Wait for re-registration in invite mode (not in /cities, rejects wrong inviteCode with 403).
	deadline = time.Now().Add(3 * time.Second)
	got403 := false
	for time.Now().Before(deadline) {
		_, resp, err := websocket.DefaultDialer.Dial(visitURL+"?inviteCode=bad", nil)
		if err != nil && resp != nil && resp.StatusCode == http.StatusForbidden {
			got403 = true
			break
		}
		time.Sleep(25 * time.Millisecond)
	}
	if !got403 {
		t.Fatal("expected HTTP 403 for wrong inviteCode after switching to invite mode")
	}

	// Valid inviteCode connects and gets fresh snapshot containing both buildings.
	invVisitor, _, err := websocket.DefaultDialer.Dial(visitURL+"?inviteCode=e2e-pass", nil)
	if err != nil {
		t.Fatalf("dial invite visitor: %v", err)
	}
	defer invVisitor.Close()
	_ = invVisitor.SetReadDeadline(time.Now().Add(3 * time.Second))
	_, invSnap, err := invVisitor.ReadMessage()
	if err != nil {
		t.Fatalf("read invite snapshot: %v", err)
	}
	if !strings.Contains(string(invSnap), "comercial/loja_simples") {
		t.Fatalf("invite snapshot missing second building: %s", string(invSnap))
	}

	// 7. Turn visiting OFF -> city disappears immediately and visitor disconnects.
	offResp := doHTTP(http.MethodPut, "/api/town/visiting", map[string]any{
		"version": ver,
		"mode":    "off",
	})
	if offResp.StatusCode != http.StatusOK {
		t.Fatalf("PUT /visiting off status = %d", offResp.StatusCode)
	}
	offResp.Body.Close()

	// Visitor should receive offline notification / close promptly.
	gotOffline := false
	for step := 0; step < 3; step++ {
		_ = invVisitor.SetReadDeadline(time.Now().Add(2 * time.Second))
		_, raw, err := invVisitor.ReadMessage()
		if err != nil {
			gotOffline = true
			break
		}
		if strings.Contains(string(raw), `"relay.city_offline"`) {
			gotOffline = true
		}
	}
	if !gotOffline {
		t.Fatal("expected invite visitor to be disconnected when host turns visiting off")
	}

	// Directory is empty and visiting returns 404.
	_, respAfterOff, err := websocket.DefaultDialer.Dial(visitURL+"?inviteCode=e2e-pass", nil)
	if err == nil || respAfterOff == nil || respAfterOff.StatusCode != http.StatusNotFound {
		t.Fatalf("expected 404 after host turns off, got err=%v resp=%v", err, respAfterOff)
	}
}
