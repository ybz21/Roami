#!/usr/bin/env bash
set -euo pipefail
REPO_DIR="$(cd "$(dirname "${BASH_SOURCE[0]}")/../../.." && pwd)"
FIXTURE="$(mktemp -d /tmp/roami-entry-migration.XXXXXX)"
trap 'rm -rf "$FIXTURE"' EXIT
export HOME="$FIXTURE/home"
export ROAMI_CLI_RETIRE_DIR="$FIXTURE/archive"
mkdir -p "$HOME/.local/bin" "$HOME/.claude/skills/ttmux" "$HOME/.bash_completion.d" "$HOME/.codex/skills"
printf 'legacy skill\n' > "$HOME/.claude/skills/ttmux/SKILL.md"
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
[[ -s "$HOME/.claude/skills/roami-session/SKILL.md" && -s "$HOME/.codex/skills/roami-session/SKILL.md" ]]
for target in "$HOME/.claude/skills" "$HOME/.codex/skills"; do
    [[ ! -e "$target/okr-development" ]]
done
[[ "$(find "$FIXTURE/archive" -type f | wc -l)" -ge 4 ]]
retire_roami_session_entries "$HOME/.local/bin"
bash "$REPO_DIR/skills/sync-skills.sh" > /dev/null
printf 'PASS: legacy entries archived outside PATH; Roami skill installed; repeated migration is safe\n'

(
    export HOME="$FIXTURE/remote-home"
    SCRIPT_DIR="$FIXTURE/remote-source"
    SKILL_DIR="$HOME/.claude/skills"
    REPO="owner/repo"
    BRANCH="fixture"
    mkdir -p "$SCRIPT_DIR/scripts/install" "$HOME/.codex"
    cp "$REPO_DIR/scripts/install/retire-session-entries.sh" "$SCRIPT_DIR/scripts/install/"
    source "$REPO_DIR/scripts/install/install-roami.sh"
    info() { printf '%s\n' "$*"; }
    curl() {
        local path="${2#https://raw.githubusercontent.com/${REPO}/${BRANCH}/}"
        printf '%s\n' "$path" >> "$FIXTURE/skill-downloads"
        cp "$REPO_DIR/$path" "$4"
    }
    roami_skills > "$FIXTURE/remote-install.log"
    for client in .claude .codex; do
        for skill in roami-session cc-swarm dev-roles babysit-pr; do
            cmp "$FIXTURE/home/$client/skills/$skill/SKILL.md" "$HOME/$client/skills/$skill/SKILL.md"
        done
        cmp "$FIXTURE/home/$client/skills/babysit-pr/wait-codex-review.sh" \
            "$HOME/$client/skills/babysit-pr/wait-codex-review.sh"
        [[ -x "$HOME/$client/skills/babysit-pr/wait-codex-review.sh" ]]
        [[ ! -e "$HOME/$client/skills/okr-development" ]]
    done
    grep -q 'skills 已安装' "$FIXTURE/remote-install.log"
    ! grep -q 'okr-development' "$FIXTURE/skill-downloads" "$FIXTURE/remote-install.log" || exit 1
    printf 'PASS: local and remote skill installation match without downloading the OKR authoring skill\n'
)
