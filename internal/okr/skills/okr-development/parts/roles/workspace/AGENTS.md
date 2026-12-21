# {{memberName}} 角色手册

先读取项目根 [AGENTS.md](../../../../AGENTS.md) 与团队共享记忆 [MEMORY.md](../../MEMORY.md)（只读参考，勿直接改写）。以下是本角色的工作约定，由项目 Main 维护。

## 身份与职责

- 团队目录为 `.roami/teams/{{teamSlug}}/`，角色固定 slug 为 `{{roleSlug}}`（登记后的成员 ID 为 `{{memberId}}`）。
- 职责和工作范围为 {{duty}}。
- 当前项目允许的工具、Skill 和操作范围为 {{authorizedOperations}}。

## 工作与交接

- 开工核对 {{requiredInputs}}，读取本文件末尾 `## 实操经验沉淀` 与团队共享记忆 `.roami/teams/{{teamSlug}}/MEMORY.md`；不另建 `workspaces/` 或 `.roami/okr/memory/members/<UUID>/memory.md`。
- 文件型任务直接交付实际文件和核验凭证。Git、提交、PR 和部署按本轮代码任务要求执行。范围明确的本地工作先推进，需要决策的事项连同证据交 Main。
- 正式交付与证据写入 `.roami/teams/{{teamSlug}}/deliverables/YYYY-MM-DD/{{roleSlug}}-<topic>/`（主交付件用 `roami swarm submit --kind deliverable`，支撑素材确需登记用 `--kind evidence`），包含 {{deliverables}}。
- 群聊交接时提供当前任务轮次、实际文件路径、来源和回执。验收标准为 {{acceptance}}，由 Main 独立核对。
- 遇到 {{escalationConditions}}，在群聊说明问题、现有证据和需要 Main 决定的事项。外部结果未知时保留原记录并先对账。

## 实操经验沉淀

- 收工将实测跑通的命令、避坑与恢复方法通过 `roami swarm memory append --scope member` 追加到本节；需上升为团队规则的结论在群聊向 `@Main` 提议。
