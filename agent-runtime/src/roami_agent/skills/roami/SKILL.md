---
name: roami
description: >-
  Use Roami CLI, sessions (strictly preferring fork sub-sessions over flat new sessions),
  swarms, projects, background tasks, executors, reminders, memory, IM/connector messaging
  (Feishu, DingTalk, Email read/send & cross-source digest), and node operations.
  使用 roami CLI 与团队协作的完整指南：会话派活（fork 建子会话 vs new 平级会话）、团队编排、
  飞书/钉钉/邮箱等 IM 连接器消息收发与跨源汇总、项目、浏览器、真机、模型、定时任务与节点运维。
user-invocable: true
---

# Roami

使用 `roami` CLI 命令族完成会话、团队、项目、任务与节点操作。遇到陌生命令先查逐级帮助：`roami --help`、`roami <命令组> --help`、`roami <命令组> <子命令> -h`；在 Roami 原生运行时内也可用 `tool_list(kind="cli",query="roami")` 发现受管命令与 schema。公共 CLI 不透传原生 `tmux` 命令，旧 `ttmux` 入口已退役。浏览器自动化归 `skill://browser_use` 与 `roami chrome`。

## 一、命令模块总览（Scope 与参考文档）

在 Roami 原生运行时中用 `read` 读取 `skill://roami/references/<文件>`；在外部 Agent 中读取同目录 `references/<文件>`：

| 模块 | 命令族 / 入口 | 负责什么（Scope） | 参考文档 |
|---|---|---|---|
| **会话与项目** | `roami session` / `roami project` | 项目登记与会话归属、终端会话创建、`fork` 子会话、窗口/分屏与可靠派活 | `skill://roami/references/projects-sessions.md` |
| **蜂群与团队编排** | `roami swarm` | 多角色团队创建、成员热切换、群聊/私信、任务板、依赖门禁与独立验收 | `skill://roami/references/swarm.md` |
| **任务拆分与多模型 Review** | `catalog` + `model list` + `fork` + `chrome` / `adb` | 复杂任务规模门控、Harness × Model 动态路由、真环境验收与独立 Review 闭环 | `skill://roami/references/orchestration-review.md` |
| **受管后台任务与续接** | `delegate` / `task_steer` / `roami agent` | 后台委派、受管任务进度查询、原任务续接/取消、提醒与原会话回报闭环 | `skill://roami/references/agent-tasks.md` |
| **IM 消息与连接器** | `roami connector` / `roami im-bridge` | 飞书/钉钉/邮箱消息读写、本人发信与门禁、跨源汇总与入站规则 | `skill://roami/references/im-connectors.md` |
| **记忆、文件与能力扩展** | `roami agent capability` | 能力动态发现与市场安装、自动记忆检索、文件/产物读写、MCP/HTTP/Computer Use | `skill://roami/references/capabilities.md` |
| **节点运维与设备** | `roami model` / `cron` / `plugin` / `skill` / `chrome` / `adb` | 本机模型路由、定时任务、插件/数据库/认证/语音、内置 Skill 安装、浏览器与 Android 真机 | `skill://roami/references/node-operations.md` |

## 二、常见场景怎么用（决策与避坑）

| 高频场景 | 正确做法 | 避坑要点 |
|---|---|---|
| **拆子任务（并行改代码、代码审查、验证）** | 用 `roami session fork` 建子会话挂在当前父会话下；确需独立顶层会话才用 `roami session new` | **严禁直接用 `new` 拆子任务**（会打散侧边栏父子树）；已误建用 `roami session parent set <子ID> <父ID>` 归回 |
| **同会话跑伴随进程（dev server、日志尾随）** | 用 `roami session window new` 或 `roami session pane split --right\|--down` | 不要为一条临时命令或伴随进程另建整个会话 |
| **受管后台任务委派与续接** | 用 `delegate` / `task_steer` / `roami agent steer` / `roami swarm say --to` | 不要对受管任务直接 `roami session send`（会破坏宿主提示绑定） |
| **IM 消息收发与跨源汇总（飞书/钉钉/邮箱）** | 用 `roami connector accounts/sync/query/digest/act` 与 `roami im-bridge`（详见 `references/im-connectors.md`） | 发信前必先 `contact-search` 确认唯一 `account_id`/`chat_id`；遇 `pending_confirmation` 提示用户在 IM 工作区确认，严禁重试或绕过 |
| **复杂任务拆解与多模型配模** | 先查 `roami agent execution catalog --json` 与 `roami model list`，再按能力拆活配模 | 小改动直接做不为拆而拆；勿硬编码模型 ID、勿猜 CLI 传模参数、勿用 `sleep` 当定时器 |
| **开发或测试 Roami 自身** | 用 `scripts/dev/isolated-roami.sh <测试目录> <命令...>` 隔离运行并用 `--stop` 清理 | 严禁拿用户活会话当测试夹具或清理目标 |

## 三、会话核心铁律：fork 建子会话示例

Roami 项目侧边栏与 `roami session ls --tree` 按 `parent` 归组子会话。`roami-term` 在每个会话内自动注入 **`$ROAMI_SESSION`**（当前会话 ID）和 **`$ROAMI_PANE`**。

```bash
# 1. 并行改代码先建独立 Git worktree（只读审查/验证可省略）
git worktree add .worktrees/feat-api -b feat/api

# 2. 从当前父会话 fork 子会话（省略父 ID 时自动读取 $ROAMI_SESSION；推荐显式传入）
roami session fork "$ROAMI_SESSION" feat-api --dir "$(pwd)/.worktrees/feat-api" --detach --json

# 3. 派活前先 capture 确认是裸 shell 还是已有 Agent（绝不把自然语言发给裸 shell）
roami session capture <子会话ID> --lines 40

# 4. 启动已安装执行器（先用 roami agent execution catalog --json 核对）就绪后再派任务
roami session send <子会话ID> 'codex'     # 或 claude / agy / opencode / pi / mcode
roami session send <子会话ID> "请在当前 worktree 完成 xxx 并运行测试后汇报。"

# 若误用 new 建成了平级会话，直接挂回父会话下：
roami session parent set <子会话ID> "$ROAMI_SESSION"
roami session ls --tree
```

- `fork` 只创建带父子关系的登录 shell 并继承环境，**不建 Git worktree、不复制 Agent 对话、不自动启动 Agent**。
- 每个子任务复用一个子会话；结果不明先 `capture` 并查日志（`~/.roami/logs/<会话ID>.log`），不另开第二个会话补跑。
- 只清理自己创建的会话：`roami session kill <会话ID> --yes`（确认关闭整个子树才加 `--cascade`）。

## 四、Roami 原生运行时约束

Native tasks pass a command string to bash, such as `{"command":"roami help"}`. Built-in task and session tools can be called directly; discovered CLI commands remain available. The host binds owner, conversation, task and request identity; never invent them or copy historical IDs. Professional terminals can also use normal flags shown by the node's CLI help. Known valid commands need no rediscovery. A listed command does not expand role permissions.

Use exact target identities and complete pagination. The user's request to send to an existing session authorizes delivery; ambiguity requires a concrete choice. Delivered/queued means accepted, not verified completion. Unknown writes require reconciliation before retry.

New work uses `delegate` with `goal`; optionally choose `executor`, `directory`, `projectId` or `sessionId`. The host supplies routing, provenance and execution bookkeeping. Continue tracked work with `task_steer` using `taskId` and `text`; the host reads its current revision and preserves its executor/workspace. Handle every independent part of the user's request, then finish without polling accepted work. Completion arrives automatically. Use `task_status` for an explicit progress or results request. Do not confuse task IDs with terminal session IDs.

Each conversation keeps its bound Main; a project Main is separate from Home Main. Background results return to the originating Main. Keep required stage confirmations. Native bounded work and professional complex work follow the current host routing policy; no extra approval is implied by this Skill. Built-in capabilities stay read-only; external entries keep their configured enable/disable policy.
