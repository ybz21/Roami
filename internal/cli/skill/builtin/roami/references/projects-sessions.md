# 项目、会话与可靠派活

下文命令后的对象表示 `--input JSON` 的输入；原生任务执行完整 argv，身份由宿主绑定。

## 项目与会话：逐项操作

以下操作名是受管 CLI 能力，使用命令族帮助返回的真实命令与普通标量 flags；复杂参数可选 `--input JSON`。由 `bash` 的 command 字符串执行。任务和会话操作不新增 Main 工具。

| 意图 | 操作 / 参数 | 结果判断 |
| --- | --- | --- |
| 统计当前节点 | `roami project overview {}` | 直接用返回总数，不数摘要卡片 |
| 查项目 | `roami agent target search {kind:"project",query:"名称或ID",offset:0,limit:10}` | 有 nextOffset 继续分页，最大 limit 以 schema 为准 |
| 解析项目 | `roami agent target resolve {kind:"project",id:"发现的ID"}` | 使用稳定 projectId，不凭同名猜测 |
| 项目完整会话 | `roami agent target search {kind:"session",projectId:"发现的ID",query:"",offset:0,limit:10}` | nextOffset 为空才结束；摘要前三条不代表全部 |
| 在项目找 Codex / Claude | 同上，加 query 名称关键词 | 同时核对 executor、项目、label、sessionId；不是只按显示名 |
| 散会话 / 全节点查找 | `roami agent target search {kind:"session",query:"关键词"}`，不带 projectId | 保留项目归属，逐页判断目标是否缺失 |
| 严格解析会话 | `roami agent target resolve {kind:"session",id:"名称、ID或label"}` | 歧义用选择题，不自动选第一个 |
| 给已有会话发消息 / 继续 | `roami session send {sessionId:"精确目标",text:"用户交办内容"}` | delivered 是提交成功；replyExpected / dispatchId 关联 CLI 回报，executionTracked=false 表示无供应商生命周期证明 |

先查询完整目标，再可靠投递：

```json
{"command":"roami session send --input '{\"sessionId\":\"实际发现的ID\",\"text\":\"请继续完成用户交办的需求，并说明验证结果。\"}'"}
```

复用现有持久投递与 TUI 提交路径，底层必须使用精确会话身份。未知提交结果先对账，同一意图不换新幂等键盲目重发。用户明确指定投递已经授权，不重复确认。

## 新建项目、散任务和 Fork

使用模型的 `delegate`，不是把新会话命令拼进旧会话投递。

`delegate` 只必填 `goal`；可选 `executor`（`native` 或 `roami agent execution catalog` 返回的已注册类型），省略时使用节点或项目默认值。需要特定目标时选 `directory`、`projectId` 或 `sessionId` 之一。执行器安装、目标身份和权限由后台校验，不用填写 routing、引文或覆盖清单。

| 用户目的 | 调用 |
| --- | --- |
| 新任务 | `delegate({"goal":"用户交办的工作"})` |
| 指定执行器 | `delegate({"goal":"工作内容","executor":"codex"})` |
| 项目工作 | `delegate({"goal":"工作内容","projectId":"实际项目 ID"})` |
| 指定目录 | `delegate({"goal":"工作内容","directory":"用户指定的绝对路径"})` |
| 续改原任务 | `roami agent task steer --input '{"taskId":"原任务 ID","text":"本次新增要求"}'` |
| 查任务 | `roami agent task status --input '{"taskId":"原任务 ID"}'` |
| 已有会话追加 | `roami session send --input '{"sessionId":"实际会话 ID","text":"用户的新要求"}'` |

| 检查点 Fork | delegate 增加 fromMessageId | 只从已完成助手检查点派生；保留父任务、预算和原 Main 回报目标 |

原生 Worker 用 `executor:"native"`，由宿主准备独立工作目录。已接受任务的回报自动返回，处理完用户其他要求后结束当前轮，不重复轮询。

queued / preparing 不代表已给 Codex 投递，失败不静默创建第二个会话。专业 Agent 是否安装、可登录、用量可读是不同状态，不能把未知额度说成额度充足。

用户指定目录被拒时保留该目标并说明实际原因；目录未检查不能说成不可写。若是自己猜的内置任务目录，可省略 directory 使用自动任务目录，不改成另一个猜测路径、项目或执行器。指定执行器不可用时说明或询问，不更换执行器或去同项目的其他会话投递。

用户没有说明是否写文件时，按实际场景确定交付：简单、有界工作（如问答、天气查询、简短整理）默认在聊天回复，不额外生成文件；复杂调研、方案、原型等默认将合适的成果保存为文件。用户要求修改的代码或其他文件本身就算文件交付，不强制再写一份报告。把交付要求明确传入 delegate 的 goal，复杂任务保存后回读核验并返回真实文件链接。用户要求优先：简单任务明确要文件就保存，复杂任务明确只在聊天回复、禁止写文件就不落盘，仍按复杂度使用专业执行器。文件保存在绑定工作区；没有用户指定目标的新内置任务自动获得独立目录，无需先询问路径，也不新建无关项目。

## 完整 Go CLI：供专业 Agent / 终端使用

### 1. 会话父子层级铁律（`fork` 子会话 vs `new` 平级会话）

- **拆子任务必须用 `fork`**：在 Roami 原生终端（`roami-term`）中，宿主自动注入 `$ROAMI_SESSION` 和 `$ROAMI_PANE`。从当前会话拆出并行开发、审查、回归或辅助 Agent 时，必须用 `roami session fork` 保留父子层级，否则侧边栏会堆满平级顶层会话。
- **`fork` 不做三件事**：不自动创建 Git worktree、不复制当前 Agent 对话、不自动启动 Agent。并行改代码时先 `git worktree add`，再 `fork --dir`，再 `capture` 确认 shell 就绪，再 `send` 启动本机已安装的执行器（`claude` / `codex` / `agy` / `opencode` / `pi` / `mcode`）。绝不要把自然语言直接 `send` 给裸 shell。
- **何时才用 `new`**：仅当不在任何 Roami 会话中，或用户明确要求新建独立平级会话时才用 `roami session new`。同名默认复用已存活会话，加 `--no-reuse` 强制新建；创建 Roami 托管原生任务会话用 `--kind roami --task TEXT`。
- **误建平级如何补救**：直接运行 `roami session parent set <子会话ID> <父会话ID>` 挂回父会话下，并用 `roami session ls --tree` 核对，无需删掉重建。

```bash
# 项目管理
roami project ls --json
roami project show PROJECT_ID [--identity] --json
roami project sessions PROJECT_ID --json
roami project activity PROJECT_ID --json
roami project create /absolute/repository --name "显示名" --json
roami project prefs PROJECT_ID --name "新显示名" --pinned true --agent codex --base main --json

# 会话查询、派生与父子层级
roami session ls --live --json
roami session ls --tree [--json]
roami session resolve "目标" --strict --json
roami session fork "$ROAMI_SESSION" "子会话" --dir /absolute/workspace --detach --json
roami session children "$ROAMI_SESSION" --json
roami session parent get|set|clear ...
roami session rename "会话ID" "新名称"
roami session capture "会话ID" --lines 100 [--window W] [--pane P] [--history]
roami session send "会话ID" "需要提交的输入"
roami session keys "会话ID" Down Enter

# 同会话窗口与分屏（跑伴随命令优先用窗口/分屏，不开多余会话）
roami session window new|ls|select|kill ...
roami session pane ls|split|kill ...           # split 支持 --right / --down

# 进程、内存与安全收尾
roami session processes "会话ID" --json
roami session process-stop "会话ID" PID START [--force] --json
roami session pause|resume|reclaim|compact "会话ID" --json
roami session kill "会话ID" --yes [--cascade]
```

项目 `create` 可用 `--clone URL`，受管新项目供给还使用 `--provision-key KEY --base-dir DIR`，由宿主产生幂等键。`project remove PROJECT_ID` 删除的是项目登记，不得推断为删磁盘仓库；操作前以节点帮助及用户范围为准。

`attach`（别名 `a`）会接管 TTY，不在无人值守工具调用里阻塞等待；`kill` 默认保留子会话并调整归属，仅在确认关闭整个子树时加 `--cascade`，不用 `killall` 清理任务。

## 团队与环境

团队编排与 `roami swarm` 全量命令见 `skill://roami/references/swarm.md`（或同目录 `references/swarm.md`）。先区分查看看板、向群发言和创建多人执行任务；用户仅问进度时不启动新团队，也不把 Main Fork 当成终端 session fork。

`roami session env ls / set KEY=VALUE / rm KEY / clear / push [--preview]` 修改后续会话环境；`info` 查看终端服务信息。环境或归属修改仅在任务确实要求时执行，不从对话正文复制密钥到全局环境。`roami session` 拒绝未知命令；拼写不确定时先读帮助。
