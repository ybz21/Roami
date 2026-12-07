package cronapi

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/gin-gonic/gin"
	"github.com/ybz21/Roami/internal/cron"
)

func TestRoutesAndAuthorization(t *testing.T) {
	gin.SetMode(gin.TestMode)
	dir := t.TempDir()
	service, err := cron.Open(dir, dir, "")
	if err != nil {
		t.Fatal(err)
	}
	router := gin.New()
	router.UseRawPath = true
	api := router.Group("/api", func(c *gin.Context) {
		if c.GetHeader("Authorization") == "" {
			c.AbortWithStatus(http.StatusUnauthorized)
		}
	})
	Mount(api, service)
	request := func(method, path, body string, status int) map[string]any {
		t.Helper()
		req := httptest.NewRequest(method, "/api/cron"+path, strings.NewReader(body))
		req.Header.Set("Authorization", "fixture")
		req.Header.Set("Content-Type", "application/json")
		out := httptest.NewRecorder()
		router.ServeHTTP(out, req)
		if out.Code != status {
			t.Fatalf("%s %s: %d %s", method, path, out.Code, out.Body)
		}
		var result map[string]any
		if err := json.Unmarshal(out.Body.Bytes(), &result); err != nil {
			t.Fatal(err)
		}
		return result
	}
	data := func(method, path, body string) map[string]any {
		t.Helper()
		return request(method, path, body, 200)["data"].(map[string]any)
	}
	for _, route := range router.Routes() {
		res := httptest.NewRecorder()
		router.ServeHTTP(res, httptest.NewRequest(route.Method, strings.ReplaceAll(route.Path, ":name", "weekly"), nil))
		if res.Code != http.StatusUnauthorized {
			t.Fatalf("unprotected %s %s: %d", route.Method, route.Path, res.Code)
		}
	}
	const config = `{"name":"a/b + c","cron":"0 9 * * *","timezone":"Asia/Shanghai","action":"exec","command":"printf api"}`
	const job = "/jobs/a%2Fb%20%2B%20c"

	created := data("POST", "/jobs", config)
	if created["enabled"] != true || created["schedule"] != created["cron"] || created["nextRun"].(float64) <= 0 {
		t.Fatalf("created: %v", created)
	}
	request("POST", "/jobs", config, 409)
	request("PUT", job, `{"name":"different"}`, 400)
	edited := data("PUT", job, `{"cron":"0 10 * * *","timezone":"Asia/Shanghai","action":"exec","command":"printf edited"}`)
	if edited["cron"] != "0 10 * * *" {
		t.Fatalf("edited: %v", edited)
	}
	if list := data("GET", "/jobs", ""); list["count"] != float64(1) {
		t.Fatalf("jobs: %v", list)
	}
	status := data("GET", "/status", "")
	if status["resident"] != true || status["running"] != false || status["nextJob"] != "a/b + c" || status["enabledJobs"] != float64(1) {
		t.Fatalf("status: %v", status)
	}
	if disabled := data("POST", job+"/disable", ""); disabled["enabled"] != false {
		t.Fatalf("disable: %v", disabled)
	}
	if enabled := data("POST", job+"/enable", ""); enabled["enabled"] != true {
		t.Fatalf("enable: %v", enabled)
	}
	result := data("POST", job+"/run", "")
	if result["output"] != "edited" || result["exit"] != float64(0) || result["trigger"] != "manual" {
		t.Fatalf("run: %v", result)
	}
	if history := data("GET", job+"/runs?limit=1", ""); history["count"] != float64(1) {
		t.Fatalf("history: %v", history)
	}
	request("GET", job+"/runs?limit=0", "", 400)
	if preview := data("POST", "/preview", `{"cron":"* * * * *","timezone":"UTC","count":2}`); len(preview["next"].([]any)) != 2 {
		t.Fatalf("preview: %v", preview)
	}
	request("POST", "/preview", `{"cron":"?","count":2}`, 400)
	if tick := data("POST", "/tick", `{"names":["a/b + c"]}`); tick["count"] != float64(0) {
		t.Fatalf("future job fired: %v", tick)
	}
	request("POST", "/tick", `{"names":[]}`, 400)
	request("POST", "/tick", `{"names":["missing"]}`, 404)
	data("DELETE", job, "")
	request("GET", job+"/runs", "", 404)
}

func TestUnavailableRoutes(t *testing.T) {
	r := gin.New()
	Mount(r.Group("/api"), nil)
	res := httptest.NewRecorder()
	r.ServeHTTP(res, httptest.NewRequest("GET", "/api/cron/status", nil))
	if res.Code != http.StatusServiceUnavailable {
		t.Fatalf("%d: %s", res.Code, res.Body)
	}
}
