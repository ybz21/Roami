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
        bash "${SCRIPT_DIR}/skills/sync-skills.sh" "$SKILL_DIR" >/dev/null && info "skills 已安装 (roami-session, cc-swarm, dev-roles, babysit-pr, okr-development)"
        return 0
    fi
    # curl|bash 无本地文件：从 GitHub 下载合并。
    # 技能须为目录形式 <名>/SKILL.md（扁平 <名>.md 不被 Claude Code v2.1+ 识别）。
    # 目标：Claude + (存在则) Codex —— codex 成员/指挥也能用。
    local SKILL_TARGETS=("$SKILL_DIR")
    [[ -d "${HOME}/.codex" ]] && SKILL_TARGETS+=("${HOME}/.codex/skills")

    local local_tmp; local_tmp=$(mktemp -d); local all_ok=true
    curl -fsSL "https://raw.githubusercontent.com/${REPO}/${BRANCH}/skills/roami-session/SKILL.md" \
        -o "${local_tmp}/roami-session.md" 2>/dev/null || all_ok=false
    curl -fsSL "https://raw.githubusercontent.com/${REPO}/${BRANCH}/skills/cc-swarm/SKILL.md" \
        -o "${local_tmp}/cc-swarm.md" 2>/dev/null || all_ok=false
    curl -fsSL "https://raw.githubusercontent.com/${REPO}/${BRANCH}/skills/dev-roles/SKILL.md" \
        -o "${local_tmp}/dev-roles.md" 2>/dev/null || all_ok=false
    curl -fsSL "https://raw.githubusercontent.com/${REPO}/${BRANCH}/skills/babysit-pr/SKILL.md" \
        -o "${local_tmp}/babysit-pr.md" 2>/dev/null || all_ok=false
    curl -fsSL "https://raw.githubusercontent.com/${REPO}/${BRANCH}/skills/babysit-pr/wait-codex-review.sh" \
        -o "${local_tmp}/wait-codex-review.sh" 2>/dev/null || all_ok=false
    mkdir -p "${local_tmp}/okr-development"
    curl -fsSL "https://raw.githubusercontent.com/${REPO}/${BRANCH}/skills/okr-development/package.files" \
        -o "${local_tmp}/okr-development/package.files" 2>/dev/null || all_ok=false
    if $all_ok; then
        local expected resource extra actual
        while read -r expected resource extra; do
            if [[ ! "$expected" =~ ^[0-9a-f]{64}$ || ! "$resource" =~ ^[A-Za-z0-9_./-]+$ || "$resource" == /* || "$resource" == *..* || -n "$extra" ]]; then
                all_ok=false; break
            fi
            mkdir -p "${local_tmp}/okr-development/$(dirname "$resource")"
            curl -fsSL "https://raw.githubusercontent.com/${REPO}/${BRANCH}/skills/okr-development/${resource}" \
                -o "${local_tmp}/okr-development/${resource}" 2>/dev/null || { all_ok=false; break; }
            if command -v sha256sum >/dev/null 2>&1; then
                actual="$(sha256sum "${local_tmp}/okr-development/${resource}")"
            else
                actual="$(shasum -a 256 "${local_tmp}/okr-development/${resource}")"
            fi
            [[ "${actual%% *}" == "$expected" ]] || { all_ok=false; break; }
        done < "${local_tmp}/okr-development/package.files"
        [[ -s "${local_tmp}/okr-development/SKILL.md" && -f "${local_tmp}/okr-development/assets/.roami/okr/okr.json" ]] || all_ok=false
    fi
    local d
    # dev-roles 各角色子文档（顺序与 skills/sync-skills.sh 的 DEV_ROLES_DOCS 保持一致）
    for d in plaza board chrome pm architect frontend backend fullstack qa designer reviewer devops docs; do
        $all_ok || break
        curl -fsSL "https://raw.githubusercontent.com/${REPO}/${BRANCH}/skills/dev-roles/docs/${d}.md" \
            -o "${local_tmp}/dr-${d}.md" 2>/dev/null && \
            { printf '\n\n' >> "${local_tmp}/dev-roles.md"; cat "${local_tmp}/dr-${d}.md" >> "${local_tmp}/dev-roles.md"; }
    done
    if $all_ok; then
        local sd
        for sd in "${SKILL_TARGETS[@]}"; do
            mkdir -p "$sd"
            rm -f "${sd}/cc-swarm.md"   # 清历史扁平文件
            mkdir -p "${sd}/roami-session" "${sd}/cc-swarm" "${sd}/dev-roles" "${sd}/babysit-pr"
            retire_roami_session_skill "$sd"
            cp "${local_tmp}/roami-session.md" "${sd}/roami-session/SKILL.md"
            cp "${local_tmp}/cc-swarm.md" "${sd}/cc-swarm/SKILL.md"
            cp "${local_tmp}/dev-roles.md" "${sd}/dev-roles/SKILL.md"
            cp "${local_tmp}/babysit-pr.md" "${sd}/babysit-pr/SKILL.md"
            cp "${local_tmp}/wait-codex-review.sh" "${sd}/babysit-pr/wait-codex-review.sh"
            chmod +x "${sd}/babysit-pr/wait-codex-review.sh"
            mkdir -p "${sd}/okr-development"
            cp -R "${local_tmp}/okr-development/." "${sd}/okr-development/"
        done
        info "skills 已安装 (roami-session, cc-swarm, dev-roles, babysit-pr, okr-development)"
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
