package sessions

import (
	"bytes"
	"context"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/gin-gonic/gin"
	sessionbackend "github.com/ybz21/Roami/internal/session/backend"
)

type inputSessionBackend struct {
	sessionbackend.SessionBackend
	name      string
	input     string
	submitted sessionbackend.SubmitReq
	submitErr error
}

func (s *inputSessionBackend) Observe(_ context.Context, name string) (sessionbackend.SessionState, error) {
	if name != s.name {
		return sessionbackend.SessionState{}, sessionbackend.ErrSessionNotFound
	}
	return sessionbackend.SessionState{Backend: sessionbackend.BackendNative, Status: sessionbackend.StatusAlive, SessionID: name}, nil
}

func (s *inputSessionBackend) ClaimControl(_ context.Context, target sessionbackend.Target, client string) (sessionbackend.ControlLease, error) {
	return sessionbackend.ControlLease{Controller: client, ControlGen: 1}, nil
}

func (s *inputSessionBackend) ReleaseControl(context.Context, sessionbackend.Target, string, uint64) error {
	return nil
}

func (s *inputSessionBackend) WriteInput(_ context.Context, target sessionbackend.Target, _ uint64, data []byte) error {
	s.input = target.SessionID + ":" + string(data)
	return nil
}

func (s *inputSessionBackend) Submit(_ context.Context, target sessionbackend.Target, req sessionbackend.SubmitReq) (sessionbackend.SubmitReceipt, error) {
	s.input = target.SessionID + ":" + req.Payload
	s.submitted = req
	return sessionbackend.SubmitReceipt{}, s.submitErr
}

func keysSetup(t *testing.T) (*gin.Engine, *inputSessionBackend) {
	t.Helper()
	gin.SetMode(gin.TestMode)
	terminal := &inputSessionBackend{name: "2026-0101-0000-tabc"}
	h := &Handler{NativeBackend: terminal}
	r := gin.New()
	r.POST("/sessions/:name/keys", h.Keys)
	r.POST("/sessions/:name/type", h.SessionType)
	return r, terminal
}

func TestSessionTypeTargetsExactSession(t *testing.T) {
	r, terminal := keysSetup(t)
	name := terminal.name
	req := httptest.NewRequest(http.MethodPost, "/sessions/"+name+"/type", bytes.NewBufferString(`{"text":"codex resume --last"}`))
	req.Header.Set("Content-Type", "application/json")
	w := httptest.NewRecorder()
	r.ServeHTTP(w, req)
	if w.Code != http.StatusOK {
		t.Fatalf("type returned %d: %s", w.Code, w.Body.String())
	}
	want := name + ":codex resume --last"
	if terminal.input != want || terminal.submitted.SubmitEnter {
		t.Fatalf("unexpected submission: %q, %+v", terminal.input, terminal.submitted)
	}
}

func postKeys(t *testing.T, r *gin.Engine, name, body string) int {
	t.Helper()
	req := httptest.NewRequest(http.MethodPost, "/sessions/"+name+"/keys", bytes.NewBufferString(body))
	req.Header.Set("Content-Type", "application/json")
	w := httptest.NewRecorder()
	r.ServeHTTP(w, req)
	return w.Code
}

func TestKeysAllowsCtrlC(t *testing.T) {
	r, terminal := keysSetup(t)
	name := terminal.name
	if code := postKeys(t, r, name, `{"keys":["C-c"]}`); code != http.StatusOK {
		t.Fatalf("expected C-c to be allowed, got %d", code)
	}
	want := name + ":\x03"
	if got := terminal.input; got != want {
		t.Fatalf("terminal input mismatch:\ngot  %q\nwant %q", got, want)
	}
}

func TestKeysRejectsOtherControlKeys(t *testing.T) {
	r, terminal := keysSetup(t)
	name := terminal.name
	// C-c 是有意开的一个口子，不是「放开所有 C-x」：C-d 会把 shell 关掉，
	// C-z 会把 agent 丢到后台停住——两者都不是「中断」，也都没人从界面上要过。
	for _, k := range []string{"C-d", "C-z", "kill-session", "Escape;C-c"} {
		if code := postKeys(t, r, name, `{"keys":["`+k+`"]}`); code != http.StatusBadRequest {
			t.Fatalf("expected %q to be rejected, got %d", k, code)
		}
	}
	if got := terminal.input; got != "" {
		t.Fatalf("rejected keys must not reach the terminal, got %q", got)
	}
}

// Agent approval modes use Shift+Tab.
func TestKeysAllowsShiftTab(t *testing.T) {
	r, terminal := keysSetup(t)
	name := terminal.name
	if code := postKeys(t, r, name, `{"keys":["BTab"]}`); code != http.StatusOK {
		t.Fatalf("expected BTab to be allowed, got %d", code)
	}
	want := name + ":\x1b[Z"
	if got := terminal.input; got != want {
		t.Fatalf("terminal input mismatch:\ngot  %q\nwant %q", got, want)
	}
}
