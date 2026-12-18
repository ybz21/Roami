package projects

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"slices"
	"testing"

	"github.com/gin-gonic/gin"
	"github.com/ybz21/Roami/internal/api/internal/apitest"
	"github.com/ybz21/Roami/internal/okr"
)

const bindingSwarm = "sw-0123456789abcdef0123456789abcdef"
const bindingMember = "0123456789abcdef0123456789abcdef"

type okrCommand func(context.Context, ...string) (string, error)

func (f okrCommand) RunCtx(ctx context.Context, args ...string) (string, error) {
	return f(ctx, args...)
}

func roleBindingFixture(t *testing.T) (*OKRHandler, *gin.Engine, string, okr.Config, map[string]any, string) {
	t.Helper()
	a, router, projectID := projectOKRFixture(t)
	var config okr.Config
	if err := json.Unmarshal([]byte(projectOKRConfigJSON()), &config); err != nil {
		t.Fatal(err)
	}
	config.Swarm = bindingSwarm
	memberID := bindingMember
	config.Team = &okr.TeamDefinition{SchemaVersion: 1, Roles: []okr.TeamRole{{ID: "writer", Name: "Content", Executor: "codex", Duty: "Write verified content", MemberID: &memberID}}}
	snapshot := map[string]any{"id": bindingSwarm, "archived": false, "memberProtocol": 1, "mainConversationId": "original-main", "target": map[string]any{"kind": "project", "projectId": projectID}, "members": []any{map[string]any{"id": bindingMember, "swarm_id": bindingSwarm, "executor": "codex"}}}
	bin := filepath.Join(t.TempDir(), "binding-cli")
	script := "#!/bin/sh\nset -eu\n[ \"$*\" = 'swarm status " + bindingSwarm + " --json' ] || exit 9\ncat \"$0.status\"\n"
	if err := os.WriteFile(bin, []byte(script), 0700); err != nil {
		t.Fatal(err)
	}
	a.CLI = apitest.Command{Bin: bin}
	return a, router, projectID, config, snapshot, bin + ".status"
}

func TestProjectOKRBindingLookupCanReenterProjectRead(t *testing.T) {
	t.Parallel()
	a, router, id, config, snapshot, file := roleBindingFixture(t)
	writeBindingSnapshot(t, file, snapshot)
	endpoint := "/projects/" + id + "/okr"
	w := decodeProjectOKR(t, projectOKRRequest(t, router, "PUT", endpoint, projectOKRConfigJSON(), 200))
	lookups := 0
	a.CLI = okrCommand(func(ctx context.Context, args ...string) (string, error) {
		lookups++
		if !slices.Equal(args, []string{"swarm", "status", bindingSwarm, "--json"}) {
			t.Fatalf("unexpected team query: %v", args)
		}
		done := make(chan error, 1)
		go func() {
			_, err := a.ProjectOKR.Get(id)
			done <- err
		}()
		select {
		case err := <-done:
			if err != nil {
				return "", err
			}
		case <-ctx.Done():
			return "", ctx.Err()
		}
		body, err := os.ReadFile(file)
		return string(body), err
	})
	config.Revision = w.Revision
	w = decodeProjectOKR(t, projectOKRRequest(t, router, "PUT", endpoint, bindingConfigBody(t, config), 200))
	if w.Revision != 2 {
		t.Fatal(w.Revision)
	}
	projectOKRRequest(t, router, "POST", endpoint+"/sync", `{"revision":2,"conversationId":"original-main"}`, 200)
	if lookups != 2 {
		t.Fatal(lookups)
	}
}

func TestProjectOKRSyncRejectsRoleEditDuringTeamLookup(t *testing.T) {
	t.Parallel()
	a, router, id, config, snapshot, file := roleBindingFixture(t)
	writeBindingSnapshot(t, file, snapshot)
	endpoint := "/projects/" + id + "/okr"
	projectOKRRequest(t, router, "PUT", endpoint, bindingConfigBody(t, config), 200)
	entry, _ := a.Projects.Entry(id)
	changed := "1123456789abcdef0123456789abcdef"
	config.Team.Roles[0].MemberID = &changed
	raw, err := json.Marshal(config.Team)
	if err != nil {
		t.Fatal(err)
	}
	a.CLI = okrCommand(func(_ context.Context, args ...string) (string, error) {
		if !slices.Equal(args, []string{"swarm", "status", bindingSwarm, "--json"}) {
			t.Fatalf("unexpected team query: %v", args)
		}
		if err := os.WriteFile(filepath.Join(entry.Dir, ".roami/okr/agents/team.json"), raw, 0600); err != nil {
			return "", err
		}
		body, err := os.ReadFile(file)
		return string(body), err
	})
	projectOKRRequest(t, router, "POST", endpoint+"/sync", `{"revision":1}`, 409)
	w := decodeProjectOKR(t, projectOKRRequest(t, router, "GET", endpoint, "", 200))
	if w.Revision != 1 || *w.Team.Roles[0].MemberID != bindingMember || !w.ProjectFiles.PendingChanges {
		t.Fatal(w)
	}
}

func writeBindingSnapshot(t *testing.T, file string, snapshot map[string]any) {
	t.Helper()
	body, err := json.Marshal(map[string]any{"data": snapshot})
	if err != nil {
		t.Fatal(err)
	}
	if err = os.WriteFile(file, body, 0600); err != nil {
		t.Fatal(err)
	}
}
func bindingConfigBody(t *testing.T, config okr.Config) string {
	t.Helper()
	body, err := json.Marshal(config)
	if err != nil {
		t.Fatal(err)
	}
	return string(body)
}

func TestProjectOKRRoleBindingRoundTripAndOlderClient(t *testing.T) {
	t.Parallel()
	a, router, id, config, snapshot, file := roleBindingFixture(t)
	writeBindingSnapshot(t, file, snapshot)
	endpoint := "/projects/" + id + "/okr"
	w := decodeProjectOKR(t, projectOKRRequest(t, router, "PUT", endpoint, bindingConfigBody(t, config), 200))
	if w.Team.Roles[0].MemberID == nil || *w.Team.Roles[0].MemberID != bindingMember {
		t.Fatal(w.Team)
	}
	config = w.Config
	config.Team.Roles[0].MemberID = nil
	config.Objective = "Updated by older client"
	w = decodeProjectOKR(t, projectOKRRequest(t, router, "PUT", endpoint, bindingConfigBody(t, config), 200))
	if *w.Team.Roles[0].MemberID != bindingMember {
		t.Fatal("older client lost binding", w.Team)
	}
	projectOKRRequest(t, router, "PUT", endpoint, bindingConfigBody(t, config), 409)
	entry, _ := a.Projects.Entry(id)
	raw, err := os.ReadFile(filepath.Join(entry.Dir, ".roami/okr/agents/team.json"))
	var team okr.TeamDefinition
	if err != nil || json.Unmarshal(raw, &team) != nil || *team.Roles[0].MemberID != bindingMember {
		t.Fatal(string(raw), err)
	}
	config = w.Config
	empty := ""
	config.Team.Roles[0].MemberID = &empty
	w = decodeProjectOKR(t, projectOKRRequest(t, router, "PUT", endpoint, bindingConfigBody(t, config), 200))
	if *w.Team.Roles[0].MemberID != "" {
		t.Fatal("explicit clear ignored")
	}
}

func TestProjectOKRSwarmRosterUsesConfirmedRoleBindings(t *testing.T) {
	t.Parallel()
	a, router, id, config, snapshot, file := roleBindingFixture(t)
	writeBindingSnapshot(t, file, snapshot)
	endpoint := "/projects/" + id + "/okr"
	if got := projectOKRRequest(t, router, "GET", endpoint+"/roster", "", 200).Body.String(); got != `{"data":null}` {
		t.Fatal(got)
	}
	projectOKRRequest(t, router, "PUT", endpoint, bindingConfigBody(t, config), 200)
	entry, _ := a.Projects.Entry(id)
	draft := `{"schemaVersion":1,"roles":[]}`
	if err := os.WriteFile(filepath.Join(entry.Dir, ".roami/okr/agents/team.json"), []byte(draft), 0600); err != nil {
		t.Fatal(err)
	}
	got := projectOKRRequest(t, router, "GET", endpoint+"/roster", "", 200).Body.String()
	want := `{"data":{"projectId":"` + id + `","swarmId":"` + bindingSwarm + `","members":{"` + bindingMember + `":"codex"}}}`
	if got != want {
		t.Fatalf("GET roster = %s, want %s", got, want)
	}
}

func TestProjectOKRRoleBindingRejectsForeignAmbiguousAndInvalidMembers(t *testing.T) {
	t.Parallel()
	for _, name := range []string{"foreign project", "session target", "foreign swarm", "foreign member", "archived", "legacy protocol", "missing member", "wrong executor", "duplicate member", "duplicate roles", "malformed member", "no team"} {
		t.Run(name, func(t *testing.T) {
			_, router, id, config, snapshot, file := roleBindingFixture(t)
			switch name {
			case "foreign project":
				snapshot["target"] = map[string]any{"kind": "project", "projectId": "other"}
			case "session target":
				snapshot["target"] = map[string]any{"kind": "session", "projectId": id}
			case "foreign swarm":
				snapshot["id"] = "sw-1123456789abcdef0123456789abcdef"
			case "foreign member":
				snapshot["members"].([]any)[0].(map[string]any)["swarm_id"] = "sw-1123456789abcdef0123456789abcdef"
			case "archived":
				snapshot["archived"] = true
			case "legacy protocol":
				snapshot["memberProtocol"] = 0
			case "missing member":
				snapshot["members"] = []any{}
			case "wrong executor":
				snapshot["members"].([]any)[0].(map[string]any)["executor"] = "native"
			case "duplicate member":
				snapshot["members"] = append(snapshot["members"].([]any), snapshot["members"].([]any)[0])
			case "duplicate roles":
				second := config.Team.Roles[0]
				second.ID = "editor"
				second.Name = "Editor"
				config.Team.Roles = append(config.Team.Roles, second)
			case "malformed member":
				bad := "role-label"
				config.Team.Roles[0].MemberID = &bad
			case "no team":
				config.Swarm = ""
			}
			writeBindingSnapshot(t, file, snapshot)
			endpoint := "/projects/" + id + "/okr"
			projectOKRRequest(t, router, "PUT", endpoint, bindingConfigBody(t, config), 400)
			if w := decodeProjectOKR(t, projectOKRRequest(t, router, "GET", endpoint, "", 200)); w != nil {
				t.Fatal("rejected binding changed confirmed files")
			}
		})
	}
}

func TestProjectOKRSyncValidatesPreservedBindingAndRollsBack(t *testing.T) {
	t.Parallel()
	a, router, id, config, snapshot, file := roleBindingFixture(t)
	writeBindingSnapshot(t, file, snapshot)
	endpoint := "/projects/" + id + "/okr"
	w := decodeProjectOKR(t, projectOKRRequest(t, router, "PUT", endpoint, bindingConfigBody(t, config), 200))
	entry, _ := a.Projects.Entry(id)
	path := filepath.Join(entry.Dir, ".roami/okr/agents/team.json")
	draft := *w.Team
	draft.Roles = append([]okr.TeamRole(nil), w.Team.Roles...)
	draft.Roles[0].MemberID = nil
	draft.Roles[0].Duty = "Updated duty"
	raw, _ := json.Marshal(draft)
	if err := os.WriteFile(path, raw, 0600); err != nil {
		t.Fatal(err)
	}
	snapshot["members"] = []any{}
	writeBindingSnapshot(t, file, snapshot)
	projectOKRRequest(t, router, "POST", endpoint+"/sync", `{"revision":1}`, 400)
	current := decodeProjectOKR(t, projectOKRRequest(t, router, "GET", endpoint, "", 200))
	if current.Revision != 1 || *current.Team.Roles[0].MemberID != bindingMember || !current.ProjectFiles.PendingChanges {
		t.Fatal("failed sync lost confirmed binding", current)
	}
	snapshot["members"] = []any{map[string]any{"id": bindingMember, "swarm_id": bindingSwarm, "executor": "codex"}}
	writeBindingSnapshot(t, file, snapshot)
	projectOKRRequest(t, router, "POST", endpoint+"/sync", `{"revision":1,"conversationId":"foreign-main"}`, 400)
	current = decodeProjectOKR(t, projectOKRRequest(t, router, "GET", endpoint, "", 200))
	if current.Revision != 1 || !current.ProjectFiles.PendingChanges {
		t.Fatal("foreign conversation confirmed staged edits", current)
	}
	current = decodeProjectOKR(t, projectOKRRequest(t, router, "POST", endpoint+"/sync", `{"revision":1,"conversationId":"original-main"}`, 200))
	if current.Revision != 2 || *current.Team.Roles[0].MemberID != bindingMember || current.Team.Roles[0].Duty != "Updated duty" {
		t.Fatal(current)
	}
	config = current.Config
	config.Team.Roles[0].MemberID = nil
	config.Team.Roles[0].Executor = "native"
	projectOKRRequest(t, router, "PUT", endpoint, bindingConfigBody(t, config), 400)
}

func TestProjectOKRRoleBindingSupportsSwarmV2Status(t *testing.T) {
	t.Parallel()
	const shortV2Swarm = "sw-a7k9m2p4"
	cases := []struct {
		name       string
		configID   string
		swarmID    string
		projectID  string // empty means use fixture projectID
		archived   bool
		wantStatus int
	}{
		{name: "valid migrated v2", configID: bindingSwarm, swarmID: bindingSwarm, wantStatus: 200},
		{name: "valid short v2", configID: shortV2Swarm, swarmID: shortV2Swarm, wantStatus: 200},
		{name: "archived v2", configID: bindingSwarm, swarmID: bindingSwarm, archived: true, wantStatus: 400},
		{name: "foreign project v2", configID: bindingSwarm, swarmID: bindingSwarm, projectID: "other-project", wantStatus: 400},
		{name: "mismatched swarm id v2", configID: bindingSwarm, swarmID: shortV2Swarm, wantStatus: 400},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			a, router, id, config, _, _ := roleBindingFixture(t)
			config.Swarm = tc.configID
			targetProject := id
			if tc.projectID != "" {
				targetProject = tc.projectID
			}
			// Executor and member differ from config.Team to verify Swarm v2 does not enforce v1 fixed bindings.
			payload, err := json.Marshal(map[string]any{
				"data": map[string]any{
					"swarm": map[string]any{
						"id":        tc.swarmID,
						"projectId": targetProject,
						"archived":  tc.archived,
					},
					"members": []any{
						map[string]any{"id": "mem-replaced", "executor": "claude", "retired": false},
					},
				},
			})
			if err != nil {
				t.Fatal(err)
			}
			a.CLI = okrCommand(func(_ context.Context, args ...string) (string, error) {
				if !slices.Equal(args, []string{"swarm", "status", tc.configID, "--json"}) {
					t.Fatalf("unexpected team query: %v", args)
				}
				return string(payload), nil
			})
			endpoint := "/projects/" + id + "/okr"
			projectOKRRequest(t, router, "PUT", endpoint, bindingConfigBody(t, config), tc.wantStatus)
			if tc.wantStatus == 200 {
				projectOKRRequest(t, router, "POST", endpoint+"/sync", `{"revision":1}`, 200)
			}
		})
	}
}
