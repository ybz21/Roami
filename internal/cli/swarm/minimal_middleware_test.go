package swarm

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"strings"
	"testing"
	"time"
)

func TestAutonomousMemberInboxAutoDiscoversSessionWithoutLogin(t *testing.T) {
	var sawDiscover, sawMemberInbox bool
	rt := fixtureRuntime(t, func(w http.ResponseWriter, r *http.Request) {
		switch {
		case r.Method == "POST" && r.URL.Path == "/v1/swarms/member-session":
			sawDiscover = true
			var body map[string]any
			if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
				t.Fatal(err)
			}
			if body["pane"] != "fixture-pane" {
				t.Fatalf("expected fixture-pane, got %v", body["pane"])
			}
			apiReply(w, map[string]any{
				"swarmId":      fixtureID,
				"memberId":     "member-backend",
				"memberName":   "backend",
				"taskId":       "task-backend",
				"runId":        "run-backend",
				"taskRevision": 2,
				"credential":   "fixture-credential",
			})
		case r.Method == "POST" && r.URL.Path == "/v1/swarms/"+fixtureID+"/member-inbox":
			sawMemberInbox = true
			if r.Header.Get(memberCredentialHeader) != "fixture-credential" {
				t.Fatalf("missing member credential header")
			}
			var body map[string]any
			if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
				t.Fatal(err)
			}
			if body["taskId"] != "task-backend" || body["runId"] != "run-backend" || body["taskRevision"] != float64(2) {
				t.Fatalf("unexpected member-inbox body: %v", body)
			}
			apiReply(w, map[string]any{
				"swarmId":  fixtureID,
				"memberId": "member-backend",
				"items": []map[string]any{
					{"postId": 12, "author": "human", "text": "请 @backend 核对接口", "readMs": nil, "sourceCurrent": true},
				},
			})
		default:
			t.Fatalf("unexpected request: %s %s", r.Method, r.URL.Path)
		}
	})
	t.Setenv("ROAMI_SWARM_ID", "")
	t.Setenv("ROAMI_AGENT_LAUNCH", "launch-backend")

	out := commandResult(t, rt, "inbox", "--json")
	if !sawDiscover || !sawMemberInbox {
		t.Fatalf("expected discover=%v and member-inbox=%v", sawDiscover, sawMemberInbox)
	}
	if !strings.Contains(out, "请 @backend 核对接口") {
		t.Fatalf("expected inbox item in output: %s", out)
	}
}

func TestAutonomousMemberSayPostsWithoutHumanLoginOrKeyFlag(t *testing.T) {
	var sawDiscover, sawMemberPost bool
	rt := fixtureRuntime(t, func(w http.ResponseWriter, r *http.Request) {
		switch {
		case r.Method == "POST" && r.URL.Path == "/v1/swarms/member-session":
			sawDiscover = true
			apiReply(w, map[string]any{
				"swarmId":      fixtureID,
				"memberId":     "member-backend",
				"memberName":   "backend",
				"taskId":       "task-backend",
				"runId":        "run-backend",
				"taskRevision": 3,
				"credential":   "fixture-credential",
			})
		case r.Method == "POST" && r.URL.Path == "/v1/swarms/"+fixtureID+"/member-posts":
			sawMemberPost = true
			if r.Header.Get(memberCredentialHeader) != "fixture-credential" {
				t.Fatalf("missing member credential header")
			}
			var body map[string]any
			if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
				t.Fatal(err)
			}
			if body["text"] != "接口已完成，请 @frontend 联调" {
				t.Fatalf("unexpected text: %v", body["text"])
			}
			if body["taskId"] != "task-backend" || body["runId"] != "run-backend" || body["taskRevision"] != float64(3) {
				t.Fatalf("unexpected member-posts binding: %v", body)
			}
			if key, ok := body["commandKey"].(string); !ok || strings.TrimSpace(key) == "" {
				t.Fatalf("expected auto-generated commandKey, got %v", body["commandKey"])
			}
			apiReply(w, map[string]any{"id": 99, "author": "backend"})
		default:
			t.Fatalf("unexpected request: %s %s", r.Method, r.URL.Path)
		}
	})
	t.Setenv("ROAMI_SWARM_ID", "")
	t.Setenv("ROAMI_AGENT_CALLER_ROLE", "")
	t.Setenv("ROAMI_AGENT_LAUNCH", "launch-backend")

	out := commandResult(t, rt, "say", "接口已完成，请 @frontend 联调", "--json")
	if !sawDiscover || !sawMemberPost {
		t.Fatalf("expected discover=%v and member-posts=%v", sawDiscover, sawMemberPost)
	}
	if !strings.Contains(out, `"id": 99`) && !strings.Contains(out, `"id":99`) {
		t.Fatalf("unexpected output: %s", out)
	}
}

func TestAutonomousMemberSayDirectMessageWithToFlag(t *testing.T) {
	var sawDiscover, sawMemberPost bool
	rt := fixtureRuntime(t, func(w http.ResponseWriter, r *http.Request) {
		switch {
		case r.Method == "POST" && r.URL.Path == "/v1/swarms/member-session":
			sawDiscover = true
			apiReply(w, map[string]any{
				"swarmId":      fixtureID,
				"memberId":     "member-backend",
				"memberName":   "backend",
				"taskId":       "task-backend",
				"runId":        "run-backend",
				"taskRevision": 3,
				"credential":   "fixture-credential",
			})
		case r.Method == "POST" && r.URL.Path == "/v1/swarms/"+fixtureID+"/member-posts":
			sawMemberPost = true
			var body map[string]any
			if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
				t.Fatal(err)
			}
			if body["audience"] != "member" || body["recipient"] != "frontend" {
				t.Fatalf("expected private DM payload, got %v", body)
			}
			if body["text"] != "私下同步一下字段名" {
				t.Fatalf("unexpected text: %v", body["text"])
			}
			apiReply(w, map[string]any{"id": 100, "audience": "member", "recipientName": "frontend"})
		default:
			t.Fatalf("unexpected request: %s %s", r.Method, r.URL.Path)
		}
	})
	t.Setenv("ROAMI_SWARM_ID", "")
	t.Setenv("ROAMI_AGENT_CALLER_ROLE", "")
	t.Setenv("ROAMI_AGENT_LAUNCH", "launch-backend")

	out := commandResult(t, rt, "say", "--to", "frontend", "私下同步一下字段名", "--json")
	if !sawDiscover || !sawMemberPost {
		t.Fatalf("expected discover=%v and member-posts=%v", sawDiscover, sawMemberPost)
	}
	if !strings.Contains(out, `"audience": "member"`) && !strings.Contains(out, `"audience":"member"`) {
		t.Fatalf("unexpected output: %s", out)
	}
}

func TestInboxRendersDirectMessageBadge(t *testing.T) {
	rt := fixtureRuntime(t, func(w http.ResponseWriter, r *http.Request) {
		switch {
		case r.Method == "POST" && r.URL.Path == "/v1/swarms/member-session":
			apiReply(w, map[string]any{
				"swarmId":      fixtureID,
				"memberId":     "member-frontend",
				"memberName":   "frontend",
				"taskId":       "task-frontend",
				"runId":        "run-frontend",
				"taskRevision": 1,
				"credential":   "fixture-credential",
			})
		case r.Method == "POST" && r.URL.Path == "/v1/swarms/"+fixtureID+"/member-inbox":
			apiReply(w, map[string]any{
				"swarmId":  fixtureID,
				"memberId": "member-frontend",
				"items": []map[string]any{
					{
						"id":            12,
						"postId":        100,
						"author":        "backend",
						"audience":      "member",
						"text":          "私下同步一下字段名",
						"sourceCurrent": true,
					},
				},
			})
		default:
			t.Fatalf("unexpected request: %s %s", r.Method, r.URL.Path)
		}
	})
	t.Setenv("ROAMI_SWARM_ID", "")
	t.Setenv("ROAMI_AGENT_LAUNCH", "launch-frontend")

	out := commandResult(t, rt, "inbox")
	if !strings.Contains(out, "私信 / 待处理") || !strings.Contains(out, "私下同步一下字段名") {
		t.Fatalf("expected direct message badge in inbox output: %s", out)
	}
}

func TestChatFollowRendersIncrementalSwarmMessageAndDeduplicatesDelta(t *testing.T) {
	postsCalls := 0
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	rt := fixtureRuntime(t, func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/v1/swarms/" + fixtureID + "/posts":
			postsCalls++
			if postsCalls == 1 {
				apiReply(w, map[string]any{
					"swarmId":  fixtureID,
					"hasMore":  false,
					"oldestId": 10,
					"latestId": 10,
					"posts": []map[string]any{
						{"id": 10, "author": "human", "authorKind": "human", "kind": "progress", "createdMs": 1000, "text": "initial post"},
					},
				})
				return
			}
			apiReply(w, map[string]any{
				"swarmId":  fixtureID,
				"hasMore":  false,
				"oldestId": 11,
				"latestId": 11,
				"posts": []map[string]any{
					{"id": 11, "author": "backend", "authorKind": "member", "kind": "progress", "createdMs": 2000, "text": "fast incremental push"},
				},
			})
		case "/v1/swarms/" + fixtureID:
			apiReply(w, map[string]any{
				"id":                 fixtureID,
				"name":               "Minimal IM",
				"goal":               "Fast chat",
				"mainConversationId": "conv-main",
				"mainState":          "idle",
				"revision":           2,
				"sequence":           5,
				"state":              "active",
				"autoWakePaused":     false,
				"members": []map[string]any{
					{"id": "m1", "name": "backend", "executor": "codex", "state": "idle", "chatState": "idle"},
				},
			})
		case "/v1/swarms/" + fixtureID + "/events":
			w.Header().Set("Content-Type", "text/event-stream")
			flusher, _ := w.(http.Flusher)
			// 1. Lightweight incremental swarm.message pushed immediately (seq 6)
			fmt.Fprint(w, "id: 6\nevent: swarm.message\ndata: {\"id\":6,\"kind\":\"swarm.message\",\"payload\":{\"swarmId\":\""+fixtureID+"\",\"sequence\":6,\"post\":{\"id\":11,\"author\":\"backend\",\"authorKind\":\"member\",\"kind\":\"progress\",\"createdMs\":2000,\"text\":\"fast incremental push\"}}}\n\n")
			if flusher != nil {
				flusher.Flush()
			}
			// 2. Subsequent swarm.delta with base=5 (snapshot cursor stayed aligned!)
			fmt.Fprint(w, "id: 6\nevent: swarm.delta\ndata: {\"id\":6,\"kind\":\"swarm.delta\",\"payload\":{\"base\":5,\"patch\":{\"fields\":{\"sequence\":6}}}}\n\n")
			if flusher != nil {
				flusher.Flush()
			}
			// Wait briefly so the client consumes both flushed SSE frames before cancellation.
			time.Sleep(50 * time.Millisecond)
			cancel()
		default:
			t.Fatalf("unexpected request: %s %s", r.Method, r.URL.Path)
		}
	})

	var out bytes.Buffer
	err := runCommand(ctx, rt, []string{"chat", fixtureID, "--follow", "--json"}, &out, strings.NewReader(""))
	if err != nil {
		t.Fatal(err)
	}
	lines := strings.Split(strings.TrimSpace(out.String()), "\n")
	if len(lines) != 2 {
		t.Fatalf("expected 2 deduplicated JSON post lines (initial + incremental), got %d:\n%s", len(lines), out.String())
	}
	if !strings.Contains(lines[0], "initial post") || !strings.Contains(lines[1], "fast incremental push") {
		t.Fatalf("unexpected chat output:\n%s", out.String())
	}
}

func TestSnapshotDecodesChatStateAndAutoWakePaused(t *testing.T) {
	raw := []byte(`{
		"id":"` + fixtureID + `",
		"name":"Minimal",
		"goal":"Ship",
		"mainConversationId":"c1",
		"mainState":"idle",
		"revision":1,
		"sequence":1,
		"state":"active",
		"paused":true,
		"autoWakePaused":true,
		"members":[
			{"id":"m1","name":"alpha","executor":"codex","state":"running","chatState":"working"}
		]
	}`)
	var s snapshot
	if err := json.Unmarshal(raw, &s); err != nil {
		t.Fatal(err)
	}
	if !s.AutoWakePaused || len(s.Members) != 1 || s.Members[0].ChatState != "working" {
		t.Fatalf("unexpected decoded snapshot: %+v", s)
	}
}
