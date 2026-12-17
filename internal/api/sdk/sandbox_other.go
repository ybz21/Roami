//go:build !linux

package sdkapi

import "github.com/ybz21/Roami/internal/sdk"

type sandboxSpec struct {
	Owner         sdk.Principal
	DataDir       string
	AgentKind     string
	Workdir       string
	ReadOnly      bool
	Folders       []sdk.FolderMount
	OverlayDir    string
	AgentStateDir string
	Exe           string
	Args          []string
	Env           []string
}

func shouldSandboxSDKProcess(sdk.Principal, sdk.Policy) bool {
	return false
}

func wrapWithSandbox(spec sandboxSpec) (string, []string, []string, bool) {
	return spec.Exe, spec.Args, spec.Env, false
}
