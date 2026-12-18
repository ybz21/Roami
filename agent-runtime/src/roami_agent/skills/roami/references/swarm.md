# 团队编排与协作（Swarm / `roami swarm`）

需要**多角色分工、上游验收通过才解锁下游、独立验收、群聊看板、定时节拍与自愈恢复**时，使用团队协作。CLI（`roami swarm`，`roami session swarm` 为同一实现）与 Web / Roami Main 共用同一服务；划分研发角色范围与验收边界时可配合 `dev-roles` Skill。

## 一、Roami Main 受管编排流程

指挥是当前绑定的 Roami Main 对话（不再启动独立 Claude 指挥；旧的 `add/adopt/done/activate`、手动移卡与广场监听已移除）。通过工具发现 `swarm_create`、`swarm_plan`、`swarm_status`、`swarm_post`、`swarm_control`、`swarm_dependencies`，使用既有受管任务执行、回报和验收：

1. **明确目标、交付物与验收标准**：用户已授权的工作直接推进。
2. **创建团队**：用 `swarm_create` 创建协作；来源绑定当前用户消息和 Main 对话。
3. **提交成员计划**：用 `swarm_plan` 提交带名称、执行器、目标和验收标准的成员项。执行器支持 `native`（别名 `roami`）以及本机已注册的 CLI 执行器（`claude`、`codex`、`antigravity`、`opencode`、`pi`、`mcode`）；按实际安装、认证和能力选择，失败不静默更换。
4. **设置依赖与最终整合**：依赖明确指定上游成员与 `task revision`（及产物 ID）；只有指定版本已验证成功才派发下游。最终整合项设置 `integration: true`，消费全部必需上游结果后整群才完成。
5. **查看状态与成员讨论**：通过 `swarm_status` 查看当前任务、群聊与阻塞。成员讨论用 `swarm_post`，不能据发言或终端文本改变验收状态。
6. **回报、返工与重绑**：完成回报沿现有 completion turn 回到原 Main。返工使用 `task_steer` 继续原任务，保留执行器、工作区和会话；依赖版本变化先确认停止，再用 `swarm_dependencies` 重新绑定。
7. **面向用户汇报**：只呈现验证结果、可用交付物和下一步。未知执行结果先恢复原任务并核对停止证据，不能新建会话补跑。

## 二、`roami swarm` CLI 命令速查

```bash
# 创建与观测（--follow 通过 SSE 持续订阅并退避重连，Ctrl-C 退出）
roami swarm new <名称> --key <持久请求键> --goal "目标与验收标准" [--main-conversation <对话ID>] [--dir <目录>]
roami swarm ls [--archived] --json
roami swarm status <sw-id> [--follow] [--json]
roami swarm show <sw-id> --json
roami swarm board <sw-id> [--follow] [--json]
roami swarm chat <sw-id> [--limit 50] [--follow] [--json]
roami swarm members <sw-id> --json
roami swarm work <sw-id> <成员名或工作项ID> --json
roami swarm collect <sw-id> --json
roami swarm inbox <sw-id> --limit 20 --json

# 计划、成员、依赖与控制（写操作带 commandKey / --key；计划、依赖、控制另带 expectedRevision / --revision）
roami swarm plan <sw-id> --file plan.json --json                 # --file - 可从 stdin 读 JSON
roami swarm member register <sw-id> api --executor codex --duty "接口开发" --key reg-1 --revision N
roami swarm member add <sw-id> api --executor codex --goal "实现接口" --acceptance "测试通过" --key add-1 --revision N
roami swarm member ls <sw-id> --json
roami swarm member show <sw-id> api --json
roami swarm member inspect <sw-id> <MEMBER_ID> --limit 20 --json
roami swarm member lifecycle <sw-id> --file roster.json --json   # retire / restore / pause_intake / resume_intake
roami swarm member rollover <sw-id> <MEMBER_ID> --file rollover.json --json
roami swarm dependencies <sw-id> qa --depends-on 'api@2#ARTIFACT_ID' --key dep-1 --revision N
roami swarm control <sw-id> --file control.json --json
roami swarm pause <sw-id> --key pause-1 --revision N             # 只停新派发
roami swarm resume <sw-id> --key resume-1 --revision N
roami swarm stop <sw-id> --key stop-1 --revision N               # 走取消与停止证据
roami swarm archive <sw-id> --key archive-1 --revision N         # 仅归档整理展示，不关闭会话

# 补充需求、续派与成员私有回传
roami swarm say <sw-id> "补充需求" --key msg-1
roami swarm say <sw-id> "补单测" --to api --task-revision N --key rev-1
roami swarm post <sw-id> "接口就绪待验收" --key note-1 --task <TASK_ID> --run <RUN_ID> --task-revision N --kind handoff

# 定时节拍、健康脉搏、自愈与迁移
roami swarm schedule show <sw-id> --json
roami swarm schedule set <sw-id> --tz Asia/Shanghai --slots 09:00=morning,15:00=afternoon --weekdays 1-5
roami swarm schedule disable <sw-id> --json
roami swarm pulse <sw-id> --json
roami swarm recover <sw-id> --json
roami swarm wake <sw-id> --delegation <DELEGATION_ID> --key <OCCURRENCE_ID> [--dry-run] --json
roami swarm migrate <sw-id> --file migration.json --json
```

## 三、关键契约

- `new` 缺省复用节点 Main，也可明确指定现有普通 Main 对话。团队管理类写命令需通过 Roami Web 登录验证。
- 所有写请求都带持久幂等键 `commandKey`（CLI `--key`）；计划、依赖与控制另带 `expectedRevision`（CLI `--revision`）。未知投递重试时保持原键和原 revision，不换新键盲目重发。
- 专业执行器发群聊必须使用宿主提供的 `taskId`、`runId`、`taskRevision` 通过 `roami swarm post`（支持 `--file`）私有回传，不能冒充其他成员。
- `pause` 只停新派发；`stop` 走现有取消与停止证据；`archive` 仅整理展示，会话、文件和工作区沿用既有资源收尾流程。
- 普通会话的 `roami session send` 与专业任务派发/续接（`task_steer`、`roami swarm say --to`）是不同操作，不可混用。
