# 团队编排与协作（Swarm v2 / `roami swarm`）

需要**多角色分工、独立会话协作、群聊与私信、任务板、产物登记、受管记忆、定时巡检**时，使用 Swarm v2（`roami swarm`，`roami session swarm` 为同一入口）。

- 完整的 **0→1 一句话搭建** 与 **1→N 增量聊天调整** 流程，请直接使用专用 **`swarm` Skill**（[skills/swarm/SKILL.md](../../swarm/SKILL.md)）。
- 拆分研发角色与验收边界时可参考 `dev-roles` Skill；项目自定义目标与数据看板读写请按项目对应 Skill 执行。

## 一、`roami swarm`（v2）命令速查

成员会话内已自动注入 `ROAMI_SWARM_ID` 与 `ROAMI_MEMBER_ID`，可直接免参执行；外部终端可传 `--swarm <SWARM_ID>`（或设置环境变量）并加 `--json` 获取结构化输出。

```bash
# 团队创建、Slug 命名、状态与调度控制（中文团队名务必传语义英文 --slug，如 --slug promo）
roami swarm new "<团队名称>" --dir <项目目录> [--slug <team-slug>] [--project <PROJECT_ID>] [--json]
roami swarm slug rename <new-slug> [--json]
roami swarm ls [--project <PROJECT_ID>] [--archived] [--json]
roami swarm status [SWARM_ID] [--json]
roami swarm pause [SWARM_ID] [--json]
roami swarm resume [SWARM_ID] [--json]

# 成员管理与热切换（中文成员名务必传语义英文 --slug，如 "数据分析" --slug data）
roami swarm members [--all] [--json]
roami swarm member add <名称> --executor <EXEC> [--slug <role-slug>] [--model <MODEL>] [--role main|member] [--mission "<主线>"] [--start|--no-start] [--json]
roami swarm member slug-rename <成员> <new-slug> [--json]
roami swarm member remove <成员> [--json]
roami swarm member mission <成员> "<新的长久主线>" [--json]
roami swarm member switch <成员> [--executor <EXEC>] [--model <MODEL>] [--mission "<主线>"] [--no-restart] [--json]
roami swarm member start|restart|stop <成员> [--json]

# 任务板
roami swarm tasks [--mine] [--assignee <成员>] [--status todo,doing] [--json]
roami swarm task add "<标题>" [--to <成员>] [--desc "<说明>"] [--status todo|doing|done|blocked] [--json]
roami swarm task update <TASK_ID> [--status todo|doing|done|blocked] [--to <成员>] [--need-human|--no-need-human] [--json]

# 身份、群聊、私信与收件箱
roami swarm whoami [--json]
roami swarm say "<群聊内容，支持 @成员 @Main @human>" [--json]
roami swarm say --to <成员> "<一对一私信>" [--json]
roami swarm inbox [--unread] [--no-mark-read] [--json]
roami swarm chat [--limit 20] [--after <ID> | --before <ID>] [--to <成员>] [--json]

# 受管记忆读写、压缩与漂移检查（scope=team 仅 Main 可写；scope=member 写各自 AGENTS.md 末尾 ## 实操经验沉淀）
roami swarm memory read --scope team|member [--member <成员>] [--json]
roami swarm memory write --scope team|member [--member <成员>] [--expected-sha256 <SHA>] --content "<全文>" [--json]
roami swarm memory append --scope team|member [--member <成员>] [--expected-sha256 <SHA>] --content "<新增条目>" [--json]
roami swarm memory compact --scope team|member [--member <成员>] [--json]
roami swarm memory status [--json]

# 产物登记、查询、归档与移除（artifact 为 artifacts 别名）
roami swarm submit --file <相对路径> --summary "<摘要>" [--task <TASK_ID>] [--kind deliverable|evidence] [--json]
roami swarm artifacts [ls] [--task <TASK_ID>] [--kind all|deliverable|evidence] [--archived active|archived|all] [--limit 20] [--json]
roami swarm artifacts archive <ARTIFACT_ID> [--json]
roami swarm artifacts unarchive <ARTIFACT_ID> [--json]
roami swarm artifacts rm <ARTIFACT_ID> [--json]

# 周期定时与一次性延迟提醒
roami swarm cron ls [--json]
roami swarm cron add "<5段cron>" --member <成员> [--delivery direct|group] [--tz Asia/Shanghai] [--name "<名称>"] "<提示词>" [--json]
roami swarm cron update <CRON_ID> [--name "<名称>"] [--member <成员>] [--expr "<5段cron>"] [--tz <TZ>] [--delivery direct|group] [--prompt "<提示词>"] [--enable|--disable] [--json]
roami swarm cron after <时长如30m> "<提示词>" [--to <成员>] [--name "<名称>"] [--json]
roami swarm cron rm <CRON_ID> [--json]
```

## 二、目录契约与关键约定

- **统一目录契约（禁止 UUID/随机串进项目工作区）**：
  - 项目根 `AGENTS.md`：全员共享的产品事实、全局红线与代码规范。
  - `.roami/teams/<team-slug>/MEMORY.md`：团队共享记忆（固定 3 段：现行口径与约束 / 实操避坑与有效命令 / 当前交接上下文），**仅 Main 通过 `roami swarm memory --scope team` 维护**，成员只读参考；超 80% 自动按月滚动归档至同级 `archive/YYYY-MM.md`。
  - `.roami/teams/<team-slug>/roles/<role-slug>/AGENTS.md`：每角色单文件（静态 SOP + 末尾 `## 实操经验沉淀`，通过 `roami swarm memory append --scope member` 维护），不另建个人 `MEMORY.md` 或 `workspaces/`。
  - `.roami/teams/<team-slug>/deliverables/YYYY-MM-DD/<role-slug>-<topic>/`：本团队正式交付区（主交付件用 `--kind deliverable`，支撑素材确需登记用 `--kind evidence`）。
- **语义英文 `--slug`**：中文团队名或成员名创建时务必显式传语义英文 `--slug`（匹配 `^[a-z0-9][a-z0-9-]{0,31}$`，如 `"数据分析" --slug data`）；改名统一走 `roami swarm slug rename` / `roami swarm member slug-rename`。
- **执行器**：支持 `claude`、`codex`、`mcode`、`antigravity`、`opencode`、`pi`、`native`（`roami` 为 `native` 别名）；`member switch` 默认重启新会话并保留历史任务与群聊。
- **消息路由**：群聊通过 `@成员` 精确唤醒目标成员，`@human` 提醒人类介入；一对一沟通使用 `say --to <成员>`。
- **产物与主线**：`submit` 仅登记最终关键产物（同 `(task_id, path)` 自动 Upsert 递增版本），禁止提交其他团队目录、宿主内部状态目录（如 `.roami/tmp/`、`.roami/archive/`、`.roami/cache/`）、`.git/`、密钥与构建缓存；成员 `mission` 保持 4~6 句精炼主线，操作细则写在项目根 `AGENTS.md` 与 `.roami/teams/<team-slug>/roles/<role-slug>/AGENTS.md`。
- **隔离边界**：成员模式下自动屏蔽 `roami swarm ls` 且禁止跨 Swarm 访问；存在本机 `swarm-v2.sock` 时自动直连。
