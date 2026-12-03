package stream

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/gin-gonic/gin"
	"github.com/gorilla/websocket"
	"github.com/ybz21/Roami/internal/terminal/log"
)

func TestStatusPublishesSessionRoster(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	router := gin.New()
	router.GET("/status", Status(func(context.Context) ([]byte, error) {
		cancel()
		return []byte(`[{"name":"fixture","backend":"native"}]`), nil
	}))
	response := httptest.NewRecorder()
	router.ServeHTTP(response, httptest.NewRequest(http.MethodGet, "/status", nil).WithContext(ctx))
	const want = "event: status\ndata: {\"sessions\":[{\"name\":\"fixture\",\"backend\":\"native\"}],\"tasks\":[]}\n\n"
	if response.Code != http.StatusOK || response.Body.String() != want {
		t.Fatalf("status = %d, body = %q", response.Code, response.Body.String())
	}
}

func TestLogReadersFollowRotation(t *testing.T) {
	dir := t.TempDir()
	const id = "2026-1126-1000-000a"
	writers := &terminallog.Writers{Dir: dir}
	w, err := writers.Open(id, 16)
	if err != nil {
		t.Fatal(err)
	}
	defer w.Close()
	write := func(s string) {
		t.Helper()
		if _, err := io.WriteString(w, s); err != nil {
			t.Fatal(err)
		}
	}
	hub := New(dir)
	r := gin.New()
	r.GET("/sessions/:name/logs", hub.LogTail)
	r.GET("/logs/:name", hub.Logs)
	server := httptest.NewServer(r)
	defer server.Close()

	write("init\n")
	ws, _, err := websocket.DefaultDialer.Dial("ws"+strings.TrimPrefix(server.URL, "http")+"/logs/"+id, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer ws.Close()
	_ = ws.SetReadDeadline(time.Now().Add(3 * time.Second))
	if _, msg, err := ws.ReadMessage(); err != nil || string(msg) != "init\n" {
		t.Fatalf("first WebSocket output = %q, %v", msg, err)
	}

	write("0123456789\n")
	write("previous\n")
	write("latest\n")
	for {
		_, msg, err := ws.ReadMessage()
		if err != nil {
			t.Fatal(err)
		}
		if strings.Contains(string(msg), "latest") {
			break
		}
	}

	response, err := http.Get(server.URL + "/sessions/" + id + "/logs?lines=3")
	if err != nil {
		t.Fatal(err)
	}
	defer response.Body.Close()
	var payload struct {
		Data string `json:"data"`
	}
	if err = json.NewDecoder(response.Body).Decode(&payload); err != nil || response.StatusCode != http.StatusOK {
		t.Fatalf("HTTP tail = %s, %v", response.Status, err)
	}
	if payload.Data != "previous\nlatest\n" {
		t.Fatalf("HTTP tail = %q", payload.Data)
	}

	result, err := terminallog.Tail(filepath.Join(dir, id+".log"), 3)
	if err != nil || string(result) != payload.Data {
		t.Fatalf("file tail = %q, %v", result, err)
	}
}
