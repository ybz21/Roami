---
name: swarm
description: Build, adjust, and collaborate in Roami Swarm v2 teams (both plain Swarm and OKR Swarm) via `roami swarm` and `roami okr` CLI. Use when the user asks to spin up a Swarm team from a one-liner, create a plain Swarm or OKR Swarm, recruit/remove members, hot-switch executor/model, write layered AGENTS.md playbooks, dispatch initial tasks, configure Main schedules/crons, adjust an existing team via chat, or coordinate inside a Swarm. 一句话搭建 Swarm 团队、新建普通 Swarm 或 OKR Swarm、招成员/换执行器/换模型、写分角色 AGENTS.md、派首批任务、设定时节拍、增量聊天调整、日常 Swarm 协作时使用。
---

# Roami Swarm 团队搭建与协作（Swarm v2）

用 `roami swarm`（必要时配合 `roami okr`）完成 **0→1 一句话搭建**、**1→N 增量调整** 与 **日常团队协作**。所有命令均为 Swarm v2 真实接口，成员会话内已自动注入 `ROAMI_SWARM_ID` 与 `ROAMI_MEMBER_ID`。

## 核心原则

1. **先给蓝图再落地（默认节拍）**：0→1 搭建时，默认先输出 **1 页精炼蓝图**（团队 slug + 角色与英文 slug + 执行器/模型 + 首批任务 + Main 定时；启用 OKR 时加 O/KR + 核心指标），用户确认后再执行 CLI。若用户明确说「按默认直接搭」「直接搭完」，跳过确认直接落地。
2. **统一目录契约 + 每角色单文件（禁止 UUID 进工作区）**：
   - 项目根目录 `AGENTS.md`：全员共享的产品事实、全局红线与代码规范。
   - `.roami/teams/<team-slug>/MEMORY.md`：团队共享记忆（固定 3 段：现行口径与约束 / 实操避坑与有效命令 / 当前交接上下文），**仅 Main 通过 `roami swarm memory --scope team` 维护**，成员只读参考；达 80% 上限时自动按月滚动归档至同级 `archive/YYYY-MM.md`。
   - `.roami/teams/<team-slug>/roles/<role-slug>/AGENTS.md`：每角色唯一文件（静态 SOP + 末尾 `## 实操经验沉淀`，通过 `roami swarm memory append --scope member` 追加避坑与有效命令），**不另建个人 `MEMORY.md`、不建 `workspaces/` 或 `.roami/okr/memory/members/<UUID>/`**。
   - `.roami/teams/<team-slug>/deliverables/YYYY-MM-DD/<role-slug>-<topic>/`：本团队正式交付区（主交付件 `--kind deliverable`，支撑素材确需登记用 `--kind evidence`）。
   - 成员 `--mission` 严格保持 **4~6 句精炼主线**，写清职责边界与交付口径；细节放 `.roami/teams/<team-slug>/roles/<role-slug>/AGENTS.md`，绝不塞爆启动提示词。
3. **中文团队/成员名务必显式传语义英文 `--slug`**：
   - Slug 严格匹配 `^[a-z0-9][a-z0-9-]{0,31}$`（如 `roami swarm new "Roami 宣传" --slug promo`、`roami swarm member add "B站维护" --slug bilibili`），避免回退成无语义的 `team-1` / `role-1`。
   - Slug 默认不可变；确需更名时使用 `roami swarm slug rename <new-slug>` 或 `roami swarm member slug-rename <成员> <new-slug>`（原子重命名目录并同步数据库）。
4. **默认只给 Main 配主定时**：日常巡检、站会与复盘由 `Main` 定时触发并统一调度，避免全员各自设闹钟造成刷屏与重复执行。
5. **反造假与证据落盘**：涉及 OKR 指标与看板时严禁猜测或填占位数据，必须附项目内真实证据路径（详情见 `okr-dashboard` Skill）。

---

## 模式一：0→1 一句话搭建

按用户需求自动选择 **普通 Swarm** 或 **OKR Swarm**（用户未要求 OKR / 数据看板时，默认走普通 Swarm，零 OKR 负担）。

### A. 普通 Swarm（3 步，零 OKR 负担）

1. **蓝图对齐**：确定团队名称与英文 `--slug`、项目目录、3~5 名精干角色（`Main` + 专职成员，均为中文名配好语义英文 `--slug`）、各角色执行器（`claude` / `codex` / `mcode` / `antigravity` / `opencode` / `pi` / `native`）与模型、首批任务与可选 Main 定时。
2. **招成员 + 立双层手册**：
   - 若尚未创建团队，先建团队（务必传 `--slug`）：
     ```bash
     roami swarm new "<团队名称>" --dir <项目目录> --slug <team-slug> [--project <PROJECT_ID>] --json
     ```
   - 编写项目根目录 `AGENTS.md`（共享规则）与各角色 `.roami/teams/<team-slug>/roles/<role-slug>/AGENTS.md`（静态 SOP + `## 实操经验沉淀`）。
   - 逐个拉成员入群（中文名务必传 `--slug`，`--mission` 保持 4~6 句）：
     ```bash
     roami swarm member add "B站维护" --slug bilibili \
       --executor <EXECUTOR> --model <MODEL> \
       --mission "<4~6句职责与交付主线，指向 .roami/teams/<team-slug>/roles/bilibili/AGENTS.md>" \
       --start
     ```
3. **首批任务 + 可选 Main 定时 + 自检汇报**：
   ```bash
   roami swarm task add "<任务标题>" --to bilibili --desc "<清晰交付标准与 .roami/teams/<team-slug>/deliverables/YYYY-MM-DD/bilibili-<topic>/ 路径>"
   roami swarm cron add "0 9 * * 1-5" --member main --delivery direct --tz Asia/Shanghai --name "每日巡检" "检查任务板与阻塞，推进今日优先级"
   roami swarm status
   ```
   核对成员在线、任务已指派、定时已启用后，向用户汇报搭建结果与下一步。

### B. OKR Swarm（5 步，复用 `okr-dashboard` Skill）

1. **蓝图对齐**：明确目标 O、2~4 个可量化 KR、核心指标、团队与角色英文 `--slug`、3~5 名角色分工与每日/每周节拍。
2. **定目标**：编写 `.roami/okr/okr.json`（含对应 `swarm` ID）并提交确认：
   ```bash
   roami okr update --project <PROJECT_ID> --file .roami/okr/okr.json
   ```
3. **定看板**（完整读写与校验规则见 `okr-dashboard` Skill）：
   ```bash
   roami okr metric add --project <PROJECT_ID> --id <METRIC_ID> --name "<指标名>" --unit <单位> --source manual --target <目标值> --direction up
   # 若使用默认 widgets 看板：roami okr dashboard add ...
   # 若使用自定义 HTML 看板（.roami/okr/dashboard/index.html）：
   roami okr dashboard update --project <PROJECT_ID> --add-metrics <METRIC_ID>
   roami okr sync --project <PROJECT_ID>
   roami okr validate --project <PROJECT_ID> --strict
   ```
   严禁虚构基线或指标值；真实采集落盘后用 `roami okr metric record --evidence <相对路径>` 登记。
4. **招成员 + 立双层 `AGENTS.md`**：同普通 Swarm 第 2 步（团队共享记忆写 `.roami/teams/<team-slug>/MEMORY.md`，角色手册写 `.roami/teams/<team-slug>/roles/<role-slug>/AGENTS.md`，不再新建 `workspaces/` 或 `.roami/okr/agents/main.md`）。
5. **首批任务 + Main 巡检/复盘定时 + 自检汇报**：
   ```bash
   roami swarm task add "<首批任务>" --to <role-slug> --desc "<交付与证据要求>"
   roami swarm cron add "0 9 * * *" --member main --delivery direct --tz Asia/Shanghai --name "每日巡检" "核对昨日指标证据与任务进度，安排今日重点"
   roami swarm cron add "0 20 * * 0" --member main --delivery direct --tz Asia/Shanghai --name "周度复盘" "汇总本周 KR 进展与实操经验沉淀"
   roami swarm status
   roami okr show --project <PROJECT_ID>
   ```

---

## 模式二：1→N 增量调整

已有团队在聊天中按需微调，直接调用对应命令并回传结果：

```bash
# 成员增删、Slug 重命名与生命周期（中文名务必传 --slug）
roami swarm member add "<名称>" --slug <role-slug> --executor <EXEC> --model <MODEL> --mission "<主线>" --start
roami swarm member slug-rename <成员> <new-slug>
roami swarm slug rename <new-team-slug>
roami swarm member remove <成员>
roami swarm member start|restart|stop <成员>

# 热切换执行器 / 模型（保留全部历史任务与群聊；加 --no-restart 仅保存配置）
roami swarm member switch <成员> --executor <EXEC> --model <MODEL>

# 更新成员长久主线（同步更新对应 .roami/teams/<team-slug>/roles/<role-slug>/AGENTS.md）
roami swarm member mission <成员> "<新的4~6句主线>"

# 任务管理
roami swarm task add "<标题>" --to <成员> --desc "<说明>"
roami swarm task update <TASK_ID> --status todo|doing|done|blocked [--to <成员>] [--need-human|--no-need-human]

# 受管记忆维护与漂移检查（scope=team 仅 Main 可写；scope=member 维护各自 AGENTS.md 末尾 ## 实操经验沉淀）
roami swarm memory status
roami swarm memory read --scope team
roami swarm memory write --scope team [--expected-sha256 <SHA>] --content "<固定3段团队记忆>"
roami swarm memory append --scope team [--expected-sha256 <SHA>] --content "- [YYYY-MM-DD] <新增口径>"
roami swarm memory compact --scope team

# 产物清理与归档（不删磁盘文件，仅移出活跃列表）
roami swarm artifacts ls [--kind all|deliverable|evidence] [--archived active|archived|all] [--limit 20]
roami swarm artifacts archive <ARTIFACT_ID>
roami swarm artifacts unarchive <ARTIFACT_ID>
roami swarm artifacts rm <ARTIFACT_ID>

# 定时管理（--delivery 支持 direct 私聊唤醒 | group 群聊播报）
roami swarm cron ls
roami swarm cron add "<5段cron>" --member <成员> --delivery direct|group --tz Asia/Shanghai --name "<名称>" "<提示词>"
roami swarm cron update <CRON_ID> [--name "<名称>"] [--member <成员>] [--expr "<5段cron>"] [--tz <TZ>] [--delivery direct|group] [--prompt "<提示词>"] [--enable|--disable]
roami swarm cron rm <CRON_ID>

# 团队暂停与恢复
roami swarm pause
roami swarm resume

# OKR 与看板增量调整（仅 OKR Swarm，详见 okr-dashboard Skill）
roami okr update --project <PROJECT_ID> --file .roami/okr/okr.json
roami okr metric add|update|remove --project <PROJECT_ID> ...
roami okr dashboard add|update|remove --project <PROJECT_ID> ...
roami okr sync --project <PROJECT_ID> && roami okr validate --project <PROJECT_ID> --strict
```

---

## 模式三：团队内日常协作速查

```bash
# 1. 看自己是谁、主线与队友
roami swarm whoami

# 2. 群聊与私信（群聊用 @成员 精确路由唤醒；避免无意义 @所有人 刷屏）
roami swarm say "接口已就绪，请 @qa 验证"
roami swarm say --to qa "一对一补充测试账号"
roami swarm say "需要拍板预算上限，请 @human 确认"

# 3. 读收件箱与最近群聊
roami swarm inbox --unread
roami swarm chat --limit 20

# 4. 看任务板与推进状态
roami swarm tasks --mine --status todo,doing
roami swarm task update <TASK_ID> --status doing
roami swarm task update <TASK_ID> --status done

# 5. 沉淀实操经验与读团队记忆（成员只写 --scope member，团队规则向 @Main 提议）
roami swarm memory read --scope team
roami swarm memory append --scope member --content "- [YYYY-MM-DD] <跑通的命令或避坑结论>"

# 6. 提交关键产物（交付物放到 .roami/teams/<team-slug>/deliverables/YYYY-MM-DD/<role-slug>-<topic>/）
roami swarm submit --file .roami/teams/<team-slug>/deliverables/2026-12-22/qa-report/index.html --summary "本周验收报告" --kind deliverable [--task <TASK_ID>]
roami swarm submit --file .roami/teams/<team-slug>/deliverables/2026-12-22/qa-report/assets/log.json --summary "原始验收证据" --kind evidence [--task <TASK_ID>]
roami swarm artifacts ls --kind deliverable --limit 20
```
