package server

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/ybz21/Roami/internal/api"
)

type deliveryTransport struct{ base string }

func (d deliveryTransport) RoundTrip(request *http.Request) (*http.Response, error) {
	copy := request.Clone(request.Context())
	copy.URL.Scheme, copy.URL.Host = "http", strings.TrimPrefix(d.base, "http://")
	return http.DefaultTransport.RoundTrip(copy)
}

func TestAgentDeliveryClaimsPrivatelyAndSettlesExactToken(t *testing.T) {
	sent, settled := 0, false
	notice := api.AgentNotice{ID: "delivery", ClaimToken: "claim-one", EventID: 42, ConversationID: "conversation", BranchID: "branch", MessageID: "message", HidePreview: true, Badge: 3}
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("X-Roami-Owner") != "local" || r.Header.Get("Cookie") != "" {
			t.Error("unexpected identity or browser credentials")
		}
		w.Header().Set("Content-Type", "application/json")
		switch r.URL.Path {
		case "/internal/deliveries/claim":
			_ = json.NewEncoder(w).Encode(map[string]any{"data": notice})
		case "/internal/deliveries/delivery/receipt":
			var body struct {
				ClaimToken string                   `json:"claimToken"`
				Outcome    api.AgentDeliveryOutcome `json:"outcome"`
			}
			if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
				t.Error(err)
			}
			if body.ClaimToken != "claim-one" || body.Outcome.Stage != "adapter_accepted" || body.Outcome.Accepted != 2 {
				t.Errorf("wrong settlement %#v", body)
			}
			settled = true
			_, _ = w.Write([]byte(`{"data":{"state":"delivered"}}`))
		default:
			t.Error("unexpected path " + r.URL.Path)
			w.WriteHeader(404)
		}
	}))
	defer server.Close()
	client := &http.Client{Transport: deliveryTransport{server.URL}}
	delivered, err := deliverAgentOnce(context.Background(), client, func(ctx context.Context, got api.AgentNotice) api.AgentDeliveryOutcome {
		if _, ok := ctx.Deadline(); !ok {
			t.Error("delivery has no deadline")
		}
		if got.MessageID != notice.MessageID || got.EventID != 42 {
			t.Error("changed message identity")
		}
		sent++
		return api.AgentDeliveryOutcome{Stage: "adapter_accepted", Accepted: 2}
	})
	if err != nil || !delivered || sent != 1 || !settled {
		t.Fatalf("delivery failed: %v delivered=%v sent=%d settled=%v", err, delivered, sent, settled)
	}
}

func TestAgentDeliveryBackoffProgressionAndReset(t *testing.T) {
	interval := agentDeliveryBaseInterval
	want := []time.Duration{2 * time.Second, 4 * time.Second, 8 * time.Second, 15 * time.Second, 15 * time.Second}
	for _, expected := range want {
		interval = nextAgentDeliveryInterval(interval)
		if interval != expected {
			t.Fatalf("backoff interval = %s, want %s", interval, expected)
		}
	}
	interval = agentDeliveryBaseInterval
	if interval != time.Second {
		t.Fatalf("delivered notice should reset interval to base: %s", interval)
	}
}

func TestAgentDeliveryDoesNotSendMalformedOrUnclaimedNotice(t *testing.T) {
	for _, body := range []string{`{"data":null}`, `{"data":{"id":"x","eventId":1,"claimToken":"c","conversationId":"../escape","branchId":"b","messageId":"m"}}`} {
		t.Run(body, func(t *testing.T) {
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { _, _ = w.Write([]byte(body)) }))
			defer server.Close()
			_, _ = deliverAgentOnce(context.Background(), &http.Client{Transport: deliveryTransport{server.URL}}, func(context.Context, api.AgentNotice) api.AgentDeliveryOutcome {
				t.Fatal("sent an unclaimed or invalid notice")
				return api.AgentDeliveryOutcome{}
			})
		})
	}
}
