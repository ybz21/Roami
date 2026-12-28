package im

import (
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"

	"github.com/ybz21/Roami/pkg/plugin/sdk"
)

func TestParseFeishuOAuthPermissions(t *testing.T) {
	readOnlyRaw := []byte(`{
		"appId": "cli_test_app",
		"identities": {
			"user": {
				"available": true,
				"openId": "ou_123",
				"scope": "im:message:readonly search:message im:chat:read im:message.p2p_msg:get_as_user im:message.group_msg:get_as_user contact:user:search"
			}
		}
	}`)
	res := parseFeishuOAuthPermissions("acc_1", "prof_1", readOnlyRaw)
	if !res.AppConfigured || !res.UserAvailable {
		t.Fatalf("expected app configured and user available, got %+v", res)
	}
	if len(res.Groups) != 2 {
		t.Fatalf("expected 2 groups, got %d", len(res.Groups))
	}
	readGrp, sendGrp := res.Groups[0], res.Groups[1]
	if readGrp.ID != "messages_read" || !readGrp.Ready || readGrp.Granted != 6 || readGrp.Total != 6 {
		t.Fatalf("unexpected messages_read group: %+v", readGrp)
	}
	if sendGrp.ID != "messages_send" || sendGrp.Ready || sendGrp.Granted != 0 || sendGrp.Total != 2 {
		t.Fatalf("unexpected messages_send group: %+v", sendGrp)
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
	resImOnly := parseFeishuOAuthPermissions("acc_1", "prof_1", imOnlyRaw)
	if resImOnly.Groups[1].Ready {
		t.Fatalf("expected messages_send.ready=false when send_as_user is missing")
	}
	if resImOnly.Groups[1].Scopes[0].Granted || !resImOnly.Groups[1].Scopes[1].Granted {
		t.Fatalf("unexpected scope granted flags: %+v", resImOnly.Groups[1].Scopes)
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
	resSend := parseFeishuOAuthPermissions("acc_1", "prof_1", withSendRaw)
	if !resSend.Groups[1].Ready || resSend.Groups[0].Ready {
		t.Fatalf("expected messages_send ready and messages_read not ready, got %+v", resSend.Groups)
	}

	// When user identity is unavailable, neither group is ready.
	unavailRaw := []byte(`{
		"appId": "cli_test_app",
		"identities": {
			"user": {
				"available": false,
				"scope": "im:message.send_as_user"
			}
		}
	}`)
	resUnavail := parseFeishuOAuthPermissions("acc_1", "prof_1", unavailRaw)
	if resUnavail.Groups[0].Ready || resUnavail.Groups[1].Ready {
		t.Fatalf("expected both groups not ready when user unavailable, got %+v", resUnavail.Groups)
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
	argsLog := filepath.Join(tmpDir, "lark_args.log")
	fakeCLI := filepath.Join(tmpDir, "fake-lark-cli.sh")
	script := `#!/bin/sh
echo "$*" >> "` + argsLog + `"
if [ "$1" = "auth" ] && [ "$2" = "status" ]; then
  echo '{"appId":"cli_demo","identities":{"user":{"available":true,"openId":"ou_demo","scope":"im:message:readonly search:message im:chat:read im:message.p2p_msg:get_as_user im:message.group_msg:get_as_user contact:user:search"}}}'
  exit 0
fi
if [ "$1" = "auth" ] && [ "$2" = "login" ]; then
  for a in "$@"; do
    if [ "$a" = "--no-wait" ]; then
      echo '{"device_code":"dev_123","verification_url":"https://open.feishu.cn/oauth/verify?code=123"}'
      exit 0
    fi
  done
  exit 0
fi
exit 0
`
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

	// 1. requireWebActor blocks non-web actors.
	agentCtx := &sdk.Ctx{Config: map[string]string{}, Actor: "agent:codex"}
	if _, err := oauthPermissions(agentCtx, map[string]string{"account_id": acc.ID}); err == nil {
		t.Fatalf("expected non-web actor to be rejected")
	}

	// 2. oauth-permissions returns structured groups.
	permAny, err := oauthPermissions(ctx, map[string]string{"account_id": acc.ID})
	if err != nil {
		t.Fatalf("oauthPermissions: %v", err)
	}
	perm := permAny.(OAuthPermissionsResult)
	if !perm.Groups[0].Ready || perm.Groups[1].Ready {
		t.Fatalf("expected read ready and send not ready, got %+v", perm.Groups)
	}

	// 3. oauth-start with read-only scopes fast-paths to completed without requiring send_as_user.
	jobReadAny, err := oauthStart(ctx, map[string]string{
		"account_id": acc.ID,
		"step":       "login",
		"scopes":     "im:message:readonly,search:message",
	})
	if err != nil {
		t.Fatalf("oauthStart read scopes: %v", err)
	}
	jobRead := jobReadAny.(OAuthJob)
	if jobRead.State != "completed" {
		t.Fatalf("expected read-only oauthStart to fast-path completed, got %+v", jobRead)
	}

	// 4. oauth-start requesting send_as_user triggers lark-cli auth login --scope im:message.send_as_user.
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
	loggedBytes, err := os.ReadFile(argsLog)
	if err != nil {
		t.Fatalf("read args log: %v", err)
	}
	if !strings.Contains(string(loggedBytes), "auth login --scope im:message.send_as_user --no-wait --json --profile prof_test") {
		t.Fatalf("expected exact custom scope invocation in lark-cli args log, got:\n%s", string(loggedBytes))
	}
}
