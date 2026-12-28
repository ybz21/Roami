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

## 一、什么情况怎么用（场景决策表）

| 当前场景 | 正确入口 | 避免误区 |
|---|---|---|
| 在当前会话里跑伴随进程（dev server、日志尾随、临时命令） | `roami session window new` / `roami session pane split --right\|--down` | 不要为一条命令另建整个会话 |
| **从当前会话拆子任务（并行改代码、代码审查、回归验证、起辅助 Agent）** | **`roami session fork`（建子会话，挂在当前父会话下）** | **严禁直接用 `roami session new`！`new` 会建出平级顶层会话，打散侧边栏父子树** |
| **复杂任务拆解、按能力给不同 Harness 传模型、真环境验收与独立 Review** | **`references/orchestration-review.md`（先 `catalog` + `model list` 再 `fork` / `chrome` / `adb`）** | **小改动直接完成不为拆而拆；勿硬编码模型 ID 或猜错 CLI 传模参数** |
| 建与当前任务无关的独立顶层会话，或当前不在任何 Roami 会话中 | `roami session new <名称> --dir <目录> --detach --json` | 明确需要独立顶层会话才用 `new` |
| 已经误用 `new` 建成了平级会话，想归到父会话名下 | `roami session parent set <子会话ID> <父会话ID>` | 不必删掉重建，直接调整父子归属 |
| 多角色协作、带依赖门禁、独立验收、群聊看板的正式团队任务 | `roami swarm` / Roami Main 团队编排（见 `references/swarm.md`） | 不要手工拼一堆散会话冒充受管团队 |
| Roami Main 发起后台委派任务 / 续接已有受管任务 | `delegate` / `task_steer` / `roami agent steer` / `roami swarm say --to` | 不要对受管任务直接 `roami session send`（破坏提示绑定） |
| 查飞书/钉钉/邮箱消息、找人发消息、每日消息总结与入站规则 | `roami connector accounts/sync/query/digest/act` 与 `roami im-bridge contact-search/chat-list/message-list`（详见 `references/capabilities.md`） | 发信前必须先 `contact-search` 确认唯一 `account_id`/`chat_id`，遇 `pending_confirmation` 提示用户在 IM 工作区点确认，严禁重试或绕过 |
| 浏览器操作、多视口截图、录屏验收 | `roami chrome`（配合 `skill://browser_use`） | 不要绕开 Roami 浏览器写临时脚本 |
| Android 真机调试、截图、点按/滑动 | `roami adb` | 多设备务必加 `-s SERIAL` |
| 查看/登记项目、查项目会话与活动 | `roami project` | `project remove` 只删登记，不删磁盘仓库 |
| 查询本机模型路由、免费模型与定时任务 | `roami model list` / `roami cron` / `roami agent reminder` | 不要硬编码模型 ID 或用 `sleep` 当定时器 |
| 把内置 `roami` Skill 安装/同步到各家 Agent | `roami skill install` / `roami skill ls` | 不要只拷到一个 Agent 目录导致其他 Agent 看不到 |
| 开发/测试 Roami 自身需要隔离实例 | `scripts/dev/isolated-roami.sh <测试目录> <命令...>` 与 `--stop` | 严禁拿用户活会话当测试夹具或清理目标 |

## 二、会话核心铁律：建子会话（`fork`）vs 建平级会话（`new`）

Roami 项目侧边栏与 `roami session ls --tree` 按 `parent` 关系归组子会话。`roami-term` 会在每个会话内自动注入 **`$ROAMI_SESSION`**（当前会话稳定 ID）和 **`$ROAMI_PANE`**。

```bash
# 1. 并行改代码先建独立 Git worktree（只读审查/验证可省略）
git worktree add .worktrees/feat-api -b feat/api

# 2. 从当前父会话 fork 子会话（省略父 ID 时自动读取 $ROAMI_SESSION；推荐显式传入）
roami session fork "$ROAMI_SESSION" feat-api --dir "$(pwd)/.worktrees/feat-api" --detach --json

# 3. 派活前先 capture 确认目标跑的是裸 shell 还是已有 Agent（绝不把自然语言发给裸 shell）
roami session capture <子会话ID> --lines 40

# 4. 启动已安装执行器（先用 roami agent execution catalog --json 核对）并等待就绪后再派任务
roami session send <子会话ID> 'codex'     # 或 claude / agy / opencode / pi / mcode
roami session send <子会话ID> "请在当前 worktree 完成 xxx 并运行测试后汇报。"

# 若此前误用 new 建成了平级会话，直接挂回父会话下即可：
roami session parent set <子会话ID> "$ROAMI_SESSION"
roami session ls --tree
```

- `fork` 只创建带父子关系的登录 shell 并继承环境，**不建 Git worktree、不复制 Agent 对话、不自动启动 Agent**。
- 每个子任务复用一个子会话；结果不明先 `capture` 和查产物/日志（默认 `~/.roami/logs/<会话ID>.log`），不另开第二个会话补跑。
- 只清理自己创建的会话：`roami session kill <会话ID> --yes`（确认关闭整个子树才加 `--cascade`）。

## 三、按需读取参考文档

在 Roami 运行时中用 `read` 读取 `skill://roami/references/<文件>`；在外部 Agent 中直接读取同目录 `references/<文件>`：

| 主题 | 参考文档 |
|---|---|
| **任务拆分、多模型路由、真环境验收与独立 Review 实战** | `skill://roami/references/orchestration-review.md` |
| 项目、会话、`fork` 子会话、窗口分屏与派活 | `skill://roami/references/projects-sessions.md` |
| 团队编排（Roami Main / `roami swarm`）、依赖门禁与独立验收 | `skill://roami/references/swarm.md` |
| 受管任务进度、回报、提醒与人工接管 | `skill://roami/references/agent-tasks.md` |
| 飞书/钉钉/邮箱收发消息与连接器（`roami connector` / `im-bridge`）、记忆、文件、能力市场与外部能力 | `skill://roami/references/capabilities.md` |
| 登录、模型、定时任务、插件、数据库、语音、真机与 Skill 安装 | `skill://roami/references/node-operations.md` |

## 四、Roami 原生运行时约束

Native tasks pass a command string to bash, such as `{"command":"roami help"}`. Built-in task and session tools can be called directly; discovered CLI commands remain available. The host binds owner, conversation, task and request identity; never invent them or copy historical IDs. Professional terminals can also use normal flags shown by the node's CLI help. Known valid commands need no rediscovery. A listed command does not expand role permissions.

Use exact target identities and complete pagination. The user's request to send to an existing session authorizes delivery; ambiguity requires a concrete choice. Delivered/queued means accepted, not verified completion. Unknown writes require reconciliation before retry.

New work uses `delegate` with `goal`; optionally choose `executor`, `directory`, `projectId` or `sessionId`. The host supplies routing, provenance and execution bookkeeping. Continue tracked work with `task_steer` using `taskId` and `text`; the host reads its current revision and preserves its executor/workspace. Handle every independent part of the user's request, then finish without polling accepted work. Completion arrives automatically. Use `task_status` for an explicit progress or results request. Do not confuse task IDs with terminal session IDs.

Each conversation keeps its bound Main; a project Main is separate from Home Main. Background results return to the originating Main. Keep required stage confirmations. Native bounded work and professional complex work follow the current host routing policy; no extra approval is implied by this Skill. Built-in capabilities stay read-only; external entries keep their configured enable/disable policy.
