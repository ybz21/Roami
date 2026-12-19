package swarm

import (
	"bytes"
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"

	"github.com/ybz21/Roami/internal/runtime"
	"github.com/ybz21/Roami/internal/storage"
	swarmcore "github.com/ybz21/Roami/internal/swarm"
	_ "modernc.org/sqlite"
)

const testV2SwarmID = "sw-a7k9m2p4"

type recordedV2Request struct {
	Method  string
	Path    string
	Query   string
	Headers http.Header
	Body    map[string]any
}

func startV2UnixServer(t *testing.T, sockPath string, handler http.Handler) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(sockPath), 0700); err != nil {
		t.Fatal(err)
	}
	ln, err := net.Listen("unix", sockPath)
	if err != nil {
		t.Fatal(err)
	}
	srv := &http.Server{Handler: handler}
	go srv.Serve(ln)
	t.Cleanup(func() {
		_ = srv.Close()
		_ = os.Remove(sockPath)
	})
}

func v2Reply(w http.ResponseWriter, status int, data any) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(map[string]any{"data": data})
}

func v2ErrReply(w http.ResponseWriter, status int, code, msg string) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(map[string]any{
		"error": map[string]string{"code": code, "message": msg},
	})
}

func v2SnapshotFixture() V2SwarmSnapshot {
	return V2SwarmSnapshot{
		Swarm: swarmcore.SwarmEntry{
			ID:         testV2SwarmID,
			Name:       "核心研发团队",
			ProjectID:  "proj-core",
			ProjectDir: "/workspace/core",
			CreatedMS:  1765289700000,
			UpdatedMS:  1765289735000,
		},
		Members: []swarmcore.MemberView{
			{
				Member: swarmcore.Member{
					ID:             "m-main",
					Name:           "Main",
					Role:           swarmcore.RoleMain,
					Mission:        "统筹架构评审与里程碑验收",
					MissionVersion: 2,
					Executor:       "claude",
					Model:          "claude-sonnet-4-5",
					SessionID:      "sess-main",
				},
				RuntimeState: swarmcore.StateIdle,
				UnreadCount:  0,
			},
			{
				Member: swarmcore.Member{
					ID:             "m-api",
					Name:           "api",
					Role:           swarmcore.RoleMember,
					Mission:        "负责服务端接口实现与单测覆盖",
					MissionVersion: 3,
					Executor:       "codex",
					Model:          "gpt-5.3-codex",
					SessionID:      "sess-api",
				},
				RuntimeState: swarmcore.StateWorking,
				UnreadCount:  2,
			},
			{
				Member: swarmcore.Member{
					ID:             "m-old",
					Name:           "former",
					Role:           swarmcore.RoleMember,
					Mission:        "已归档岗位",
					MissionVersion: 1,
					Executor:       "mcode",
					Retired:        true,
				},
				RuntimeState: swarmcore.StateOffline,
			},
		},
		Tasks: []swarmcore.Task{
			{
				ID:               "t-1",
				Title:            "实现 v2 CLI 双通道客户端",
				Description:      "支持 Unix Socket 与 HTTP 两种连接",
				AssigneeMemberID: "m-api",
				Status:           swarmcore.TaskDoing,
				Version:          2,
				CreatedBy:        "m-main",
			},
			{
				ID:               "t-2",
				Title:            "确认发布窗口",
				AssigneeMemberID: "m-main",
				Status:           swarmcore.TaskBlocked,
				NeedHuman:        true,
				Version:          1,
				CreatedBy:        "m-api",
			},
		},
		Artifacts: []swarmcore.Artifact{
			{
				ID:         "art-1",
				TaskID:     "t-1",
				MemberID:   "m-api",
				MemberName: "api",
				Path:       "docs/v2-cli-report.md",
				Summary:    "v2 CLI 实现报告",
				Bytes:      2048,
				CreatedMS:  1765289735000,
			},
		},
		Crons: []swarmcore.CronJob{
			{
				ID:             "cr-1",
				TargetMemberID: "m-main",
				Schedule:       "0 9 * * *",
				Prompt:         "每日站会同步进度",
				Enabled:        true,
				NextRunMS:      1765328400000,
			},
		},
	}
}

func runV2TestCommand(t *testing.T, rt runtime.Runtime, args ...string) (string, error) {
	t.Helper()
	var buf bytes.Buffer
	err := runCommand(context.Background(), rt, args, &buf, strings.NewReader(""))
	return buf.String(), err
}

func TestV2ClientDualChannelHTTPAndUnixSocket(t *testing.T) {
	var last recordedV2Request
	mux := http.NewServeMux()
	mux.HandleFunc("/", func(w http.ResponseWriter, r *http.Request) {
		var body map[string]any
		_ = json.NewDecoder(r.Body).Decode(&body)
		last = recordedV2Request{
			Method:  r.Method,
			Path:    r.URL.Path,
			Query:   r.URL.RawQuery,
			Headers: r.Header.Clone(),
			Body:    body,
		}
		switch {
		case r.Method == http.MethodGet && r.URL.Path == "/api/v2/swarms":
			v2Reply(w, http.StatusOK, []V2SwarmSummary{{
				SwarmEntry:  v2SnapshotFixture().Swarm,
				MemberCount: 2,
				OnlineCount: 2,
			}})
		case r.Method == http.MethodPost && r.URL.Path == "/api/v2/swarms":
			v2Reply(w, http.StatusCreated, v2SnapshotFixture())
		case r.Method == http.MethodGet && r.URL.Path == "/api/v2/swarms/"+testV2SwarmID:
			v2Reply(w, http.StatusOK, v2SnapshotFixture())
		case r.Method == http.MethodPatch && r.URL.Path == "/api/v2/swarms/"+testV2SwarmID:
			entry := v2SnapshotFixture().Swarm
			if paused, ok := body["paused"].(bool); ok {
				entry.Paused = paused
			}
			v2Reply(w, http.StatusOK, entry)
		case r.Method == http.MethodDelete && r.URL.Path == "/api/v2/swarms/"+testV2SwarmID:
			v2Reply(w, http.StatusOK, map[string]any{"deleted": true})
		case r.Method == http.MethodGet && r.URL.Path == "/api/v2/swarms/sw-missing1":
			v2ErrReply(w, http.StatusNotFound, "SWARM_NOT_FOUND", "swarm does not exist")
		default:
			v2ErrReply(w, http.StatusNotFound, "NOT_FOUND", r.URL.Path)
		}
	})

	// 1. Mock HTTP Server mode
	httpSrv := httptest.NewServer(mux)
	t.Cleanup(httpSrv.Close)

	httpClient := NewV2HTTPClient(httpSrv.URL, httpSrv.Client()).WithIdentity(testV2SwarmID, "m-api")
	defer httpClient.Close()
	if httpClient.IsUnix() {
		t.Fatal("expected HTTP mode")
	}

	swarms, _, err := httpClient.ListSwarms(context.Background(), "proj-core", true)
	if err != nil {
		t.Fatal(err)
	}
	if len(swarms) != 1 || swarms[0].ID != testV2SwarmID || last.Query != "includeArchived=true&projectId=proj-core" {
		t.Fatalf("unexpected ListSwarms: %+v query=%q", swarms, last.Query)
	}
	if last.Headers.Get(v2HeaderSwarm) != testV2SwarmID || last.Headers.Get(v2HeaderMember) != "m-api" {
		t.Fatalf("missing identity headers: %+v", last.Headers)
	}
	if last.Headers.Get("X-Roami-Owner") != "" {
		t.Fatalf("HTTP client should not set X-Roami-Owner")
	}

	// Verify structured error parsing
	_, _, err = httpClient.GetSwarm(context.Background(), "sw-missing1")
	var apiErr *V2APIError
	if !errors.As(err, &apiErr) || apiErr.Status != http.StatusNotFound || apiErr.Code != "SWARM_NOT_FOUND" {
		t.Fatalf("expected structured V2APIError, got %v", err)
	}

	// 2. Temporary Unix Socket mode
	sockPath := filepath.Join(t.TempDir(), "swarm-v2.sock")
	startV2UnixServer(t, sockPath, mux)

	unixClient := NewV2UnixClient(sockPath).WithIdentity(testV2SwarmID, "m-main")
	defer unixClient.Close()
	if !unixClient.IsUnix() {
		t.Fatal("expected Unix mode")
	}

	snap, _, err := unixClient.GetSwarm(context.Background(), testV2SwarmID)
	if err != nil {
		t.Fatal(err)
	}
	if snap.Swarm.ID != testV2SwarmID || len(snap.Members) != 3 {
		t.Fatalf("unexpected Unix GetSwarm snapshot: %+v", snap)
	}
	if last.Headers.Get("X-Roami-Owner") != "local" {
		t.Fatalf("expected X-Roami-Owner=local on Unix socket, got %q", last.Headers.Get("X-Roami-Owner"))
	}

	paused, _, err := unixClient.PauseSwarm(context.Background(), testV2SwarmID)
	if err != nil || !paused.Paused {
		t.Fatalf("PauseSwarm failed: %+v err=%v", paused, err)
	}
	resumed, _, err := unixClient.ResumeSwarm(context.Background(), testV2SwarmID)
	if err != nil || resumed.Paused {
		t.Fatalf("ResumeSwarm failed: %+v err=%v", resumed, err)
	}
	if _, err := unixClient.DeleteSwarm(context.Background(), testV2SwarmID); err != nil {
		t.Fatalf("DeleteSwarm failed: %v", err)
	}

	// 3. Auto-discovery of default <DataDir>/run/swarm-v2.sock
	root := t.TempDir()
	defaultSock := filepath.Join(root, "run", v2DefaultSock)
	startV2UnixServer(t, defaultSock, mux)

	t.Setenv(envSwarmSock, "")
	t.Setenv(envSwarmAPI, "")
	t.Setenv(envSwarmID, "")
	t.Setenv(envMemberID, "")
	autoClient, err := ConnectV2Client(V2ClientConfig{HomeDir: root, DataDir: root})
	if err != nil {
		t.Fatal(err)
	}
	defer autoClient.Close()
	if !autoClient.IsUnix() {
		t.Fatal("expected ConnectV2Client to auto-detect default swarm-v2.sock")
	}
	if _, _, err := autoClient.GetSwarm(context.Background(), testV2SwarmID); err != nil {
		t.Fatalf("auto-discovered Unix socket request failed: %v", err)
	}
}

func TestV2SnapshotAndCollectionFlexibleUnmarshal(t *testing.T) {
	// Flat snapshot shape
	flatRaw := []byte(`{"id":"sw-a7k9m2p4","name":"Flat","projectDir":"/tmp","members":[{"id":"m1","name":"Main","role":"main","executor":"claude"}]}`)
	var snap V2SwarmSnapshot
	if err := json.Unmarshal(flatRaw, &snap); err != nil {
		t.Fatal(err)
	}
	if snap.Swarm.ID != testV2SwarmID || snap.Swarm.Name != "Flat" || len(snap.Members) != 1 {
		t.Fatalf("flat snapshot unmarshal failed: %+v", snap)
	}

	// Bare array for messages and inbox
	arrRaw := []byte(`[{"id":7,"kind":"group","authorKind":"member","authorName":"api","body":"hello"}]`)
	var msgs V2MessagesResponse
	if err := json.Unmarshal(arrRaw, &msgs); err != nil || len(msgs.Messages) != 1 || msgs.Messages[0].ID != 7 {
		t.Fatalf("array messages unmarshal failed: %+v err=%v", msgs, err)
	}
	var inbox V2InboxResponse
	if err := json.Unmarshal(arrRaw, &inbox); err != nil || len(inbox.Messages) != 1 || inbox.Messages[0].ID != 7 {
		t.Fatalf("array inbox unmarshal failed: %+v err=%v", inbox, err)
	}
}

func TestV2CommandsAllSubcommandsViaUnixSocketAndHTTP(t *testing.T) {
	for _, channel := range []string{"unix", "http"} {
		t.Run(channel, func(t *testing.T) {
			var requests []recordedV2Request
			snap := v2SnapshotFixture()

			handler := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				var body map[string]any
				_ = json.NewDecoder(r.Body).Decode(&body)
				requests = append(requests, recordedV2Request{
					Method:  r.Method,
					Path:    r.URL.Path,
					Query:   r.URL.RawQuery,
					Headers: r.Header.Clone(),
					Body:    body,
				})
				switch {
				case r.Method == http.MethodGet && r.URL.Path == "/api/v2/swarms":
					v2Reply(w, http.StatusOK, []V2SwarmSummary{{
						SwarmEntry:  snap.Swarm,
						MemberCount: 2,
						OnlineCount: 2,
					}})
				case r.Method == http.MethodPost && r.URL.Path == "/api/v2/swarms":
					created := snap
					if n, ok := body["name"].(string); ok {
						created.Swarm.Name = n
					}
					if d, ok := body["projectDir"].(string); ok {
						created.Swarm.ProjectDir = d
					}
					v2Reply(w, http.StatusCreated, created)
				case r.Method == http.MethodGet && r.URL.Path == "/api/v2/swarms/"+testV2SwarmID:
					v2Reply(w, http.StatusOK, snap)
				case r.Method == http.MethodPatch && r.URL.Path == "/api/v2/swarms/"+testV2SwarmID:
					entry := snap.Swarm
					if p, ok := body["paused"].(bool); ok {
						entry.Paused = p
					}
					v2Reply(w, http.StatusOK, entry)
				case r.Method == http.MethodGet && r.URL.Path == "/api/v2/swarms/"+testV2SwarmID+"/tasks":
					v2Reply(w, http.StatusOK, snap.Tasks)
				case r.Method == http.MethodPost && r.URL.Path == "/api/v2/swarms/"+testV2SwarmID+"/tasks":
					v2Reply(w, http.StatusCreated, swarmcore.Task{
						ID:               "t-9",
						Title:            fmt.Sprint(body["title"]),
						Description:      fmt.Sprint(body["description"]),
						AssigneeMemberID: fmt.Sprint(body["assigneeMemberId"]),
						Status:           swarmcore.TaskTodo,
						Version:          1,
					})
				case r.Method == http.MethodPatch && r.URL.Path == "/api/v2/swarms/"+testV2SwarmID+"/tasks/t-1":
					needHuman, _ := body["needHuman"].(bool)
					v2Reply(w, http.StatusOK, swarmcore.Task{
						ID:               "t-1",
						Title:            "实现 v2 CLI 双通道客户端",
						AssigneeMemberID: fmt.Sprint(body["assigneeMemberId"]),
						Status:           swarmcore.TaskStatus(fmt.Sprint(body["status"])),
						NeedHuman:        needHuman,
						Version:          3,
					})
				case r.Method == http.MethodPost && r.URL.Path == "/api/v2/swarms/"+testV2SwarmID+"/messages":
					rec, _ := body["recipientMemberId"].(string)
					kind := swarmcore.MsgGroup
					if rec != "" {
						kind = swarmcore.MsgDirect
					}
					v2Reply(w, http.StatusCreated, swarmcore.Message{
						ID:                42,
						Kind:              kind,
						AuthorKind:        swarmcore.AuthorMember,
						AuthorMemberID:    fmt.Sprint(body["authorMemberId"]),
						AuthorName:        "api",
						RecipientMemberID: rec,
						Body:              fmt.Sprint(body["body"]),
						CreatedMS:         1765289736000,
					})
				case r.Method == http.MethodGet && r.URL.Path == "/api/v2/swarms/"+testV2SwarmID+"/messages":
					v2Reply(w, http.StatusOK, V2MessagesResponse{
						Messages: []swarmcore.Message{
							{ID: 41, Kind: swarmcore.MsgGroup, AuthorKind: swarmcore.AuthorHuman, AuthorName: "human", Body: "检查一下进度", CreatedMS: 1765289735000},
							{ID: 42, Kind: swarmcore.MsgGroup, AuthorKind: swarmcore.AuthorMember, AuthorName: "api", Body: "接口和单测都绿了", CreatedMS: 1765289736000},
						},
					})
				case r.Method == http.MethodGet && r.URL.Path == "/api/v2/swarms/"+testV2SwarmID+"/members/m-api/inbox":
					v2Reply(w, http.StatusOK, V2InboxResponse{
						Messages: []swarmcore.Message{
							{ID: 43, Kind: swarmcore.MsgDirect, AuthorKind: swarmcore.AuthorMember, AuthorName: "Main", RecipientMemberID: "m-api", Body: "请优先补齐热切换单测", CreatedMS: 1765289737000},
						},
						LastReadMsgID: 43,
					})
				case r.Method == http.MethodPost && r.URL.Path == "/api/v2/swarms/"+testV2SwarmID+"/artifacts":
					v2Reply(w, http.StatusCreated, swarmcore.Artifact{
						ID:         "art-2",
						TaskID:     fmt.Sprint(body["taskId"]),
						MemberID:   fmt.Sprint(body["memberId"]),
						MemberName: "api",
						Path:       fmt.Sprint(body["path"]),
						Summary:    fmt.Sprint(body["summary"]),
						Bytes:      1024,
					})
				case r.Method == http.MethodGet && r.URL.Path == "/api/v2/swarms/"+testV2SwarmID+"/artifacts":
					v2Reply(w, http.StatusOK, snap.Artifacts)
				case r.Method == http.MethodGet && r.URL.Path == "/api/v2/swarms/"+testV2SwarmID+"/crons":
					v2Reply(w, http.StatusOK, snap.Crons)
				case r.Method == http.MethodPost && r.URL.Path == "/api/v2/swarms/"+testV2SwarmID+"/crons":
					sched, _ := body["schedule"].(string)
					delivery, _ := body["deliveryMode"].(string)
					v2Reply(w, http.StatusCreated, swarmcore.CronJob{
						ID:             "cr-9",
						TargetMemberID: fmt.Sprint(body["targetMemberId"]),
						Schedule:       sched,
						Prompt:         fmt.Sprint(body["prompt"]),
						DeliveryMode:   delivery,
						Enabled:        true,
					})
				case r.Method == http.MethodPatch && r.URL.Path == "/api/v2/swarms/"+testV2SwarmID+"/crons/cr-1":
					updated := snap.Crons[0]
					if v, ok := body["name"].(string); ok {
						updated.Name = v
					}
					if v, ok := body["targetMemberId"].(string); ok {
						updated.TargetMemberID = v
					}
					if v, ok := body["schedule"].(string); ok {
						updated.Schedule = v
					}
					if v, ok := body["timezone"].(string); ok {
						updated.Timezone = v
					}
					if v, ok := body["deliveryMode"].(string); ok {
						updated.DeliveryMode = v
					}
					if v, ok := body["prompt"].(string); ok {
						updated.Prompt = v
					}
					if v, ok := body["enabled"].(bool); ok {
						updated.Enabled = v
					}
					v2Reply(w, http.StatusOK, updated)
				case r.Method == http.MethodDelete && r.URL.Path == "/api/v2/swarms/"+testV2SwarmID+"/crons/cr-1":
					v2Reply(w, http.StatusOK, map[string]any{"deleted": true})
				case r.Method == http.MethodPost && r.URL.Path == "/api/v2/swarms/"+testV2SwarmID+"/members":
					v2Reply(w, http.StatusCreated, swarmcore.MemberView{
						Member: swarmcore.Member{
							ID:       "m-qa",
							Name:     fmt.Sprint(body["name"]),
							Role:     swarmcore.RoleMember,
							Executor: fmt.Sprint(body["executor"]),
							Model:    fmt.Sprint(body["model"]),
							Mission:  fmt.Sprint(body["mission"]),
						},
						RuntimeState: swarmcore.StateIdle,
					})
				case r.Method == http.MethodPatch && r.URL.Path == "/api/v2/swarms/"+testV2SwarmID+"/members/m-api":
					updated := snap.Members[1]
					if e, ok := body["executor"].(string); ok {
						updated.Executor = e
					}
					if m, ok := body["model"].(string); ok {
						updated.Model = m
					}
					if ms, ok := body["mission"].(string); ok {
						updated.Mission = ms
						updated.MissionVersion++
					}
					updated.RuntimeState = swarmcore.StateIdle
					v2Reply(w, http.StatusOK, updated)
				case r.Method == http.MethodPost && r.URL.Path == "/api/v2/swarms/"+testV2SwarmID+"/members/m-api/session":
					state := swarmcore.StateIdle
					if body["action"] == "stop" {
						state = swarmcore.StateOffline
					}
					updated := snap.Members[1]
					updated.RuntimeState = state
					v2Reply(w, http.StatusOK, updated)
				case r.Method == http.MethodDelete && r.URL.Path == "/api/v2/swarms/"+testV2SwarmID+"/members/m-api":
					v2Reply(w, http.StatusOK, map[string]any{"retired": true})
				default:
					t.Errorf("unexpected %s %s", r.Method, r.URL.Path)
					v2ErrReply(w, http.StatusNotFound, "NOT_FOUND", r.URL.Path)
				}
			})

			rt := runtime.Runtime{HomeDir: t.TempDir(), DataDir: t.TempDir()}
			if channel == "unix" {
				sock := filepath.Join(t.TempDir(), "swarm-v2.sock")
				startV2UnixServer(t, sock, handler)
				t.Setenv(envSwarmSock, sock)
				t.Setenv(envSwarmAPI, "")
			} else {
				srv := httptest.NewServer(handler)
				t.Cleanup(srv.Close)
				t.Setenv(envSwarmSock, "")
				t.Setenv(envSwarmAPI, srv.URL)
			}
			t.Setenv("ROAMI_AGENT_MODE", "")
			t.Setenv(envSwarmID, testV2SwarmID)
			t.Setenv(envMemberID, "m-api")

			// 1. whoami (auto env injection + human output + --json)
			out, err := runV2TestCommand(t, rt, "whoami")
			if err != nil {
				t.Fatalf("whoami failed: %v", err)
			}
			for _, want := range []string{"核心研发团队", testV2SwarmID, "api (m-api)", "codex", "gpt-5.3-codex", "负责服务端接口实现与单测覆盖", "Main (m-main)"} {
				if !strings.Contains(out, want) {
					t.Fatalf("whoami missing %q:\n%s", want, out)
				}
			}
			if strings.Contains(out, "former") {
				t.Fatalf("whoami should exclude retired teammates:\n%s", out)
			}
			jsonOut, err := runV2TestCommand(t, rt, "whoami", "--json")
			if err != nil || !strings.Contains(jsonOut, `"self"`) || !strings.Contains(jsonOut, `"teammates"`) {
				t.Fatalf("whoami --json failed: err=%v out=%s", err, jsonOut)
			}

			// 2. tasks --mine --status todo,doing
			out, err = runV2TestCommand(t, rt, "tasks", "--mine", "--status", "todo,doing")
			if err != nil || !strings.Contains(out, "t-1") || !strings.Contains(out, "实现 v2 CLI 双通道客户端") {
				t.Fatalf("tasks failed: err=%v out=%s", err, out)
			}
			last := requests[len(requests)-1]
			if last.Query != "assignee=m-api&status=todo%2Cdoing" {
				t.Fatalf("unexpected tasks query: %s", last.Query)
			}

			// 3. task add
			out, err = runV2TestCommand(t, rt, "task", "add", "补充契约测试", "--to", "@Main", "--desc", "覆盖错误码")
			if err != nil || !strings.Contains(out, "t-9") || !strings.Contains(out, "补充契约测试") {
				t.Fatalf("task add failed: err=%v out=%s", err, out)
			}
			last = requests[len(requests)-1]
			if last.Body["title"] != "补充契约测试" || last.Body["assigneeMemberId"] != "Main" || last.Body["description"] != "覆盖错误码" {
				t.Fatalf("unexpected task add payload: %#v", last.Body)
			}

			// 4. task update with --need-human
			out, err = runV2TestCommand(t, rt, "task", "update", "t-1", "--status", "blocked", "--to", "m-main", "--need-human")
			if err != nil || !strings.Contains(out, "[需人工]") || !strings.Contains(out, "v3") {
				t.Fatalf("task update failed: err=%v out=%s", err, out)
			}
			last = requests[len(requests)-1]
			if last.Body["status"] != "blocked" || last.Body["assigneeMemberId"] != "m-main" || last.Body["needHuman"] != true {
				t.Fatalf("unexpected task update payload: %#v", last.Body)
			}

			// 5. say (group & direct message)
			out, err = runV2TestCommand(t, rt, "say", "接口开发完成 @Main")
			if err != nil || !strings.Contains(out, "已发送群聊 #42") {
				t.Fatalf("say group failed: err=%v out=%s", err, out)
			}
			last = requests[len(requests)-1]
			if last.Body["authorMemberId"] != "m-api" || last.Body["recipientMemberId"] != nil {
				t.Fatalf("unexpected say group payload: %#v", last.Body)
			}

			out, err = runV2TestCommand(t, rt, "say", "--to", "@Main", "一对一私信同步")
			if err != nil || !strings.Contains(out, "已发送私信 #42 → Main") {
				t.Fatalf("say direct failed: err=%v out=%s", err, out)
			}
			last = requests[len(requests)-1]
			if last.Body["recipientMemberId"] != "Main" || last.Body["body"] != "一对一私信同步" {
				t.Fatalf("unexpected say direct payload: %#v", last.Body)
			}

			// 6. inbox --unread (and --no-mark-read)
			out, err = runV2TestCommand(t, rt, "inbox", "--unread")
			if err != nil || !strings.Contains(out, "请优先补齐热切换单测") {
				t.Fatalf("inbox failed: err=%v out=%s", err, out)
			}
			last = requests[len(requests)-1]
			if last.Query != "markRead=true&unreadOnly=true" {
				t.Fatalf("unexpected inbox query: %s", last.Query)
			}
			_, err = runV2TestCommand(t, rt, "inbox", "--no-mark-read", "--json")
			if err != nil {
				t.Fatalf("inbox --no-mark-read failed: %v", err)
			}
			last = requests[len(requests)-1]
			if last.Query != "markRead=false&unreadOnly=false" {
				t.Fatalf("unexpected inbox preview query: %s", last.Query)
			}

			// 7. chat --limit 10
			out, err = runV2TestCommand(t, rt, "chat", "--limit", "10")
			if err != nil || !strings.Contains(out, "接口和单测都绿了") {
				t.Fatalf("chat failed: err=%v out=%s", err, out)
			}
			last = requests[len(requests)-1]
			if last.Query != "limit=10" {
				t.Fatalf("unexpected chat query: %s", last.Query)
			}

			// 8. members (default hides retired, --all shows retired)
			out, err = runV2TestCommand(t, rt, "members")
			if err != nil || !strings.Contains(out, "m-api") || strings.Contains(out, "m-old") {
				t.Fatalf("members failed: err=%v out=%s", err, out)
			}
			out, err = runV2TestCommand(t, rt, "members", "--all")
			if err != nil || !strings.Contains(out, "m-old") {
				t.Fatalf("members --all failed: err=%v out=%s", err, out)
			}

			// 9. submit & artifacts
			out, err = runV2TestCommand(t, rt, "submit", "--file", "docs/report.md", "--summary", "交付验证报告", "--task", "t-1")
			if err != nil || !strings.Contains(out, "art-2") || !strings.Contains(out, "docs/report.md") {
				t.Fatalf("submit failed: err=%v out=%s", err, out)
			}
			last = requests[len(requests)-1]
			if last.Body["path"] != "docs/report.md" || last.Body["summary"] != "交付验证报告" || last.Body["taskId"] != "t-1" || last.Body["memberId"] != "m-api" {
				t.Fatalf("unexpected submit payload: %#v", last.Body)
			}
			out, err = runV2TestCommand(t, rt, "artifacts", "--task", "t-1", "--limit", "5")
			if err != nil || !strings.Contains(out, "art-1") {
				t.Fatalf("artifacts failed: err=%v out=%s", err, out)
			}
			last = requests[len(requests)-1]
			if last.Query != "limit=5&taskId=t-1" {
				t.Fatalf("unexpected artifacts query: %s", last.Query)
			}

			// 10. cron add / after / update / ls / rm
			out, err = runV2TestCommand(t, rt, "cron", "add", "0 9 * * *", "--to", "Main", "每日开班巡检", "--tz", "Asia/Shanghai", "--delivery", "group")
			if err != nil || !strings.Contains(out, "cr-9") {
				t.Fatalf("cron add failed: err=%v out=%s", err, out)
			}
			last = requests[len(requests)-1]
			if last.Body["schedule"] != "0 9 * * *" || last.Body["targetMemberId"] != "Main" || last.Body["timezone"] != "Asia/Shanghai" || last.Body["prompt"] != "每日开班巡检" || last.Body["deliveryMode"] != "group" {
				t.Fatalf("unexpected cron add payload: %#v", last.Body)
			}

			out, err = runV2TestCommand(t, rt, "cron", "after", "30m", "回头复查测试结果")
			if err != nil || !strings.Contains(out, "+1800s") {
				t.Fatalf("cron after failed: err=%v out=%s", err, out)
			}
			last = requests[len(requests)-1]
			if last.Body["afterSeconds"] != float64(1800) || last.Body["targetMemberId"] != "m-api" {
				t.Fatalf("unexpected cron after payload: %#v", last.Body)
			}

			out, err = runV2TestCommand(t, rt, "cron", "update", "cr-1",
				"--name", "每日复盘",
				"--member", "Main",
				"--expr", "0 18 * * 1-5",
				"--tz", "Asia/Shanghai",
				"--delivery", "direct",
				"--prompt", "汇总今日进展",
				"--disable")
			if err != nil || !strings.Contains(out, "已更新定时任务 cr-1") || !strings.Contains(out, "disabled") {
				t.Fatalf("cron update failed: err=%v out=%s", err, out)
			}
			last = requests[len(requests)-1]
			if last.Method != http.MethodPatch || last.Path != "/api/v2/swarms/"+testV2SwarmID+"/crons/cr-1" {
				t.Fatalf("unexpected cron update route: %s %s", last.Method, last.Path)
			}
			if last.Body["name"] != "每日复盘" || last.Body["targetMemberId"] != "m-main" || last.Body["schedule"] != "0 18 * * 1-5" || last.Body["timezone"] != "Asia/Shanghai" || last.Body["deliveryMode"] != "direct" || last.Body["prompt"] != "汇总今日进展" || last.Body["enabled"] != false {
				t.Fatalf("unexpected cron update payload: %#v", last.Body)
			}

			out, err = runV2TestCommand(t, rt, "cron", "update", "cr-1", "--member", "m-api", "--enable", "--json")
			if err != nil || !strings.Contains(out, `"id":"cr-1"`) {
				t.Fatalf("cron update json failed: err=%v out=%s", err, out)
			}
			last = requests[len(requests)-1]
			if last.Body["targetMemberId"] != "m-api" || last.Body["enabled"] != true {
				t.Fatalf("unexpected cron update enable payload: %#v", last.Body)
			}

			if _, err = runV2TestCommand(t, rt, "cron", "update", "cr-1", "--member", "no-such-member"); err == nil || !strings.Contains(err.Error(), "not found") {
				t.Fatalf("expected unknown member error, got %v", err)
			}

			out, err = runV2TestCommand(t, rt, "cron", "ls")
			if err != nil || !strings.Contains(out, "cr-1") || !strings.Contains(out, "每日站会同步进度") {
				t.Fatalf("cron ls failed: err=%v out=%s", err, out)
			}
			out, err = runV2TestCommand(t, rt, "cron", "rm", "cr-1")
			if err != nil || !strings.Contains(out, "已删除定时任务 cr-1") {
				t.Fatalf("cron rm failed: err=%v out=%s", err, out)
			}

			// 11. member add / mission / switch (hot framework+model switch) / start / restart / stop / remove
			out, err = runV2TestCommand(t, rt, "member", "add", "qa", "--executor", "claude", "--model", "claude-sonnet-4-5", "--mission", "端到端质量保障", "--start")
			if err != nil || !strings.Contains(out, "m-qa") {
				t.Fatalf("member add failed: err=%v out=%s", err, out)
			}
			last = requests[len(requests)-1]
			if last.Body["name"] != "qa" || last.Body["executor"] != "claude" || last.Body["startNow"] != true {
				t.Fatalf("unexpected member add payload: %#v", last.Body)
			}

			out, err = runV2TestCommand(t, rt, "member", "mission", "m-api", "负责核心后端稳定性与性能")
			if err != nil || !strings.Contains(out, "v4") {
				t.Fatalf("member mission failed: err=%v out=%s", err, out)
			}
			last = requests[len(requests)-1]
			if last.Body["mission"] != "负责核心后端稳定性与性能" {
				t.Fatalf("unexpected member mission payload: %#v", last.Body)
			}

			out, err = runV2TestCommand(t, rt, "member", "switch", "m-api", "--executor", "codex", "--model", "gpt-5.3-codex")
			if err != nil || !strings.Contains(out, "codex/gpt-5.3-codex") {
				t.Fatalf("member switch failed: err=%v out=%s", err, out)
			}
			last = requests[len(requests)-1]
			if last.Method != http.MethodPatch || last.Body["executor"] != "codex" || last.Body["model"] != "gpt-5.3-codex" || last.Body["restart"] != true {
				t.Fatalf("unexpected member switch payload: %#v", last.Body)
			}

			// switch with --no-restart & roami -> native alias
			_, err = runV2TestCommand(t, rt, "member", "switch", "m-api", "--executor", "roami", "--no-restart", "--json")
			if err != nil {
				t.Fatalf("member switch --no-restart failed: %v", err)
			}
			last = requests[len(requests)-1]
			if last.Body["executor"] != "native" || last.Body["restart"] != false {
				t.Fatalf("unexpected member switch --no-restart payload: %#v", last.Body)
			}

			for _, act := range []string{"start", "restart", "stop"} {
				out, err = runV2TestCommand(t, rt, "member", act, "m-api")
				if err != nil || !strings.Contains(out, act) {
					t.Fatalf("member %s failed: err=%v out=%s", act, err, out)
				}
				last = requests[len(requests)-1]
				if last.Method != http.MethodPost || last.Body["action"] != act {
					t.Fatalf("unexpected member %s payload: %#v", act, last.Body)
				}
			}

			out, err = runV2TestCommand(t, rt, "member", "remove", "m-api")
			if err != nil || !strings.Contains(out, "已移除成员 m-api") {
				t.Fatalf("member remove failed: err=%v out=%s", err, out)
			}

			// 12. status / pause / resume
			out, err = runV2TestCommand(t, rt, "status")
			if err != nil || !strings.Contains(out, "核心研发团队") || !strings.Contains(out, "成员 3 | 任务 2 | 产物 1 | 定时 1") {
				t.Fatalf("status failed: err=%v out=%s", err, out)
			}
			out, err = runV2TestCommand(t, rt, "pause")
			if err != nil || !strings.Contains(out, "已暂停团队") {
				t.Fatalf("pause failed: err=%v out=%s", err, out)
			}
			out, err = runV2TestCommand(t, rt, "resume")
			if err != nil || !strings.Contains(out, "已恢复团队") {
				t.Fatalf("resume failed: err=%v out=%s", err, out)
			}

			// 13. External human mode: new & ls (clear ROAMI_MEMBER_ID)
			t.Setenv(envSwarmID, "")
			t.Setenv(envMemberID, "")
			out, err = runV2TestCommand(t, rt, "v2", "new", "新项目组", "--dir", "/tmp/demo-proj", "--project", "proj-demo")
			if err != nil || !strings.Contains(out, "新项目组") || !strings.Contains(out, testV2SwarmID) {
				t.Fatalf("new failed: err=%v out=%s", err, out)
			}
			last = requests[len(requests)-1]
			if last.Body["name"] != "新项目组" || last.Body["projectId"] != "proj-demo" || last.Body["projectDir"] != "/tmp/demo-proj" {
				t.Fatalf("unexpected new payload: %#v", last.Body)
			}

			out, err = runV2TestCommand(t, rt, "ls")
			if err != nil || !strings.Contains(out, testV2SwarmID) || !strings.Contains(out, "2/2") {
				t.Fatalf("external human ls failed: err=%v out=%s", err, out)
			}
			jsonOut, err = runV2TestCommand(t, rt, "v2", "ls", "--json")
			if err != nil || !strings.Contains(jsonOut, testV2SwarmID) {
				t.Fatalf("v2 ls --json failed: err=%v out=%s", err, jsonOut)
			}
		})
	}
}

func TestV2MemberModeBlocksListAndCrossSwarmAccess(t *testing.T) {
	called := false
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		called = true
		v2Reply(w, http.StatusOK, []any{})
	}))
	t.Cleanup(srv.Close)

	rt := runtime.Runtime{HomeDir: t.TempDir(), DataDir: t.TempDir()}
	t.Setenv(envSwarmAPI, srv.URL)
	t.Setenv(envSwarmSock, "")
	t.Setenv(envSwarmID, testV2SwarmID)
	t.Setenv(envMemberID, "m-api")

	for _, args := range [][]string{
		{"ls"},
		{"ls", "--json"},
		{"v2", "ls"},
		{"list"},
		{"new", "other-team"},
		{"status", "--swarm", "sw-other999"},
		{"tasks", "sw-other999"},
		{"migrate-legacy", "sw-63020cb635af47eeb76d1025a865aa56"},
	} {
		_, err := runV2TestCommand(t, rt, args...)
		if err == nil || !strings.Contains(err.Error(), "SWARM_SCOPE_MISMATCH") {
			t.Fatalf("expected SWARM_SCOPE_MISMATCH for %v, got %v", args, err)
		}
	}
	if called {
		t.Fatal("member-mode blocked commands must never contact the API server")
	}
}

func TestV2AutoRoutingWithShortSwarmIDAndExplicitPrefix(t *testing.T) {
	var (
		hitMu    sync.Mutex
		hitPaths []string
	)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		hitMu.Lock()
		hitPaths = append(hitPaths, r.URL.Path)
		hitMu.Unlock()
		v2Reply(w, http.StatusOK, v2SnapshotFixture())
	}))
	t.Cleanup(srv.Close)

	rt := runtime.Runtime{HomeDir: t.TempDir(), DataDir: t.TempDir()}
	t.Setenv(envSwarmSock, "")
	t.Setenv(envSwarmAPI, "")
	t.Setenv(envSwarmID, "")
	t.Setenv(envMemberID, "")
	t.Setenv("ROAMI_SERVER", srv.URL)

	// 8-char short ID automatically routes to v2 even without `v2` prefix or ROAMI_SWARM_SOCK.
	out, err := runV2TestCommand(t, rt, "status", testV2SwarmID)
	if err != nil {
		t.Fatalf("short-ID auto-routing failed: %v", err)
	}
	hitMu.Lock()
	gotPaths := append([]string(nil), hitPaths...)
	hitMu.Unlock()
	if !strings.Contains(out, testV2SwarmID) || len(gotPaths) != 1 || gotPaths[0] != "/api/v2/swarms/"+testV2SwarmID {
		t.Fatalf("expected /api/v2/swarms/%s, got paths=%v out=%s", testV2SwarmID, gotPaths, out)
	}

	// Explicit `v2` prefix routes to v2 as well.
	out, err = runV2TestCommand(t, rt, "v2", "status", "--swarm", testV2SwarmID, "--json")
	if err != nil || !strings.Contains(out, testV2SwarmID) {
		t.Fatalf("explicit v2 prefix failed: err=%v out=%s", err, out)
	}
}

func TestV2DefaultRoutingWithMigrated32HexIDAndLiveSocket(t *testing.T) {
	const (
		migratedID   = "sw-63020cb635af47eeb76d1025a865aa56"
		unmigratedID = "sw-aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa"
	)

	snap := v2SnapshotFixture()
	snap.Swarm.ID = migratedID
	snap.Swarm.Name = "Roami 宣传"

	var (
		hitMu    sync.Mutex
		hitPaths []string
	)
	mux := http.NewServeMux()
	mux.HandleFunc("/", func(w http.ResponseWriter, r *http.Request) {
		hitMu.Lock()
		hitPaths = append(hitPaths, r.Method+" "+r.URL.Path)
		hitMu.Unlock()
		switch {
		case r.Method == http.MethodGet && r.URL.Path == "/api/v2/swarms/"+migratedID:
			v2Reply(w, http.StatusOK, snap)
		case r.Method == http.MethodGet && r.URL.Path == "/api/v2/swarms/"+migratedID+"/messages":
			v2Reply(w, http.StatusOK, V2MessagesResponse{
				Messages: []swarmcore.Message{{ID: 708, Kind: swarmcore.MsgGroup, AuthorName: "Worker", Body: "@Main 已更新"}},
			})
		case r.Method == http.MethodPost && r.URL.Path == "/api/v2/swarms/"+migratedID+"/messages":
			var body map[string]any
			_ = json.NewDecoder(r.Body).Decode(&body)
			v2Reply(w, http.StatusCreated, swarmcore.Message{
				ID:         710,
				Kind:       swarmcore.MsgGroup,
				AuthorName: "Main",
				Body:       fmt.Sprint(body["body"]),
			})
		default:
			v2ErrReply(w, http.StatusNotFound, "NOT_FOUND", r.URL.Path)
		}
	})

	root := t.TempDir()
	sockPath := filepath.Join(root, "run", v2DefaultSock)
	startV2UnixServer(t, sockPath, mux)
	rt := runtime.Runtime{HomeDir: root, DataDir: root}

	// Materialize local v2 swarm.db ONLY for migratedID; unmigratedID intentionally has no local swarm.db.
	migratedDB := filepath.Join(root, "swarms", migratedID, "swarm.db")
	if err := os.MkdirAll(filepath.Dir(migratedDB), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(migratedDB, []byte("sqlite"), 0o600); err != nil {
		t.Fatal(err)
	}

	// 1. Inside a Swarm v2 member terminal (ROAMI_SWARM_ID=32-hex + ROAMI_MEMBER_ID + live swarm-v2.sock, no ROAMI_SWARM_SOCK).
	t.Setenv(envSwarmSock, "")
	t.Setenv(envSwarmAPI, "")
	t.Setenv(envSwarmID, migratedID)
	t.Setenv(envMemberID, "m-main")

	for _, tc := range []struct {
		args []string
		want string
	}{
		{[]string{"status"}, migratedID},
		{[]string{"members"}, "Main"},
		{[]string{"chat"}, "#708"},
		{[]string{"say", "收到，开始验收"}, "#710"},
	} {
		out, err := runV2TestCommand(t, rt, tc.args...)
		if err != nil || !strings.Contains(out, tc.want) {
			t.Fatalf("member terminal %v failed: err=%v out=%s", tc.args, err, out)
		}
	}

	// 2. Only ROAMI_SWARM_ID=32-hex set (without ROAMI_MEMBER_ID or ROAMI_SWARM_SOCK) + live swarm-v2.sock.
	t.Setenv(envMemberID, "")
	for _, tc := range []struct {
		args []string
		want string
	}{
		{[]string{"status"}, migratedID},
		{[]string{"members"}, "Main"},
		{[]string{"chat"}, "#708"},
	} {
		out, err := runV2TestCommand(t, rt, tc.args...)
		if err != nil || !strings.Contains(out, tc.want) {
			t.Fatalf("ROAMI_SWARM_ID-only %v failed: err=%v out=%s", tc.args, err, out)
		}
	}

	// 3. External shell with live swarm-v2.sock passing the 32-hex migrated swarm ID positionally (no env vars).
	t.Setenv(envSwarmID, "")
	for _, tc := range []struct {
		args []string
		want string
	}{
		{[]string{"status", migratedID}, migratedID},
		{[]string{"members", migratedID}, "Main"},
		{[]string{"chat", migratedID}, "#708"},
		{[]string{"say", migratedID, "外部同步消息"}, "#710"},
	} {
		out, err := runV2TestCommand(t, rt, tc.args...)
		if err != nil || !strings.Contains(out, tc.want) {
			t.Fatalf("external positional %v failed: err=%v out=%s", tc.args, err, out)
		}
	}

	// 3b. Coexistence: an unmigrated legacy 32-hex ID (no local swarm.db) stays on v1
	// even while swarm-v2.sock is live, unless explicit v2 flags/prefix are passed.
	for _, legacyArgs := range [][]string{
		{"status", unmigratedID},
		{"members", unmigratedID},
		{"member", "ls", unmigratedID},
		{"chat", unmigratedID},
		{"say", unmigratedID, "legacy message"},
	} {
		if shouldRouteV2(rt, legacyArgs) {
			t.Fatalf("unmigrated legacy 32-hex ID %v must stay on v1 even with live swarm-v2.sock", legacyArgs)
		}
	}
	t.Setenv(envSwarmID, unmigratedID)
	t.Setenv(envMemberID, "")
	for _, legacyEnvArgs := range [][]string{
		{"chat"},
		{"inbox"},
		{"say", "legacy env message"},
	} {
		if shouldRouteV2(rt, legacyEnvArgs) {
			t.Fatalf("unmigrated ROAMI_SWARM_ID %v must stay on v1 even with live swarm-v2.sock", legacyEnvArgs)
		}
	}
	t.Setenv(envSwarmID, "")
	for _, explicitV2Args := range [][]string{
		{"status", "--swarm", unmigratedID},
		{"v2", "status", unmigratedID},
	} {
		if !shouldRouteV2(rt, explicitV2Args) {
			t.Fatalf("explicit v2 invocation %v must route to v2", explicitV2Args)
		}
	}

	// 4. Legacy v1-only flags and v1-only member subcommands stay on v1 even with a live swarm-v2.sock.
	for _, v1Args := range [][]string{
		{"status", migratedID, "--follow"},
		{"chat", migratedID, "--follow"},
		{"say", migratedID, "legacy", "--key", "k1"},
		{"member", "register", migratedID, "api"},
		{"member", "inspect", migratedID, "m1"},
	} {
		if shouldRouteV2(rt, v1Args) {
			t.Fatalf("expected v1 routing for %v", v1Args)
		}
	}

	// 5. A stale/dead swarm-v2.sock file must not hijack routing when no server is listening.
	staleRoot := t.TempDir()
	staleSock := filepath.Join(staleRoot, "run", v2DefaultSock)
	if err := os.MkdirAll(filepath.Dir(staleSock), 0o700); err != nil {
		t.Fatal(err)
	}
	ln, err := net.Listen("unix", staleSock)
	if err != nil {
		t.Fatal(err)
	}
	if uln, ok := ln.(*net.UnixListener); ok {
		uln.SetUnlinkOnClose(false)
	}
	_ = ln.Close()
	if _, err := os.Stat(staleSock); err != nil {
		t.Fatalf("expected stale socket file to remain on disk: %v", err)
	}
	staleRT := runtime.Runtime{HomeDir: staleRoot, DataDir: staleRoot}
	if shouldRouteV2(staleRT, []string{"status", migratedID}) {
		t.Fatal("stale dead swarm-v2.sock should not route to v2")
	}

	// 6. RunCLI evaluates v2 routing once and executes against the resolved ROAMI_HOME/ROAMI_DATA socket.
	t.Setenv("ROAMI_HOME", root)
	t.Setenv("ROAMI_DATA", root)
	if code := RunCLI([]string{"status", migratedID}); code != 0 {
		t.Fatalf("RunCLI(status %s) = %d, want 0", migratedID, code)
	}

	hitMu.Lock()
	gotHits := append([]string(nil), hitPaths...)
	hitMu.Unlock()
	if len(gotHits) < 12 {
		t.Fatalf("expected >=12 v2 API hits, got %d (%v)", len(gotHits), gotHits)
	}
}

func TestV2HelpAndValidationDoNotTouchNetwork(t *testing.T) {
	t.Setenv(envSwarmSock, "/nonexistent/swarm-v2.sock")
	t.Setenv(envSwarmAPI, "")
	t.Setenv(envSwarmID, testV2SwarmID)
	t.Setenv(envMemberID, "m-api")

	for _, args := range [][]string{
		{"v2", "--help"},
		{"v2", "help"},
		{"help", "v2"},
		{"whoami", "--help"},
		{"tasks", "--help"},
		{"task", "--help"},
		{"cron", "--help"},
		{"cron", "add", "--help"},
		{"cron", "update", "--help"},
		{"member", "switch", "--help"},
		{"migrate-legacy", "--help"},
	} {
		out, err := runV2TestCommand(t, runtime.Runtime{}, args...)
		if err != nil {
			t.Fatalf("help %v failed: %v", args, err)
		}
		if !strings.Contains(out, "roami swarm") || !strings.Contains(out, "用法") {
			t.Fatalf("incomplete help for %v:\n%s", args, out)
		}
	}

	invalidCases := [][]string{
		{"tasks", "--mine", "--to", "Main"},
		{"tasks", "--status", "invalid"},
		{"task", "add"},
		{"task", "update", "t-1"},
		{"task", "update", "t-1", "--need-human", "--no-need-human"},
		{"say"},
		{"chat", "--limit", "0"},
		{"chat", "--after", "1", "--before", "2"},
		{"submit", "--file", "a.md"},
		{"cron", "add", "0 9 * * *", "missing-to"},
		{"cron", "add", "0 9 * * *", "--to", "Main", "bad-delivery", "--delivery", "broadcast"},
		{"cron", "add", "0 9 * * *", "--to", "Main", "--member", "api", "mix-target"},
		{"cron", "update"},
		{"cron", "update", "cr-1"},
		{"cron", "update", "cr-1", "--enable", "--disable"},
		{"cron", "update", "cr-1", "--delivery", "broadcast"},
		{"cron", "update", "cr-1", "--member", "Main", "--to", "api"},
		{"cron", "after", "0s", "too-short"},
		{"cron", "after", "bad", "invalid-dur"},
		{"member", "add", "qa", "--executor", "unknown-exec"},
		{"member", "switch", "m-api"},
		{"member", "switch", "m-api", "--executor", "codex", "--restart", "--no-restart"},
		{"v2", "unknown-subcmd"},
	}
	for _, args := range invalidCases {
		_, err := runV2TestCommand(t, runtime.Runtime{}, args...)
		if err == nil {
			t.Fatalf("expected validation error for %v", args)
		}
		if strings.Contains(err.Error(), "SWARM_V2_UNAVAILABLE") {
			t.Fatalf("invalid input %v reached transport before validation: %v", args, err)
		}
	}
}

func TestV2MigrateLegacyCommandEndToEnd(t *testing.T) {
	root := t.TempDir()
	paths, err := storage.ResolvePaths(root, root)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := paths.Ensure(); err != nil {
		t.Fatal(err)
	}
	projectDir := filepath.Join(t.TempDir(), "promo-project")
	if err := os.MkdirAll(projectDir, 0755); err != nil {
		t.Fatal(err)
	}

	legacyDBPath := filepath.Join(paths.Database, "agents", "runtime.db")
	if err := os.MkdirAll(filepath.Dir(legacyDBPath), 0700); err != nil {
		t.Fatal(err)
	}
	legacyID := "sw-63020cb635af47eeb76d1025a865aa56"
	seedMinimalLegacyDB(t, legacyDBPath, legacyID, projectDir)

	t.Setenv(envSwarmID, "")
	t.Setenv(envMemberID, "")
	t.Setenv(envSwarmSock, "")
	t.Setenv(envSwarmAPI, "")

	rt := runtime.Runtime{HomeDir: root, DataDir: root}
	out, err := runV2TestCommand(t, rt, "migrate-legacy", legacyID, "--target", testV2SwarmID)
	if err != nil {
		t.Fatalf("migrate-legacy failed: %v", err)
	}
	if !strings.Contains(out, "已迁入团队") || !strings.Contains(out, testV2SwarmID) || !strings.Contains(out, "成员: 导入 2 / 跳过 0") {
		t.Fatalf("unexpected migrate-legacy output:\n%s", out)
	}

	// Second run must be idempotent and support --json.
	jsonOut, err := runV2TestCommand(t, rt, "v2", "migrate-legacy", legacyID, "--target", testV2SwarmID, "--json")
	if err != nil {
		t.Fatalf("second migrate-legacy --json failed: %v", err)
	}
	var envelope struct {
		Data swarmcore.LegacyMigrateResult `json:"data"`
	}
	if err := json.Unmarshal([]byte(jsonOut), &envelope); err != nil {
		t.Fatalf("decode migrate-legacy json: %v\n%s", err, jsonOut)
	}
	if !envelope.Data.AlreadyExisted || envelope.Data.MembersImported != 0 || envelope.Data.MembersSkipped != 2 {
		t.Fatalf("expected idempotent second run, got %+v", envelope.Data)
	}
}

func seedMinimalLegacyDB(t *testing.T, dbPath, legacySwarmID, projectDir string) {
	t.Helper()
	db, err := sql.Open("sqlite", dbPath)
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()

	schema := `
CREATE TABLE swarm_groups(
  id TEXT PRIMARY KEY, owner_id TEXT NOT NULL, name TEXT NOT NULL,
  conversation_id TEXT NOT NULL, goal TEXT NOT NULL, target_json TEXT NOT NULL,
  revision INTEGER NOT NULL DEFAULT 1, paused INTEGER NOT NULL DEFAULT 0,
  archived INTEGER NOT NULL DEFAULT 0, created_ms INTEGER NOT NULL,
  updated_ms INTEGER NOT NULL, scope_kind TEXT, scope_id TEXT
);
CREATE TABLE swarm_members(
  id TEXT PRIMARY KEY, swarm_id TEXT NOT NULL, name TEXT NOT NULL,
  executor TEXT NOT NULL, model TEXT, duty TEXT NOT NULL,
  current_work_id TEXT, created_ms INTEGER NOT NULL,
  legacy INTEGER NOT NULL DEFAULT 0, retired_ms INTEGER
);
CREATE TABLE tasks(
  id TEXT PRIMARY KEY, state TEXT NOT NULL, created_ms INTEGER NOT NULL, updated_ms INTEGER NOT NULL
);
CREATE TABLE swarm_work_items(
  id TEXT PRIMARY KEY, swarm_id TEXT NOT NULL, member_name TEXT NOT NULL,
  executor TEXT NOT NULL, title TEXT NOT NULL, goal TEXT NOT NULL,
  acceptance TEXT NOT NULL, task_id TEXT, dispatch_error TEXT
);
CREATE TABLE swarm_member_work(member_id TEXT NOT NULL, work_id TEXT PRIMARY KEY);
CREATE TABLE swarm_posts(
  id INTEGER PRIMARY KEY AUTOINCREMENT, swarm_id TEXT NOT NULL,
  author TEXT NOT NULL, text TEXT NOT NULL, task_id TEXT,
  created_ms INTEGER NOT NULL, private_member_id TEXT
);
CREATE TABLE swarm_post_routes(
  post_id INTEGER PRIMARY KEY, swarm_id TEXT NOT NULL,
  author_kind TEXT NOT NULL, author_member_id TEXT, kind TEXT NOT NULL, recipient_member_id TEXT
);`
	if _, err := db.Exec(schema); err != nil {
		t.Fatal(err)
	}
	targetJSON := fmt.Sprintf(`{"kind":"project","projectId":"proj-1","directory":%q}`, projectDir)
	if _, err := db.Exec(
		`INSERT INTO swarm_groups(id, owner_id, name, conversation_id, goal, target_json, paused, archived, created_ms, updated_ms, scope_kind, scope_id)
		 VALUES(?, 'owner-1', '研发团队', 'conv-1', '交付项目', ?, 0, 0, 1000, 2000, 'project', 'proj-1')`,
		legacySwarmID, targetJSON,
	); err != nil {
		t.Fatal(err)
	}
	if _, err := db.Exec(
		`INSERT INTO swarm_members(id, swarm_id, name, executor, model, duty, created_ms, legacy, retired_ms)
		 VALUES('mem-main-1', ?, 'Main', 'native', 'claude-opus', '统筹推进', 1001, 0, NULL),
		       ('mem-dev-2', ?, 'dev', 'codex', 'gpt-5.3-codex', '核心开发', 1002, 0, NULL)`,
		legacySwarmID, legacySwarmID,
	); err != nil {
		t.Fatal(err)
	}
	if _, err := db.Exec(
		`INSERT INTO swarm_posts(id, swarm_id, author, text, created_ms) VALUES(1, ?, 'human', '启动迁移测试', 1500)`,
		legacySwarmID,
	); err != nil {
		t.Fatal(err)
	}
}
