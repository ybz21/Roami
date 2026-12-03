# Skills 目录

| 分类 | Skill |
| --- | --- |
| 仓库研发流程 | [babysit-pr](babysit-pr/SKILL.md)、[dev-roles](dev-roles/SKILL.md)、[cc-swarm](cc-swarm/SKILL.md) |
| 产品随行分发 | [roami-session](roami-session/SKILL.md)、[okr-development](okr-development/SKILL.md)、[market-series-report](market-series-report/SKILL.md)、[presentation-design](presentation-design/SKILL.md)、[presentation-edit](presentation-edit/SKILL.md)、[tabular-analysis](tabular-analysis/SKILL.md)、[video-assembly](video-assembly/SKILL.md) |

仓库研发 Skill 服务于 PR 评审和开发协作。产品随行 Skill 提供 Roami 会话操作、OKR 项目和领域工作流，各自按现有渠道分发。[Agent runtime 内置 Skill](../agent-runtime/src/roami_agent/skills/) 随 Python 运行时打包，为运行时 Agent 提供基础能力，例如 Roami 操作和浏览器使用。

开发启动时，[sync-skills.sh](sync-skills.sh) 将三项研发 Skill 和 `roami-session`、`okr-development` 同步到本机 Claude Code 技能目录，以及已配置的 Codex 技能目录。[okr-template.go](okr-template.go) 将 `okr-development/assets/` 中的项目模板嵌入 Go 二进制，让 Go 的 OKR 项目初始化与 Skill 共用一份模板源。
