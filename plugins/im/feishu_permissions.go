package im

import (
	"bytes"
	"context"
	_ "embed"
	"encoding/json"
	"net/url"
	"os/exec"
	"strings"
	"sync"
	"time"
)

//go:embed feishu_permissions.json
var feishuPermissionsJSON []byte

type feishuPermissionCatalog struct {
	Groups        []feishuPermissionCatalogGroup `json:"groups"`
	DefaultScopes []string                       `json:"default_scopes"`
}

type feishuPermissionCatalogGroup struct {
	ID          string                        `json:"id"`
	Name        string                        `json:"name"`
	Description string                        `json:"description"`
	Tier        string                        `json:"tier"`
	Items       []feishuPermissionCatalogItem `json:"items"`
}

type feishuPermissionCatalogItem struct {
	Scope   string `json:"scope"`
	Name    string `json:"name"`
	Default bool   `json:"default"`
}

var (
	feishuCatalogOnce sync.Once
	feishuCatalogData feishuPermissionCatalog
)

func loadFeishuPermissionCatalog() feishuPermissionCatalog {
	feishuCatalogOnce.Do(func() {
		_ = json.Unmarshal(feishuPermissionsJSON, &feishuCatalogData)
	})
	return feishuCatalogData
}

func missingFeishuScopes(wanted []string, available map[string]bool) []string {
	var missing []string
	for _, scope := range wanted {
		if scope == "offline_access" {
			continue
		}
		if !hasFeishuScope(available, scope) {
			missing = append(missing, scope)
		}
	}
	return missing
}

func feishuScopeApplyURL(brand, appID string, missing []string) string {
	domain := "open.feishu.cn"
	if strings.EqualFold(strings.TrimSpace(brand), "lark") {
		domain = "open.larksuite.com"
	}
	return "https://" + domain + "/page/scope-apply?" + url.Values{
		"clientID": {appID},
		"scopes":   {strings.Join(missing, ",")},
	}.Encode()
}

func runFeishuCLIJSON(acc ConnectorAccount, bin string, cliArgs []string, timeout time.Duration) ([]byte, error) {
	cctx, cancel := context.WithTimeout(context.Background(), timeout)
	defer cancel()
	cmd := exec.CommandContext(cctx, bin, cliArgs...)
	cmd.Env = sanitizedCLIEnv(acc)
	if acc.CLIHome != "" {
		cmd.Dir = acc.CLIHome
	}
	var stdout, stderr bytes.Buffer
	cmd.Stdout = &stdout
	cmd.Stderr = &stderr
	err := cmd.Run()
	return stdout.Bytes(), err
}

func parseFeishuAppScopes(raw []byte) (appID string, scopes map[string]bool, known bool) {
	var parsed map[string]any
	if json.Unmarshal(raw, &parsed) != nil {
		return "", nil, false
	}
	appID, _ = parsed["appId"].(string)
	rawList, ok := parsed["userScopes"].([]any)
	if !ok {
		return strings.TrimSpace(appID), nil, false
	}
	scopes = make(map[string]bool, len(rawList))
	for _, entry := range rawList {
		if s, ok := entry.(string); ok {
			s = strings.TrimSpace(s)
			if s != "" {
				scopes[s] = true
			}
		}
	}
	return strings.TrimSpace(appID), scopes, true
}

func parseFeishuOAuthPermissions(accountID, profile string, statusRaw, scopesRaw []byte) OAuthPermissionsResult {
	var parsed map[string]any
	_ = json.Unmarshal(statusRaw, &parsed)

	appID, _ := parsed["appId"].(string)
	identities, _ := parsed["identities"].(map[string]any)
	userObj, _ := identities["user"].(map[string]any)
	userAvail, _ := userObj["available"].(bool)
	scopeStr, _ := userObj["scope"].(string)

	grantedList := parseScopeList(scopeStr)
	grantedSet := make(map[string]bool, len(grantedList))
	if userAvail {
		for _, s := range grantedList {
			grantedSet[s] = true
		}
	}

	_, appEnabledSet, appKnown := parseFeishuAppScopes(scopesRaw)
	catalog := loadFeishuPermissionCatalog()
	groups := make([]OAuthPermissionGroup, 0, len(catalog.Groups))

	for _, cg := range catalog.Groups {
		items := make([]OAuthPermissionScope, 0, len(cg.Items))
		grantedCount := 0
		allAppEnabled := true
		for _, ci := range cg.Items {
			granted := userAvail && (hasFeishuScope(grantedSet, ci.Scope) || (ci.Scope == "offline_access" && len(grantedSet) > 0))
			if granted {
				grantedCount++
			}
			var appEnabled *bool
			if appKnown {
				enabled := ci.Scope == "offline_access" || hasFeishuScope(appEnabledSet, ci.Scope)
				appEnabled = &enabled
				if !enabled {
					allAppEnabled = false
				}
			}
			items = append(items, OAuthPermissionScope{
				Scope:      ci.Scope,
				Name:       ci.Name,
				Default:    ci.Default,
				Granted:    granted,
				AppEnabled: appEnabled,
			})
		}
		ready := userAvail && grantedCount == len(cg.Items)
		if cg.ID == "messages_send" && userAvail && hasFeishuScope(grantedSet, "im:message.send_as_user") {
			ready = true
			if appKnown {
				ready = hasFeishuScope(appEnabledSet, "im:message.send_as_user")
			}
		} else if appKnown && !allAppEnabled {
			ready = false
		}
		groups = append(groups, OAuthPermissionGroup{
			ID:          cg.ID,
			Name:        cg.Name,
			Description: cg.Description,
			Tier:        cg.Tier,
			Ready:       ready,
			Granted:     grantedCount,
			Total:       len(cg.Items),
			Scopes:      items,
		})
	}

	defaultScopes := append([]string(nil), catalog.DefaultScopes...)
	return OAuthPermissionsResult{
		AccountID:     accountID,
		Platform:      "feishu",
		Profile:       profile,
		AppConfigured: strings.TrimSpace(appID) != "",
		UserAvailable: userAvail,
		GrantedScopes: grantedList,
		DefaultScopes: defaultScopes,
		Groups:        groups,
	}
}

func checkFeishuAppMissingScopes(acc ConnectorAccount, bin, profile string, requestedScopes []string) (appID, brand string, missing []string, known bool) {
	if len(requestedScopes) == 0 {
		return "", "", nil, false
	}
	statusRaw, _ := runFeishuCLIJSON(acc, bin, []string{"auth", "status", "--json", "--profile", profile}, 8*time.Second)
	var status map[string]any
	if json.Unmarshal(statusRaw, &status) == nil {
		appID = strings.TrimSpace(anyString(status["appId"]))
		brand = strings.TrimSpace(anyString(status["brand"]))
	}
	if appID == "" {
		return "", brand, nil, false
	}
	scopesRaw, err := runFeishuCLIJSON(acc, bin, []string{"auth", "scopes", "--json", "--profile", profile}, 8*time.Second)
	if err != nil && len(scopesRaw) == 0 {
		return appID, brand, nil, false
	}
	scopeAppID, appEnabledSet, ok := parseFeishuAppScopes(scopesRaw)
	if !ok {
		return appID, brand, nil, false
	}
	if scopeAppID != "" {
		appID = scopeAppID
	}
	return appID, brand, missingFeishuScopes(requestedScopes, appEnabledSet), true
}
