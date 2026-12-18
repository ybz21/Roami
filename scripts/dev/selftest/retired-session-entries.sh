#!/usr/bin/env bash
set -euo pipefail
REPO_DIR="$(cd "$(dirname "${BASH_SOURCE[0]}")/../../.." && pwd)"
FIXTURE="$(mktemp -d /tmp/roami-entry-migration.XXXXXX)"
trap 'rm -rf "$FIXTURE"' EXIT
export HOME="$FIXTURE/home"
export ROAMI_CLI_RETIRE_DIR="$FIXTURE/archive"
unset CLAUDE_CONFIG_DIR CODEX_HOME XDG_CONFIG_HOME PI_CODING_AGENT_DIR MINIMAX_DATA_DIR
mkdir -p "$HOME/.local/bin" "$HOME/.claude/skills/ttmux" "$HOME/.claude/skills/roami-session" "$HOME/.claude/skills/cc-swarm" "$HOME/.bash_completion.d" "$HOME/.codex/skills" "$HOME/.gemini" "$HOME/.config/opencode" "$HOME/.pi/agent" "$HOME/.minimax"
printf 'legacy skill\n' > "$HOME/.claude/skills/ttmux/SKILL.md"
printf 'legacy roami-session\n' > "$HOME/.claude/skills/roami-session/SKILL.md"
printf 'legacy cc-swarm\n' > "$HOME/.claude/skills/cc-swarm/SKILL.md"
printf 'old shell implementation\n' > "$HOME/.local/bin/ttmux.bash-backup"
printf 'old poke\n' > "$HOME/.local/bin/ttmux-poke"
printf 'old completion\n' > "$HOME/.bash_completion.d/ttmux"
ln -s roami "$HOME/.local/bin/ttmux"
source "$REPO_DIR/scripts/install/retire-session-entries.sh"
retire_roami_session_entries "$HOME/.local/bin"
bash "$REPO_DIR/skills/sync-skills.sh" > /dev/null
[[ ! -e "$HOME/.local/bin/ttmux" && ! -L "$HOME/.local/bin/ttmux" ]]
[[ ! -e "$HOME/.local/bin/ttmux.bash-backup" && ! -e "$HOME/.local/bin/ttmux-poke" ]]
[[ ! -e "$HOME/.bash_completion.d/ttmux" && ! -e "$HOME/.claude/skills/ttmux" ]]
[[ ! -e "$HOME/.claude/skills/roami-session" && ! -e "$HOME/.claude/skills/cc-swarm" ]]
for target in \
    "$HOME/.claude/skills" \
    "$HOME/.agents/skills" \
    "$HOME/.codex/skills" \
    "$HOME/.gemini/config/skills" \
    "$HOME/.config/opencode/skills" \
    "$HOME/.pi/agent/skills" \
    "$HOME/.minimax/skills"; do
    [[ -s "$target/roami/SKILL.md" && -s "$target/roami/references/swarm.md" && -s "$target/roami/references/projects-sessions.md" ]]
    [[ ! -e "$target/roami-session" && ! -e "$target/cc-swarm" && ! -e "$target/okr-development" ]]
done
[[ "$(find "$FIXTURE/archive" -type f | wc -l)" -ge 6 ]]
retire_roami_session_entries "$HOME/.local/bin"
bash "$REPO_DIR/skills/sync-skills.sh" > /dev/null
printf 'PASS: legacy entries archived outside PATH; unified roami skill installed to all agents; repeated migration is safe\n'

(
    export HOME="$FIXTURE/remote-home"
    SCRIPT_DIR="$FIXTURE/remote-source"
    SKILL_DIR="$HOME/.claude/skills"
    REPO="owner/repo"
    BRANCH="fixture"
    mkdir -p "$SCRIPT_DIR/scripts/install" "$HOME/.codex" "$HOME/.gemini" "$HOME/.config/opencode" "$HOME/.pi/agent" "$HOME/.minimax"
    cp "$REPO_DIR/scripts/install/retire-session-entries.sh" "$SCRIPT_DIR/scripts/install/"
    source "$REPO_DIR/scripts/install/install-roami.sh"
    info() { printf '%s\n' "$*"; }
    curl() {
        local path="${2#https://raw.githubusercontent.com/${REPO}/${BRANCH}/}"
        printf '%s\n' "$path" >> "$FIXTURE/skill-downloads"
        cp "$REPO_DIR/$path" "$4"
    }
    roami_skills > "$FIXTURE/remote-install.log"
    for rel in .claude/skills .agents/skills .codex/skills .gemini/config/skills .config/opencode/skills .pi/agent/skills .minimax/skills; do
        for skill in roami dev-roles babysit-pr; do
            cmp "$FIXTURE/home/$rel/$skill/SKILL.md" "$HOME/$rel/$skill/SKILL.md"
        done
        cmp "$FIXTURE/home/$rel/babysit-pr/wait-codex-review.sh" \
            "$HOME/$rel/babysit-pr/wait-codex-review.sh"
        [[ -x "$HOME/$rel/babysit-pr/wait-codex-review.sh" ]]
        [[ ! -e "$HOME/$rel/roami-session" && ! -e "$HOME/$rel/cc-swarm" && ! -e "$HOME/$rel/okr-development" ]]
    done
    grep -q 'skills 已安装' "$FIXTURE/remote-install.log"
    ! grep -q 'okr-development' "$FIXTURE/skill-downloads" "$FIXTURE/remote-install.log" || exit 1
    printf 'PASS: local and remote skill installation match without downloading the OKR authoring skill\n'
)
