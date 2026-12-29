package im

import (
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/ybz21/Roami/pkg/plugin/sdk"
)

func findGroup(t *testing.T, groups []OAuthPermissionGroup, id string) OAuthPermissionGroup {
	t.Helper()
	for _, g := range groups {
		if g.ID == id {
			return g
		}
	}
	t.Fatalf("permission group %q not found in %+v", id, groups)
	return OAuthPermissionGroup{}
}

func TestParseFeishuOAuthPermissions(t *testing.T) {
	readOnlyRaw := []byte(`{
		"appId": "cli_test_app",
		"identities": {
			"user": {
				"available": true,
				"openId": "ou_123",
				"scope": "offline_access im:chat:read im:message:readonly search:message im:message.p2p_msg:get_as_user im:message.group_msg:get_as_user"
			}
		}
	}`)
	appScopesRaw := []byte(`{
		"appId": "cli_test_app",
		"userScopes": [
			"im:chat:read",
			"im:message:readonly",
			"search:message",
			"im:message.p2p_msg:get_as_user",
			"im:message.group_msg:get_as_user"
		]
	}`)

	res := parseFeishuOAuthPermissions("acc_1", "prof_1", readOnlyRaw, appScopesRaw)
	if !res.AppConfigured || !res.UserAvailable {
		t.Fatalf("expected app configured and user available, got %+v", res)
	}
	if len(res.Groups) != 6 {
		t.Fatalf("expected 6 groups matching super-work catalog, got %d", len(res.Groups))
	}
	if len(res.DefaultScopes) != 6 {
		t.Fatalf("expected 6 default scopes, got %v", res.DefaultScopes)
	}

	readGrp := findGroup(t, res.Groups, "messages_read")
	sendGrp := findGroup(t, res.Groups, "messages_send")
	connGrp := findGroup(t, res.Groups, "connection")
	docsGrp := findGroup(t, res.Groups, "documents")
	tasksGrp := findGroup(t, res.Groups, "tasks")
	contactsGrp := findGroup(t, res.Groups, "contacts")

	if readGrp.Tier != "basic" || !readGrp.Ready || readGrp.Granted != 4 || readGrp.Total != 4 {
		t.Fatalf("unexpected messages_read group: %+v", readGrp)
	}
	if sendGrp.Tier != "basic" || sendGrp.Ready || sendGrp.Granted != 0 || sendGrp.Total != 2 {
		t.Fatalf("unexpected messages_send group: %+v", sendGrp)
	}
	if sendGrp.Scopes[1].AppEnabled == nil || *sendGrp.Scopes[1].AppEnabled {
		t.Fatalf("expected im:message.send_as_user app_enabled=false, got %+v", sendGrp.Scopes[1])
	}
	if connGrp.Tier != "advanced" || connGrp.Total != 3 || connGrp.Granted != 2 || connGrp.Ready {
		t.Fatalf("unexpected connection group: %+v", connGrp)
	}
	if connGrp.Scopes[0].AppEnabled == nil || !*connGrp.Scopes[0].AppEnabled {
		t.Fatalf("expected offline_access app_enabled=true, got %+v", connGrp.Scopes[0])
	}
	if contactsGrp.Tier != "advanced" || contactsGrp.Total != 2 {
		t.Fatalf("unexpected contacts group: %+v", contactsGrp)
	}
	if docsGrp.Tier != "advanced" || docsGrp.Total != 3 {
		t.Fatalf("unexpected documents group: %+v", docsGrp)
	}
	if tasksGrp.Tier != "advanced" || tasksGrp.Total != 2 {
		t.Fatalf("unexpected tasks group: %+v", tasksGrp)
	}

	// Having only im:message without im:message.send_as_user must NOT mark messages_send ready.
	imOnlyRaw := []byte(`{
		"appId": "cli_test_app",
		"identities": {
			"user": {
				"available": true,
				"scope": "im:message"
			}
		}
	}`)
	resImOnly := parseFeishuOAuthPermissions("acc_1", "prof_1", imOnlyRaw, nil)
	imOnlySend := findGroup(t, resImOnly.Groups, "messages_send")
	if imOnlySend.Ready {
		t.Fatalf("expected messages_send.ready=false when send_as_user is missing")
	}
	if !imOnlySend.Scopes[0].Granted || imOnlySend.Scopes[1].Granted {
		t.Fatalf("unexpected scope granted flags: %+v", imOnlySend.Scopes)
	}
	if imOnlySend.Scopes[0].AppEnabled != nil {
		t.Fatalf("expected nil app_enabled when auth scopes unavailable")
	}

	// Having im:message.send_as_user marks messages_send ready.
	withSendRaw := []byte(`{
		"appId": "cli_test_app",
		"identities": {
			"user": {
				"available": true,
				"scope": "im:message:readonly im:message.send_as_user"
			}
		}
	}`)
	resSend := parseFeishuOAuthPermissions("acc_1", "prof_1", withSendRaw, nil)
	if !findGroup(t, resSend.Groups, "messages_send").Ready || findGroup(t, resSend.Groups, "messages_read").Ready {
		t.Fatalf("expected messages_send ready and messages_read not ready, got %+v", resSend.Groups)
	}

	// When user identity is unavailable, neither group is ready and GrantedScopes is empty.
	unavailRaw := []byte(`{
		"appId": "cli_test_app",
		"identities": {
			"user": {
				"available": false,
				"scope": "im:message.send_as_user"
			}
		}
	}`)
	resUnavail := parseFeishuOAuthPermissions("acc_1", "prof_1", unavailRaw, nil)
	if findGroup(t, resUnavail.Groups, "messages_read").Ready || findGroup(t, resUnavail.Groups, "messages_send").Ready {
		t.Fatalf("expected both groups not ready when user unavailable, got %+v", resUnavail.Groups)
	}
	if len(resUnavail.GrantedScopes) != 0 {
		t.Fatalf("expected empty GrantedScopes when user unavailable, got %v", resUnavail.GrantedScopes)
	}

	// offline_access must not be falsely marked granted when absent from user.scope.
	noOfflineRaw := []byte(`{
		"appId": "cli_test_app",
		"identities": {
			"user": {
				"available": true,
				"scope": "im:chat:read"
			}
		}
	}`)
	resNoOffline := parseFeishuOAuthPermissions("acc_1", "prof_1", noOfflineRaw, nil)
	connNoOffline := findGroup(t, resNoOffline.Groups, "connection")
	if connNoOffline.Scopes[0].Granted {
		t.Fatalf("expected offline_access granted=false when absent from user.scope, got %+v", connNoOffline.Scopes[0])
	}
}

func TestBuildFeishuLoginArgs(t *testing.T) {
	defaultArgs := buildFeishuLoginArgs("prof_default", nil)
	wantDefault := []string{"auth", "login", "--domain", "im,contact", "--scope", "im:message.send_as_user", "--no-wait", "--json", "--profile", "prof_default"}
	if !reflect.DeepEqual(defaultArgs, wantDefault) {
		t.Fatalf("default args mismatch:\ngot:  %v\nwant: %v", defaultArgs, wantDefault)
	}

	customScopes := parseScopeList("im:message:readonly, search:message im:chat:read")
	customArgs := buildFeishuLoginArgs("prof_custom", customScopes)
	wantCustom := []string{"auth", "login", "--scope", "im:message:readonly search:message im:chat:read", "--no-wait", "--json", "--profile", "prof_custom"}
	if !reflect.DeepEqual(customArgs, wantCustom) {
		t.Fatalf("custom args mismatch:\ngot:  %v\nwant: %v", customArgs, wantCustom)
	}
}

func TestOAuthPermissionsCommandAndCustomScopesFlow(t *testing.T) {
	// Verify manifest security: oauth-permissions must not be exposed to agents.
	foundPermCmd := false
	for _, cmd := range Manifest().Contributes.Commands {
		if cmd.ID == "im-bridge.oauth-permissions" {
			foundPermCmd = true
			if cmd.ExposeToAgent {
				t.Fatalf("im-bridge.oauth-permissions must have ExposeToAgent=false")
			}
		}
	}
	if !foundPermCmd {
		t.Fatalf("im-bridge.oauth-permissions not registered in manifest")
	}

	tmpDir := t.TempDir()
	t.Setenv("HOME", tmpDir)
	argsLog := filepath.Join(tmpDir, "lark_args.log")
	appApprovedFlag := filepath.Join(tmpDir, "app_approved")
	badVerifyURLFlag := filepath.Join(tmpDir, "bad_verify_url")
	fakeCLI := filepath.Join(tmpDir, "fake-lark-cli.sh")
	script := `#!/bin/sh
echo "$*" >> "` + argsLog + `"
if [ "$1" = "auth" ] && [ "$2" = "status" ]; then
  echo '{"appId":"cli_demo","brand":"feishu","identities":{"user":{"available":true,"openId":"ou_demo","scope":"im:message:readonly search:message im:chat:read im:message.p2p_msg:get_as_user im:message.group_msg:get_as_user contact:user:search"}}}'
  exit 0
fi
if [ "$1" = "auth" ] && [ "$2" = "scopes" ]; then
  if [ -f "` + appApprovedFlag + `" ]; then
    echo '{"appId":"cli_demo","userScopes":["im:message:readonly","search:message","im:chat:read","im:message.p2p_msg:get_as_user","im:message.group_msg:get_as_user","im:message.send_as_user","docx:document:readonly"]}'
  else
    echo '{"appId":"cli_demo","userScopes":["im:message:readonly","search:message","im:chat:read","im:message.p2p_msg:get_as_user","im:message.group_msg:get_as_user","im:message.send_as_user"]}'
  fi
  exit 0
fi
if [ "$1" = "auth" ] && [ "$2" = "login" ]; then
  for a in "$@"; do
    if [ "$a" = "--no-wait" ]; then
      if [ -f "` + badVerifyURLFlag + `" ]; then
        echo '{"device_code":"SECRET_DEVICE_CODE_XYZ","verification_url":"https://evil.example.com/phish"}'
        exit 0
      fi
      echo '{"device_code":"dev_123","verification_url":"https://open.feishu.cn/oauth/verify?code=123"}'
      exit 0
    fi
  done
  exit 0
fi
exit 0
`
	stopAndWait := func(pid int) {
		stopOAuthPID(pid)
		for i := 0; i < 30 && isPIDAlive(pid); i++ {
			time.Sleep(10 * time.Millisecond)
		}
	}
	if err := os.WriteFile(fakeCLI, []byte(script), 0o755); err != nil {
		t.Fatalf("write fake CLI: %v", err)
	}
	t.Setenv("ROAMI_LARK_CLI", fakeCLI)

	ctx := newTestCtx(t)
	ctx.Actor = "web:ui"

	accAny, err := accountsSave(ctx, map[string]string{
		"platform": "feishu",
		"name":     "测试飞书",
		"profile":  "prof_test",
	})
	if err != nil {
		t.Fatalf("accountsSave: %v", err)
	}
	acc := accAny.(ConnectorAccount)

	// 1. requireWebActor blocks non-web actors across all OAuth commands.
	agentCtx := &sdk.Ctx{Config: map[string]string{}, Actor: "agent:codex"}
	if _, err := oauthPermissions(agentCtx, map[string]string{"account_id": acc.ID}); err == nil {
		t.Fatalf("expected non-web actor to be rejected by oauthPermissions")
	}
	if _, err := oauthStart(agentCtx, map[string]string{"account_id": acc.ID, "step": "login"}); err == nil {
		t.Fatalf("expected non-web actor to be rejected by oauthStart")
	}
	if _, err := oauthStatus(agentCtx, map[string]string{"account_id": acc.ID}); err == nil {
		t.Fatalf("expected non-web actor to be rejected by oauthStatus")
	}

	// 2. oauth-permissions returns all 6 structured groups with app_enabled status.
	permAny, err := oauthPermissions(ctx, map[string]string{"account_id": acc.ID})
	if err != nil {
		t.Fatalf("oauthPermissions: %v", err)
	}
	perm := permAny.(OAuthPermissionsResult)
	if len(perm.Groups) != 6 {
		t.Fatalf("expected 6 groups, got %d", len(perm.Groups))
	}
	if !findGroup(t, perm.Groups, "messages_read").Ready || findGroup(t, perm.Groups, "messages_send").Ready {
		t.Fatalf("expected read ready and send not ready, got %+v", perm.Groups)
	}
	docsGrp := findGroup(t, perm.Groups, "documents")
	if docsGrp.Scopes[0].AppEnabled == nil || *docsGrp.Scopes[0].AppEnabled {
		t.Fatalf("expected docx:document:readonly app_enabled=false, got %+v", docsGrp.Scopes[0])
	}

	// 3. oauth-start with read-only scopes + offline_access fast-paths to completed.
	jobReadAny, err := oauthStart(ctx, map[string]string{
		"account_id": acc.ID,
		"step":       "login",
		"scopes":     "offline_access,im:message:readonly,search:message",
	})
	if err != nil {
		t.Fatalf("oauthStart read scopes: %v", err)
	}
	jobRead := jobReadAny.(OAuthJob)
	if jobRead.State != "completed" {
		t.Fatalf("expected read-only oauthStart to fast-path completed, got %+v", jobRead)
	}

	// 4. oauth-start requesting app-missing advanced scope enters waiting_app with scope-apply URL,
	// then oauth-status automatically transitions to waiting once app enables it.
	jobAppWaitAny, err := oauthStart(ctx, map[string]string{
		"account_id": acc.ID,
		"step":       "login",
		"scopes":     "docx:document:readonly",
	})
	if err != nil {
		t.Fatalf("oauthStart waiting_app: %v", err)
	}
	jobAppWait := jobAppWaitAny.(OAuthJob)
	if jobAppWait.State != "waiting_app" || !strings.Contains(jobAppWait.ApplicationURL, "open.feishu.cn/page/scope-apply") {
		t.Fatalf("expected waiting_app with scope-apply URL, got %+v", jobAppWait)
	}
	if !reflect.DeepEqual(jobAppWait.AppMissingScopes, []string{"docx:document:readonly"}) {
		t.Fatalf("unexpected app_missing_scopes: %+v", jobAppWait.AppMissingScopes)
	}

	if err := os.WriteFile(appApprovedFlag, []byte("ok"), 0o600); err != nil {
		t.Fatalf("write appApprovedFlag: %v", err)
	}
	jobTransitionAny, err := oauthStatus(ctx, map[string]string{"account_id": acc.ID})
	if err != nil {
		t.Fatalf("oauthStatus transition: %v", err)
	}
	jobTransition := jobTransitionAny.(OAuthJob)
	if jobTransition.State != "waiting" || jobTransition.AuthorizationURL == "" {
		t.Fatalf("expected waiting_app -> waiting transition with authorization_url, got %+v", jobTransition)
	}
	stopAndWait(jobTransition.PID)

	// 4b. Invalid-only scopes string is rejected instead of broadening to defaults.
	if _, err := oauthStart(ctx, map[string]string{
		"account_id": acc.ID,
		"step":       "login",
		"scopes":     "!!! $$$",
	}); err == nil {
		t.Fatalf("expected invalid-only scopes to return an error")
	}

	// 4c. Requesting only offline_access when not granted does not silently fast-path to completed.
	jobOfflineAny, err := oauthStart(ctx, map[string]string{
		"account_id": acc.ID,
		"step":       "login",
		"scopes":     "offline_access",
	})
	if err != nil {
		t.Fatalf("oauthStart offline_access: %v", err)
	}
	jobOffline := jobOfflineAny.(OAuthJob)
	if jobOffline.State == "completed" {
		t.Fatalf("expected ungranted offline_access-only request not to fast-path completed")
	}
	stopAndWait(jobOffline.PID)

	// 4d. Unsafe verification_url must fail without leaking device_code into job.Message.
	if err := os.WriteFile(badVerifyURLFlag, []byte("1"), 0o600); err != nil {
		t.Fatalf("write badVerifyURLFlag: %v", err)
	}
	jobBadURLAny, err := oauthStart(ctx, map[string]string{
		"account_id": acc.ID,
		"step":       "login",
		"scopes":     "im:message.send_as_user",
	})
	if err != nil {
		t.Fatalf("oauthStart bad url: %v", err)
	}
	jobBadURL := jobBadURLAny.(OAuthJob)
	if jobBadURL.State != "failed" || strings.Contains(jobBadURL.Message, "SECRET_DEVICE_CODE_XYZ") {
		t.Fatalf("expected failed job without leaking device_code, got %+v", jobBadURL)
	}
	_ = os.Remove(badVerifyURLFlag)

	// 5. oauth-start requesting send_as_user triggers lark-cli auth login --scope im:message.send_as_user.
	jobSendAny, err := oauthStart(ctx, map[string]string{
		"account_id": acc.ID,
		"step":       "login",
		"scopes":     "im:message.send_as_user",
	})
	if err != nil {
		t.Fatalf("oauthStart send scope: %v", err)
	}
	jobSend := jobSendAny.(OAuthJob)
	if jobSend.State != "waiting" || jobSend.AuthorizationURL == "" {
		t.Fatalf("expected waiting job with authorization_url, got %+v", jobSend)
	}
	stopAndWait(jobSend.PID)
	loggedBytes, err := os.ReadFile(argsLog)
	if err != nil {
		t.Fatalf("read args log: %v", err)
	}
	if !strings.Contains(string(loggedBytes), "auth login --scope im:message.send_as_user --no-wait --json --profile prof_test") {
		t.Fatalf("expected exact custom scope invocation in lark-cli args log, got:\n%s", string(loggedBytes))
	}
}
