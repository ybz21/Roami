package terminal

import (
	"slices"
	"testing"
)

func TestMergeEnv(t *testing.T) {
	config := []string{
		"HOME=/home/user", "PATH=/usr/bin", "LANG=en_US.UTF-8", "CODEX_HOME=/profile/codex",
		"CLAUDE_CONFIG_DIR=/profile/claude", "OPENAI_BASE_URL=https://example.com/openai",
		"ANTHROPIC_BASE_URL=https://example.com/anthropic",
	}
	polluted := slices.Concat(config, []string{
		"TMUX=old", "TMUX_PANE=old",
		"NO_COLOR=1", "TTMUX_NO_COLOR=1", "CI=1", "CODEX_CI=1", "COLORTERM=", "FORCE_COLOR=0", "FORCE_COLOR=false", "CLICOLOR=0",
		"CODEX_SESSION_ID=old", "CODEX_THREAD_ID=old", "CODEX_TOOL_CALL_ID=old", "CODEX_MANAGED_BY_NPM=1",
		"CODEX_MANAGED_PACKAGE_ROOT=/old", "CODEX_VERSION=old", "CODEX_APPLY_PATCH_PRESERVE_LINE_ENDINGS=1",
		"CODEX_SANDBOX=old", "CLAUDECODE=1", "CLAUDE_CODE_ENTRYPOINT=old", "ROAMI_SESSION=old", "ROAMI_PANE=p-old",
		"ROAMI_TERM_BIN=/old/release/roami-term", "ROAMI_SESSIOND_BIN=/old/release/roami-sessiond",
		"ROAMI_SESSION_LABEL=old", "ROAMI_AGENT_KIND=old", "ROAMI_AGENT_CALLER_ROLE=main", "ROAMI_SWARM_ID=old", "ROAMI_MEMBER_ID=old",
	})
	defaults := []string{"TERM=xterm-256color", "COLORTERM=truecolor"}
	overrides := []string{"NO_COLOR=1", "TERM=vt100", "COLORTERM=", "ROAMI_SESSION=new", "ROAMI_PANE=p-new"}
	valid := []string{"TERM=screen-256color", "COLORTERM=24bit"}
	for _, tc := range []struct {
		name              string
		base, extra, want []string
	}{
		{"dumb TERM", slices.Concat(polluted, []string{"TERM=dumb"}), nil, slices.Concat(config, defaults)},
		{"empty TERM", slices.Concat(polluted, []string{"TERM="}), nil, slices.Concat(config, defaults)},
		{"missing capabilities", config, nil, slices.Concat(config, defaults)},
		{"inherited capabilities", slices.Concat(config, valid), nil, slices.Concat(config, valid)},
		{"positive color flags", []string{"FORCE_COLOR=1", "CLICOLOR=1"}, nil, slices.Concat(defaults, []string{"FORCE_COLOR=1", "CLICOLOR=1"})},
		{"explicit overrides", slices.Concat(polluted, valid), overrides, slices.Concat(config, overrides)},
		{"empty explicit COLORTERM", polluted, []string{"TERM=vt100", "COLORTERM="}, slices.Concat(config, []string{"TERM=vt100", "COLORTERM="})},
	} {
		t.Run(tc.name, func(t *testing.T) {
			got, want := slices.Sorted(slices.Values(mergeEnv(tc.base, tc.extra))), slices.Sorted(slices.Values(tc.want))
			if !slices.Equal(got, want) {
				t.Fatalf("mergeEnv = %q, want %q", got, want)
			}
		})
	}
}
