# Skills 目录

| 归属 | 入口 | 使用方式 |
| --- | --- | --- |
| 核心宿主与团队 | [roami-session](roami-session/SKILL.md)、[cc-swarm](cc-swarm/SKILL.md) | 会话操作与团队协作 |
| 仓库研发 | [babysit-pr](dev/babysit-pr/SKILL.md)、[dev-roles](dev/dev-roles/SKILL.md) | Roami 仓库的 PR 评审与研发分工 |
| 可选领域 | [market-series-report](catalog/market-series-report/SKILL.md)、[presentation-design](catalog/presentation-design/SKILL.md)、[presentation-edit](catalog/presentation-edit/SKILL.md)、[tabular-analysis](catalog/tabular-analysis/SKILL.md)、[video-assembly](catalog/video-assembly/SKILL.md) | 按项目需要单独导入 |
| OKR 扩展 | [okr-development](../internal/okr/skills/okr-development/SKILL.md) | 随产品 wheel 提供，项目模板由 [Go 嵌入包](../internal/okr/skills/okr_template.go) 共用 |

[sync-skills.sh](sync-skills.sh) 将核心与仓库研发 Skill 同步到 Claude Code 技能目录，以及已配置的 Codex 技能目录。产品 wheel 将 OKR Skill 打包到 `roami_okr/skills/okr-development/`，由 OKR 应用加载。[Agent runtime 内置 Skill](../agent-runtime/src/roami_agent/skills/) 随运行时打包。
