# scripts/install/install-roami.sh — [1/3] Roami CLI 二进制 + skills + Tab 补全。
# 依赖：lib/common, lib/platform, lib/github；编排器导出 GO_SRC/SKILL_DIR/INSTALL_DIR/REPO/BRANCH。
# shellcheck shell=bash

source "${SCRIPT_DIR}/scripts/install/retire-session-entries.sh"

roami_bin() {
    mkdir -p "$INSTALL_DIR"
    if [[ -f "${GO_SRC}/go.mod" ]]; then
        (cd "$GO_SRC" && CGO_ENABLED=0 go build -o "${INSTALL_DIR}/roami.next" ./cmd/roami &&
            CGO_ENABLED=0 go build -o "${INSTALL_DIR}/roami-term.next" ./cmd/roami-term)
        mv -f "${INSTALL_DIR}/roami-term.next" "${INSTALL_DIR}/roami-term"
        mv -f "${INSTALL_DIR}/roami.next" "${INSTALL_DIR}/roami"
    else
        if [[ ! -x "${INSTALL_DIR}/roami-term" ]]; then
            if ! download_asset roami-term.next "roami-term-$(release_target)"; then
                rm -f "${INSTALL_DIR}/roami-term.next"
                die "无法下载原生终端宿主 roami-term"
            fi
            chmod +x "${INSTALL_DIR}/roami-term.next"
            mv -f "${INSTALL_DIR}/roami-term.next" "${INSTALL_DIR}/roami-term"
        fi
        if [[ ! -x "${INSTALL_DIR}/roami" ]]; then
            download_asset roami "roami-$(release_target)" || die "Roami download failed"
            chmod +x "${INSTALL_DIR}/roami"
        fi
    fi
    retire_roami_session_entries "$INSTALL_DIR"
    ln -sf roami "${INSTALL_DIR}/roam"
}

roami_skills() {
    mkdir -p "$SKILL_DIR"
    if [[ -f "${SCRIPT_DIR}/skills/sync-skills.sh" ]]; then
        # 本地安装：复用 skills/sync-skills.sh（与开发模式 start.sh --dev 同一套合并逻辑）
        bash "${SCRIPT_DIR}/skills/sync-skills.sh" "$SKILL_DIR" >/dev/null && info "skills 已安装 (roami, swarm, okr-dashboard, roami-world-mayor, dev-roles, babysit-pr)"
        return 0
    fi
    # curl|bash 无本地文件：从 GitHub 下载合并。
    # 技能须为目录形式 <名>/SKILL.md（扁平 <名>.md 不被 Claude Code v2.1+ 识别）。
    # 目标：Claude + 通用 ~/.agents/skills + 已检测到的 Codex/Antigravity/OpenCode/Pi/mcode。
    local SKILL_TARGETS=()
    _add_skill_target() {
        local dir="$1" existing
        [[ -n "$dir" ]] || return 0
        for existing in "${SKILL_TARGETS[@]+"${SKILL_TARGETS[@]}"}"; do
            [[ "$existing" == "$dir" ]] && return 0
        done
        SKILL_TARGETS+=("$dir")
    }
    _add_skill_target "$SKILL_DIR"
    _add_skill_target "${HOME}/.agents/skills"
    local codex_base="${CODEX_HOME:-${HOME}/.codex}"
    [[ -d "$codex_base" ]] && _add_skill_target "${codex_base}/skills"
    [[ -d "${HOME}/.gemini" ]] && _add_skill_target "${HOME}/.gemini/config/skills"
    local opencode_base="${XDG_CONFIG_HOME:-${HOME}/.config}/opencode"
    if [[ -d "$opencode_base" || -d "${HOME}/.opencode" ]]; then
        _add_skill_target "${opencode_base}/skills"
    fi
    local pi_base="${PI_CODING_AGENT_DIR:-${HOME}/.pi/agent}"
    [[ -d "$pi_base" ]] && _add_skill_target "${pi_base}/skills"
    local mcode_base="${MINIMAX_DATA_DIR:-${HOME}/.minimax}"
    [[ -d "$mcode_base" ]] && _add_skill_target "${mcode_base}/skills"

    local local_tmp; local_tmp=$(mktemp -d); local all_ok=true
    curl -fsSL "https://raw.githubusercontent.com/${REPO}/${BRANCH}/skills/roami/SKILL.md" \
        -o "${local_tmp}/roami.md" 2>/dev/null || all_ok=false
    mkdir -p "${local_tmp}/roami-refs"
    local ref
    for ref in orchestration-review projects-sessions swarm agent-tasks capabilities node-operations; do
        $all_ok || break
        curl -fsSL "https://raw.githubusercontent.com/${REPO}/${BRANCH}/skills/roami/references/${ref}.md" \
            -o "${local_tmp}/roami-refs/${ref}.md" 2>/dev/null || { all_ok=false; break; }
    done
    curl -fsSL "https://raw.githubusercontent.com/${REPO}/${BRANCH}/skills/swarm/SKILL.md" \
        -o "${local_tmp}/swarm.md" 2>/dev/null || all_ok=false
    curl -fsSL "https://raw.githubusercontent.com/${REPO}/${BRANCH}/skills/roami-world-mayor/SKILL.md" \
        -o "${local_tmp}/roami-world-mayor.md" 2>/dev/null || all_ok=false
    curl -fsSL "https://raw.githubusercontent.com/${REPO}/${BRANCH}/skills/dev/dev-roles/SKILL.md" \
        -o "${local_tmp}/dev-roles.md" 2>/dev/null || all_ok=false
    curl -fsSL "https://raw.githubusercontent.com/${REPO}/${BRANCH}/skills/dev/babysit-pr/SKILL.md" \
        -o "${local_tmp}/babysit-pr.md" 2>/dev/null || all_ok=false
    curl -fsSL "https://raw.githubusercontent.com/${REPO}/${BRANCH}/skills/dev/babysit-pr/wait-codex-review.sh" \
        -o "${local_tmp}/wait-codex-review.sh" 2>/dev/null || all_ok=false
    local d
    # dev-roles 各角色子文档（顺序与 skills/sync-skills.sh 的 DEV_ROLES_DOCS 保持一致）
    for d in plaza board chrome pm architect frontend backend fullstack qa designer reviewer devops docs; do
        $all_ok || break
        curl -fsSL "https://raw.githubusercontent.com/${REPO}/${BRANCH}/skills/dev/dev-roles/docs/${d}.md" \
            -o "${local_tmp}/dr-${d}.md" 2>/dev/null || { all_ok=false; break; }
        printf '\n\n' >> "${local_tmp}/dev-roles.md"
        cat "${local_tmp}/dr-${d}.md" >> "${local_tmp}/dev-roles.md"
    done
    if $all_ok; then
        local sd
        for sd in "${SKILL_TARGETS[@]}"; do
            mkdir -p "$sd"
            mkdir -p "${sd}/roami/references" "${sd}/swarm" "${sd}/roami-world-mayor" "${sd}/dev-roles" "${sd}/babysit-pr"
            retire_roami_session_skill "$sd"
            cp "${local_tmp}/roami.md" "${sd}/roami/SKILL.md"
            cp "${local_tmp}/roami-refs/"*.md "${sd}/roami/references/"
            cp "${local_tmp}/swarm.md" "${sd}/swarm/SKILL.md"
            cp "${local_tmp}/roami-world-mayor.md" "${sd}/roami-world-mayor/SKILL.md"
            cp "${local_tmp}/dev-roles.md" "${sd}/dev-roles/SKILL.md"
            cp "${local_tmp}/babysit-pr.md" "${sd}/babysit-pr/SKILL.md"
            cp "${local_tmp}/wait-codex-review.sh" "${sd}/babysit-pr/wait-codex-review.sh"
            chmod +x "${sd}/babysit-pr/wait-codex-review.sh"
        done
        info "skills 已安装 (roami, swarm, roami-world-mayor, dev-roles, babysit-pr)"
    fi
    rm -rf "$local_tmp"
}

roami_completion() {
    step "安装 Tab 补全..."
    mkdir -p "${HOME}/.local/share/bash-completion/completions"
    "${INSTALL_DIR}/roami" completion > "${HOME}/.local/share/bash-completion/completions/roami"
    "${INSTALL_DIR}/roami" session completion
}

module_roami() {
    head2 "[1/3] 部署 Roami"
    roami_bin
    roami_skills
    roami_completion
}
