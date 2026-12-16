package env

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/ybz21/Roami/internal/runtime"
	sessionbackend "github.com/ybz21/Roami/internal/session/backend"
)

type stubPushBackend struct {
	sessionbackend.SessionBackend
	sessions []string
	writes   int
	failFor  string
}

func (s *stubPushBackend) List(context.Context) ([]sessionbackend.SessionSummary, error) {
	out := make([]sessionbackend.SessionSummary, 0, len(s.sessions))
	for _, id := range s.sessions {
		out = append(out, sessionbackend.SessionSummary{ID: id, Backend: sessionbackend.BackendNative, Status: sessionbackend.StatusAlive})
	}
	return out, nil
}

func (s *stubPushBackend) Submit(_ context.Context, target sessionbackend.Target, req sessionbackend.SubmitReq) (sessionbackend.SubmitReceipt, error) {
	s.writes++
	if target.SessionID == s.failFor {
		return sessionbackend.SubmitReceipt{}, errors.New("submit failed")
	}
	return sessionbackend.SubmitReceipt{RequestID: req.RequestID, Accepted: true}, nil
}

func TestPushPreviewAndReceipt(t *testing.T) {
	for _, scenario := range []string{"preview", "partial", "empty-env", "empty-sessions"} {
		t.Run(scenario, func(t *testing.T) {
			root := t.TempDir()
			backend := &stubPushBackend{failFor: "two"}
			if scenario != "empty-sessions" {
				backend.sessions = []string{"one", "two"}
			}
			rt := runtime.Runtime{EnvFile: filepath.Join(root, "env")}
			if scenario != "empty-env" {
				if err := os.WriteFile(rt.EnvFile, []byte("PRIVATE_VALUE=do-not-expose\n"), 0600); err != nil {
					t.Fatal(err)
				}
			}
			var output bytes.Buffer
			if err := PushJSONWithBackend(context.Background(), rt, backend, &output, scenario == "preview"); err != nil {
				t.Fatal(err)
			}
			var result pushResult
			if err := json.Unmarshal(output.Bytes(), &result); err != nil {
				t.Fatal(err)
			}
			if strings.Contains(output.String(), "do-not-expose") {
				t.Fatal("receipt leaked a value")
			}
			switch scenario {
			case "partial":
				if result.Success != 1 || result.Failed != 1 || result.Skipped != 0 {
					t.Fatalf("untruthful receipt: %+v", result)
				}
			case "empty-env":
				if result.Skipped != 2 || len(result.Keys) != 0 {
					t.Fatalf("empty variables: %+v", result)
				}
			case "empty-sessions":
				if len(result.Sessions) != 0 || result.Success != 0 {
					t.Fatalf("empty sessions: %+v", result)
				}
			case "preview":
				if len(result.Sessions) != 2 || len(result.Keys) != 1 || result.Keys[0] != "PRIVATE_VALUE" {
					t.Fatalf("preview: %+v", result)
				}
			}
			if scenario != "partial" && backend.writes != 0 {
				t.Fatal("preview or empty push mutated a session")
			}
		})
	}
}
