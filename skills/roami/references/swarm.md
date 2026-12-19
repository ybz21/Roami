# 团队编排与协作（Swarm v2 / `roami swarm`）

需要**多角色分工、独立会话协作、群聊与私信、任务板、产物登记、定时巡检**时，使用 Swarm v2（`roami swarm`，`roami session swarm` 为同一入口）。

- 完整的 **0→1 一句话搭建（普通 Swarm 与 OKR Swarm 双模式）** 与 **1→N 增量聊天调整** 流程，请直接使用专用 **`swarm` Skill**（[skills/swarm/SKILL.md](../../swarm/SKILL.md)）。
- 涉及 OKR 目标与数据看板读写时，配合 **`okr-dashboard` Skill**（[skills/okr-dashboard/SKILL.md](../../okr-dashboard/SKILL.md)）；拆分研发角色与验收边界时可参考 `dev-roles` Skill。

## 一、`roami swarm`（v2）命令速查

成员会话内已自动注入 `ROAMI_SWARM_ID` 与 `ROAMI_MEMBER_ID`，可直接免参执行；外部终端可传 `--swarm <SWARM_ID>`（或设置环境变量）并加 `--json` 获取结构化输出。

```bash
# 团队创建、状态与调度控制
roami swarm new "<团队名称>" --dir <项目目录> [--project <PROJECT_ID>] [--json]
roami swarm ls [--project <PROJECT_ID>] [--archived] [--json]
roami swarm status [SWARM_ID] [--json]
roami swarm pause [SWARM_ID] [--json]
roami swarm resume [SWARM_ID] [--json]

# 成员管理与热切换
roami swarm members [--all] [--json]
roami swarm member add <名称> --executor <EXEC> [--model <MODEL>] [--role main|member] [--mission "<主线>"] [--start|--no-start] [--json]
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

# 产物登记与查询
roami swarm submit --file <相对路径> --summary "<摘要>" [--task <TASK_ID>] [--json]
roami swarm artifacts [--task <TASK_ID>] [--limit 20] [--json]

# 周期定时与一次性延迟提醒
roami swarm cron ls [--json]
roami swarm cron add "<5段cron>" --member <成员> [--delivery direct|group] [--tz Asia/Shanghai] [--name "<名称>"] "<提示词>" [--json]
roami swarm cron update <CRON_ID> [--name "<名称>"] [--member <成员>] [--expr "<5段cron>"] [--tz <TZ>] [--delivery direct|group] [--prompt "<提示词>"] [--enable|--disable] [--json]
roami swarm cron after <时长如30m> "<提示词>" [--to <成员>] [--name "<名称>"] [--json]
roami swarm cron rm <CRON_ID> [--json]
```

## 二、关键约定

- **执行器**：支持 `claude`、`codex`、`mcode`、`antigravity`、`opencode`、`pi`、`native`（`roami` 为 `native` 别名）；`member switch` 默认重启新会话并保留历史任务与群聊。
- **消息路由**：群聊通过 `@成员` 精确唤醒目标成员，`@human` 提醒人类介入；一对一沟通使用 `say --to <成员>`。
- **产物与主线**：`submit` 仅登记最终关键产物，不刷中间草稿；成员 `mission` 保持 4~6 句精炼主线，操作细则写在项目根 `AGENTS.md` 与 `agents/<role>/AGENTS.md`。
- **隔离边界**：成员模式下自动屏蔽 `roami swarm ls` 且禁止跨 Swarm 访问；存在本机 `swarm-v2.sock` 时自动直连。
