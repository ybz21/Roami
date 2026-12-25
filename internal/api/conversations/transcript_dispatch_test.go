package conversations

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/gin-gonic/gin"
	"github.com/ybz21/Roami/internal/agent"
	sessionbackend "github.com/ybz21/Roami/internal/session/backend"
)

type dispatchSessions struct {
	testSessions
	states map[string]sessionbackend.SessionState
}

func (s dispatchSessions) NativeSession(_ context.Context, name string) (sessionbackend.SessionState, bool) {
	st, ok := s.states[name]
	return st, ok
}

type customTranscriptAgent struct {
	agent.BaseAgent
	gotReq *agent.TranscriptReq
}

func (a customTranscriptAgent) ReadTranscript(_ context.Context, req agent.TranscriptReq) (agent.TranscriptResp, error) {
	if a.gotReq != nil {
		*a.gotReq = req
	}
	return agent.TranscriptResp{
		Messages: []agent.TranscriptMessage{{
			ID:     "m1",
			Role:   "assistant",
			Blocks: []agent.TranscriptBlock{{Kind: "text", Text: "hello from custom"}},
		}},
		NextOffset: 42,
		File:       "custom.jsonl",
	}, nil
}

type unsupportedTranscriptAgent struct{ agent.BaseAgent }

func TestSessionTranscriptUnifiedDispatch(t *testing.T) {
	gin.SetMode(gin.TestMode)

	var captured agent.TranscriptReq
	t.Cleanup(func() {
		agent.Unregister("custom-dispatch-test")
		agent.Unregister("unsupported-dispatch-test")
	})
	agent.Register(customTranscriptAgent{
		BaseAgent: agent.NewBase("custom-dispatch-test", "Custom Test", "custom-test", agent.Capabilities{
			Interactive: true,
			Transcript:  true,
		}),
		gotReq: &captured,
	})
	agent.Register(unsupportedTranscriptAgent{
		BaseAgent: agent.NewBase("unsupported-dispatch-test", "Unsupported Test", "unsupported-test", agent.Capabilities{
			Interactive: true,
		}),
	})

	h := &Handler{
		Sessions: dispatchSessions{
			states: map[string]sessionbackend.SessionState{
				"sess-custom":      {SessionID: "sess-custom", AgentKind: "custom-dispatch-test"},
				"sess-unsupported": {SessionID: "sess-unsupported", AgentKind: "unsupported-dispatch-test"},
				"sess-codex":       {SessionID: "sess-codex", AgentKind: "codex"},
			},
		},
	}
	r := gin.New()
	r.GET("/sessions/:name/transcript", h.SessionTranscript)

	t.Run("dispatches to custom agent via session metadata", func(t *testing.T) {
		w := httptest.NewRecorder()
		r.ServeHTTP(w, httptest.NewRequest(http.MethodGet, "/sessions/sess-custom/transcript?offset=12&tail=50", nil))
		if w.Code != http.StatusOK {
			t.Fatalf("status = %d, body = %s", w.Code, w.Body.String())
		}
		if captured.Session != "sess-custom" || captured.Offset != 12 || captured.Tail != 50 {
			t.Fatalf("unexpected TranscriptReq: %+v", captured)
		}
		var body struct {
			Data struct {
				Messages   []agent.TranscriptMessage `json:"messages"`
				NextOffset int64                     `json:"nextOffset"`
				File       string                    `json:"file"`
			} `json:"data"`
		}
		if err := json.Unmarshal(w.Body.Bytes(), &body); err != nil {
			t.Fatal(err)
		}
		if body.Data.NextOffset != 42 || body.Data.File != "custom.jsonl" || len(body.Data.Messages) != 1 {
			t.Fatalf("unexpected response: %+v", body.Data)
		}
	})

	t.Run("returns empty transcript for BaseAgent ErrUnsupported", func(t *testing.T) {
		w := httptest.NewRecorder()
		r.ServeHTTP(w, httptest.NewRequest(http.MethodGet, "/sessions/sess-unsupported/transcript", nil))
		if w.Code != http.StatusOK {
			t.Fatalf("status = %d, body = %s", w.Code, w.Body.String())
		}
		var body struct {
			Data struct {
				Messages []json.RawMessage `json:"messages"`
				File     string            `json:"file"`
			} `json:"data"`
		}
		if err := json.Unmarshal(w.Body.Bytes(), &body); err != nil {
			t.Fatal(err)
		}
		if len(body.Data.Messages) != 0 || body.Data.File != "" {
			t.Fatalf("expected empty transcript, got %+v", body.Data)
		}
	})

	t.Run("explicit kind overrides session metadata and dispatches to codex", func(t *testing.T) {
		w := httptest.NewRecorder()
		r.ServeHTTP(w, httptest.NewRequest(http.MethodGet, "/sessions/sess-custom/transcript?kind=codex&file=/etc/passwd", nil))
		if w.Code != http.StatusBadRequest {
			t.Fatalf("expected codex BAD_FILE 400, got %d: %s", w.Code, w.Body.String())
		}
	})

	t.Run("falls back to claude transcript for legacy sessions without kind", func(t *testing.T) {
		w := httptest.NewRecorder()
		r.ServeHTTP(w, httptest.NewRequest(http.MethodGet, "/sessions/unknown-session/transcript?file=/etc/passwd", nil))
		if w.Code != http.StatusBadRequest {
			t.Fatalf("expected claude BAD_FILE 400 fallback, got %d: %s", w.Code, w.Body.String())
		}
	})
}
