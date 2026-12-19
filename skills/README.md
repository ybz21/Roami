# Skills 目录

| 归属 | 入口 | 使用方式 |
| --- | --- | --- |
| 核心宿主与团队 | [roami](roami/SKILL.md)、[swarm](swarm/SKILL.md)、[okr-dashboard](okr-dashboard/SKILL.md) | Roami CLI 使用、会话派活、Swarm v2 团队搭建与协作、OKR 数据看板读写 |
| 仓库研发 | [babysit-pr](dev/babysit-pr/SKILL.md)、[dev-roles](dev/dev-roles/SKILL.md) | Roami 仓库的 PR 评审与研发分工 |
| 可选领域 | [market-series-report](catalog/market-series-report/SKILL.md)、[presentation-design](catalog/presentation-design/SKILL.md)、[presentation-edit](catalog/presentation-edit/SKILL.md)、[tabular-analysis](catalog/tabular-analysis/SKILL.md)、[video-assembly](catalog/video-assembly/SKILL.md) | 按项目需要单独导入 |
| OKR 扩展 | [okr-development](../internal/okr/skills/okr-development/SKILL.md) | 随产品 wheel 提供，项目模板由 [Go 嵌入包](../internal/okr/skills/okr_template.go) 共用 |

[sync-skills.sh](sync-skills.sh) 将核心与仓库研发 Skill 同步到本机通用技能目录（`~/.agents/skills`）及已安装的各家 Agent（Claude Code、Codex、Antigravity、OpenCode、Pi、MiniMax Code）。内置核心 Skill 同时打入 `roami` 二进制（[internal/cli/skill/builtin/](../internal/cli/skill/builtin/)），任何环境都可直接运行 `roami skill install` 安装到各家 Agent。产品 wheel 将 OKR Skill 打包到 `roami_okr/skills/okr-development/`，由 OKR 应用加载。[Agent runtime 内置 Skill](../agent-runtime/src/roami_agent/skills/) 随运行时打包。
