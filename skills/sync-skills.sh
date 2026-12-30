#!/usr/bin/env bash
#
# skills/sync-skills.sh — 把仓库 skills/ 安装到通用目录与各家 Agent 技能目录。
#
# 单一真源：install.sh(本地分支) 与 start.sh --dev(开发模式) 共用这套合并逻辑，
# 避免两处重复。curl|bash 安装(无本地文件)时 install.sh 走自己的 GitHub 下载分支。
#
#   用法: bash skills/sync-skills.sh [Claude技能目录]   # 默认 ${CLAUDE_CONFIG_DIR:-~/.claude}/skills
#   同时始终同步到 ~/.agents/skills（Antigravity / Codex / Pi / OpenCode / mcode 等通用标准目录），
#   以及已检测到的 Codex / Antigravity (~/.gemini) / OpenCode / Pi / MiniMax Code 目录。
#
set -euo pipefail

SRC="$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)"   # 仓库 skills/ 目录
DEST="${1:-${CLAUDE_CONFIG_DIR:-${HOME}/.claude}/skills}"
source "${SRC}/../scripts/install/retire-session-entries.sh"

# 目标技能目录去重追加。各家 Agent 均采用目录形式 <名>/SKILL.md，
# 扁平 <名>.md 不被 Claude Code v2.1+ 识别（会报「Unknown command: /<名>」）。
TARGETS=()
add_target() {
    local dir="$1" existing
    [[ -n "$dir" ]] || return 0
    for existing in "${TARGETS[@]+"${TARGETS[@]}"}"; do
        [[ "$existing" == "$dir" ]] && return 0
    done
    TARGETS+=("$dir")
}

add_target "$DEST"
add_target "${HOME}/.agents/skills"

CODEX_BASE="${CODEX_HOME:-${HOME}/.codex}"
[[ -d "$CODEX_BASE" ]] && add_target "${CODEX_BASE}/skills"

[[ -d "${HOME}/.gemini" ]] && add_target "${HOME}/.gemini/config/skills"

OPENCODE_BASE="${XDG_CONFIG_HOME:-${HOME}/.config}/opencode"
if [[ -d "$OPENCODE_BASE" || -d "${HOME}/.opencode" ]]; then
    add_target "${OPENCODE_BASE}/skills"
fi

PI_BASE="${PI_CODING_AGENT_DIR:-${HOME}/.pi/agent}"
[[ -d "$PI_BASE" ]] && add_target "${PI_BASE}/skills"

MCODE_BASE="${MINIMAX_DATA_DIR:-${HOME}/.minimax}"
[[ -d "$MCODE_BASE" ]] && add_target "${MCODE_BASE}/skills"

# 子文档拼接顺序；与 scripts/install/install-roami.sh 的 GitHub 下载分支保持一致。
DEV_ROLES_DOCS="plaza board chrome pm architect frontend backend fullstack qa designer reviewer devops docs"

# 把一个 skill 的 SKILL.md + docs/<doc>.md 合并到 $1（输出文件）。
merge_skill() {  # <out> <skill名> <doc顺序…>
    local out="$1" name="$2"; shift 2
    [[ -f "${SRC}/${name}/SKILL.md" ]] || return 0
    cat "${SRC}/${name}/SKILL.md" > "$out"
    local doc f
    for doc in "$@"; do
        f="${SRC}/${name}/docs/${doc}.md"; [[ -f "$f" ]] || f="${SRC}/${name}/${doc}.md"
        [[ -f "$f" ]] && { printf '\n\n' >> "$out"; cat "$f" >> "$out"; }
    done
}

# dev-roles：SKILL.md + docs/*.md 先合并到临时文件，再分发到各目标。
tmp_dr="$(mktemp)"; merge_skill "$tmp_dr" dev/dev-roles $DEV_ROLES_DOCS

for d in "${TARGETS[@]}"; do
    mkdir -p "$d"
    # roami skill：核心 CLI、会话派活与团队协作（完整包：SKILL.md + references/*.md）
    if [[ -f "${SRC}/roami/SKILL.md" ]]; then
        mkdir -p "${d}/roami"
        cp "${SRC}/roami/SKILL.md" "${d}/roami/SKILL.md"
        if [[ -d "${SRC}/roami/references" ]]; then
            mkdir -p "${d}/roami/references"
            cp "${SRC}/roami/references/"*.md "${d}/roami/references/"
        fi
    fi
    retire_roami_session_skill "$d"
    # swarm skill：单文件（Swarm v2 0→1 搭建、1→N 调整与日常协作）
    if [[ -f "${SRC}/swarm/SKILL.md" ]]; then
        mkdir -p "${d}/swarm"
        cp "${SRC}/swarm/SKILL.md" "${d}/swarm/SKILL.md"
    fi
    # okr-dashboard skill：单文件（OKR 数据看板读写与校验）
    if [[ -f "${SRC}/okr-dashboard/SKILL.md" ]]; then
        mkdir -p "${d}/okr-dashboard"
        cp "${SRC}/okr-dashboard/SKILL.md" "${d}/okr-dashboard/SKILL.md"
    fi
    # roami-world-mayor skill：单文件（Roami World 3D 城市 AI 市长审美规划）
    if [[ -f "${SRC}/roami-world-mayor/SKILL.md" ]]; then
        mkdir -p "${d}/roami-world-mayor"
        cp "${SRC}/roami-world-mayor/SKILL.md" "${d}/roami-world-mayor/SKILL.md"
    fi
    # dev-roles skill（SKILL.md + 各角色子文档合并；供 swarm leader 拆班子）
    if [[ -s "$tmp_dr" ]]; then
        mkdir -p "${d}/dev-roles"
        cp "$tmp_dr" "${d}/dev-roles/SKILL.md"
    fi
    # babysit-pr skill：SKILL.md + 同目录脚本 wait-codex-review.sh 一并拷贝
    if [[ -f "${SRC}/dev/babysit-pr/SKILL.md" ]]; then
        mkdir -p "${d}/babysit-pr"
        cp "${SRC}/dev/babysit-pr/SKILL.md" "${d}/babysit-pr/SKILL.md"
        cp "${SRC}/dev/babysit-pr/wait-codex-review.sh" "${d}/babysit-pr/wait-codex-review.sh"
        chmod +x "${d}/babysit-pr/wait-codex-review.sh"
    fi
    echo "✔ skills 已同步到 ${d} (roami, swarm, okr-dashboard, roami-world-mayor, dev-roles, babysit-pr)"
done
rm -f "$tmp_dr"
