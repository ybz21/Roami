package swarm

import (
	"bytes"
	"context"
	"encoding/json"
	"net/http"
	"strings"
	"testing"

	"github.com/ybz21/Roami/internal/terminal/tmux"
)

func TestChatReadsPagedGroupPosts(t *testing.T) {
	const explicit = "sw-aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa"
	page := map[string]any{
		"swarmId": fixtureID, "hasMore": true, "oldestId": 41, "latestId": 42,
		"posts": []map[string]any{
			{"id": 41, "author": "human", "authorKind": "human", "kind": "progress", "replyTo": nil, "recipientMemberId": nil, "createdMs": 1765289735000, "text": "Where are we?"},
			{"id": 42, "author": "main", "authorKind": "main", "kind": "reply", "replyTo": 41, "recipientMemberId": nil, "createdMs": 1765289736000, "text": "The checks passed."},
		},
	}
	rt := fixtureRuntime(t, func(w http.ResponseWriter, r *http.Request) {
		if r.Method != "GET" {
			t.Error(r.Method)
		}
		switch r.URL.Path {
		case "/v1/swarms/" + fixtureID + "/posts":
			if r.URL.RawQuery != "after=40&limit=2" {
				t.Error(r.URL)
			}
			apiReply(w, page)
		case "/v1/swarms/" + explicit + "/posts":
			if r.URL.RawQuery != "before=43&limit=2" {
				t.Error(r.URL)
			}
			apiReply(w, page)
		case "/v1/swarms/" + fixtureID + "/inbox":
			apiReply(w, map[string]any{"items": []any{}})
		default:
			t.Errorf("unexpected request: %s", r.URL)
			http.NotFound(w, r)
		}
	})
	t.Setenv("ROAMI_SWARM_ID", fixtureID)
	t.Setenv("ROAMI_AGENT_MODE", "")
	result := commandResult(t, rt, "chat", "--after", "40", "--limit", "2", "--json")
	var envelope struct {
		Data chatPage
	}
	if err := json.Unmarshal([]byte(result), &envelope); err != nil {
		t.Fatal(err)
	}
	data := envelope.Data
	if data.SwarmID != fixtureID || !data.HasMore || data.OldestID != 41 || data.LatestID != 42 ||
		len(data.Posts) != 2 || data.Posts[1].AuthorKind != "main" || data.Posts[1].Kind != "reply" ||
		data.Posts[1].ReplyTo == nil || *data.Posts[1].ReplyTo != 41 {
		t.Fatal(result)
	}
	older := commandResult(t, rt, "chat", explicit, "--before", "43", "--limit", "2")
	for _, want := range []string{"#41 ", "#42 ", "Roami Main / reply / 回复 #41", "The checks passed.", "--before 41"} {
		if !strings.Contains(older, want) {
			t.Errorf("missing %q in %s", want, older)
		}
	}
	newer := commandResult(t, rt, "chat", "--after", "40", "--limit", "2")
	if !strings.Contains(newer, "--after 42") {
		t.Fatal(newer)
	}
	if got := commandResult(t, rt, "inbox"); !strings.Contains(got, "没有待处理消息") {
		t.Fatal(got)
	}
}

func TestChatRejectsInvalidPagingBeforeConnecting(t *testing.T) {
	for _, args := range [][]string{
		{"--after", "0"}, {"--before", "-1"}, {"--after", "invalid"}, {"--after", "9223372036854775808"},
		{"--limit", "101"}, {"--limit", "0"}, {"--after", "1", "--before", "2"}, {"--before", "1", "--follow"},
	} {
		var output bytes.Buffer
		err := runCommand(context.Background(), runtime.Runtime{}, append([]string{"chat", fixtureID}, args...), &output, strings.NewReader(""))
		if err == nil || !strings.Contains(err.Error(), "--") {
			t.Errorf("%v reached the runtime or was accepted: %v", args, err)
		}
	}
	t.Setenv("ROAMI_SWARM_ID", fixtureID+"/../foreign")
	for _, command := range []string{"chat", "inbox"} {
		var output bytes.Buffer
		err := runCommand(context.Background(), runtime.Runtime{}, []string{command}, &output, strings.NewReader(""))
		if err == nil || !strings.Contains(err.Error(), "managed swarm ID") {
			t.Errorf("%s accepted an invalid environment ID: %v", command, err)
		}
	}
}
