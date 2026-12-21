<!-- design-summary: 团队记忆、交付产物与目录/ID 命名规范治理方案（v4 终版：.roami/teams/<team-slug>/ 统一收口 + 每角色单文件 + 宿主受管守卫） -->
# 团队记忆、交付产物与目录 ID 治理方案（v4 · 终版）

- **可视化总览**：[index.html](index.html)
- **状态**：终版定稿（2026-12-21 v4：锁定 `.roami/teams/<team-slug>/` 收口与「团队共享 `MEMORY.md` + 每角色单文件 `AGENTS.md`」极简两层模型）
- **实地取证样本**：`Roami 宣传`（项目 ID `2026-1103-1155-3q0c`，目录 `/home/ai/codes/roami-promotion`，Swarm ID `sw-63020cb635af47eeb76d1025a865aa56`）
- **关联代码与 Skill**：`internal/swarm/`、`internal/okr/`、`internal/cli/swarm/`、`internal/api/swarm/`、`frontend/src/components/swarm/`、`frontend/src/components/projects/okr/`、`skills/`、`agent-runtime/src/roami_agent/skills/`、`internal/cli/skill/builtin/`

---

## 1. 一句话结论

当前「文件夹 ID 很乱、记忆到处写、产物控不住」不是个别 Agent 不听话，而是 **两代架构（旧 OKR/Agent Runtime vs 新 Swarm v2）叠加 + 机器 ID 泄露进项目工作区 + 宿主对产物/记忆缺少硬边界** 共同导致的系统性债务：

1. **ID 泄露进项目目录**：项目里混存 8 套互不兼容的 ID / 命名格式，成员记忆目录直接拿 32 位旧 UUID 与 `mem-xxxx` 建文件夹，人类打开目录分不清谁是谁，成员重建即成孤儿；且 `CreateTask` 只认原始 ID，逼得 Main 手抄 32 位乱码派单。
2. **记忆 5 套并存且双重写入**：`roami-promotion` 里现役成员同一天同时往两处写记忆（`agents/<role>/AGENTS.md` + `.roami/okr/memory/members/<乱码ID>/memory.md`）；旧 `.roami/okr/memory/team.md` 停在 `65,525 / 65,536 B`，并非缺少滚动逻辑，而是前部大量章节命中了 `memoryCurrentHeading` 保护规则导致 `rollMemory` 找不到足够可归档区间，同时 12-01 切 Swarm v2 后不再走旧受管写入入口；旧 `workspaces/*` 与 `.roami/okr/AGENTS.md` 还残留冲突规则。
3. **产物约束纯口头、目录失控**：`SubmitArtifact` 既无 `kind` 分级也无唯一索引去重，前端还按纯路径做 `dedupeArtifactsByPath` 遮丑；`swarm.db` 挂着 51 条产物（35 条历史非 HTML 噪音、15 条无 `task_id`、同路径重复登记 3 次），`materials/` 积压 663 文件 / 34 MB，混入 8 个一次性排障 `.py` 脚本。

**核心治理铁律**：

> **项目工作区一律人类可读（ASCII Slug / 日期 / 主题），禁止出现任何 UUID / 随机串 / SHA256 文件夹名；机器随机 ID 只留在宿主 `~/.roami/` 的 SQLite 与内部元数据里；记忆与产物的核心不变式全部由宿主层（DB 约束 + API/CLI 守卫 + OKR 运行时兼容）强制兜底，不靠纯 Prompt 愿望。**

---

## 2. 现场取证：`roami-promotion` 实测盘点

### 2.1 文件夹与 ID 混乱全景（8 套命名并存）

| 实体 | 实际看到的 ID / 路径样本 | 来源 | 问题 |
|---|---|---|---|
| 旧成员 ID（32 位 hex） | `.roami/okr/memory/members/7b87658e704b4832a738f8ff8676da72/`<br>`.roami/okr/memory/members/24bc0c31db2b4ed0a82ed9715e6e7073/` | `migrate_legacy.go` 保留旧 `runtime.db` ID | 不可读；且同目录下还有 **3 个已退役僵尸目录**（`30e39491...`、`cf820c5f...`、`53fc3770...`）。 |
| 新成员 ID（`mem-` + 12 位） | `.roami/okr/memory/members/mem-3893yjcucw2b/`<br>`.roami/okr/memory/members/mem-dkg6szrvs1zf/`<br>`.roami/okr/memory/members/mem-1t93ztyt6w7y/` | `internal/swarm/instance_store.go` | 与 32 位 hex 混存在同一目录；`CreateTask`（`service.go:1353`）只认原始 ID，逼得 Main 把 32 位乱码硬编码进 `agents/main/AGENTS.md`。 |
| 团队 ID（Swarm ID） | `~/.roami/swarms/2026-1103-1155-eb5g/`（14 个旧目录）<br>`~/.roami/swarms/sw-63020cb635af47eeb76d1025a865aa56/`（35 位迁移 ID）<br>新建团队为 `sw-<8位>` | `catalog.go` vs 旧版 `id.New()` vs 迁移 | `~/.roami/swarms/` 三代格式同框；`~/.roami/database/swarms/` 还留有 14 个旧目录残影。 |
| 成员会话 ID | `swarm-sw-63020cb63-mem-dkg6szrv-b8eeb6a9`<br>`swarm-sw-63020cb63-24bc0c31db2b-1c2d534a` | `terminal_driver.go` | 三段哈希截断拼接，长且不可读。 |
| 任务 ID | `tsk-d7llzbrnb37w` vs `ca68fb8fc4f643e4be1c66478bc5de97` | Swarm v2 vs 迁移 | 同一张 `tasks` 表两套格式。 |
| 产物 ID | `art-vdolu1ywjwjf` | `instance_store.go` | 无唯一索引；同路径重复 `submit` 生成多条记录（`README.md` ×3、`script.md` ×2、`subtitles.srt` ×2）。 |
| OKR 历史与证据 | `.roami/okr/memory/history/<64位SHA256>.md`（**87 个**）<br>`.roami/okr/state/connector-evidence/<64位SHA256>`（18 个）<br>`.roami/okr/evidence/2026-1128-1827-s3tr.json`（49 个）<br>`.roami/okr/state/confirmed-revisions/173-2026-1221-1341-zlyk.json`（8 个） | `internal/okr/project_files.go` | 4 种命名规则挤在 `.roami/okr/` 里；`memory/history/<sha>.md` 长期累积无清理。 |
| 同一角色 3~4 个目录名 | B站：`agents/bilibili/` vs `workspaces/bili-maintenance/` vs `materials/2026-12-20/bilibili-draft/` vs `materials/2026-12-21/bilibili/`<br>运营：`agents/ops/` vs `workspaces/comment-operations/` vs `materials/.../operations/`<br>数据：`agents/data/` vs `workspaces/data-analysis/` vs `materials/metrics/` | 历史手册 + `SwarmBuilderWorkspace.tsx` | 角色无统一 `slug`；前端 `memberGuideSlug` 允许中文直接拼入路径。 |

### 2.2 记忆系统实测问题（含 `team.md` 真实根因复核）

实测 `/home/ai/codes/roami-promotion`（2026-12-21 15:14，累计文本 **208,973 B / 1,189 行**）：

1. **`team.md` 停在 65,525 / 65,536 B 的真实根因（已对照 `memory_archive.go` 核实）**：
   - 现有 OKR 记忆**并非没有滚动归档**：`internal/okr/memory_archive.go:15,101-135` 在达到 `80%` 上限（52,428 B）时会自动调用 `rollMemory` 将匹配日期/历史标题的段落滚入 `memory/archive/YYYY-MM.md`，并由 `memory_operation_write.go:97-104` 通过 `memory/history/<sha>.md` 提供 CAS 原子写与回滚保障。
   - 真正卡死的原因是双重的：① 实查 `team.md` 前部（L17–50 等多处）大量章节标题形如 `## 2026-11-06 协作机制更正`、`## 2026-11-06 长期职责与原成员绑定`、`## 2026-11-06 口径更正`，命中了 `memoryCurrentHeading`（`memory_archive.go:29`），被当作「不可归档的现行规则」长期锁在正文中，导致 `memoryHistory()` 可释放区间不足并在 `memory_edit.go:111-112` / `memory_append_receipts.go:63-64` 触发 `OKR_MEMORY_CAPACITY`；② 12-01 后团队切到 Swarm v2，不再调用旧 `swarm_memory_edit` 工具，文件冻结在 65,525 B，历史快照则留下 87 个 SHA256 文件。
   - **结论**：治理方案**绝不能简单删除原子写、CAS、滚动归档与回滚保护**，而是要在新 `MEMORY.md` 体系下提供等价的轻量宿主受管写入与滚动归档机制，同时修复旧 `rollMemory` 对长期积压日期规则的归档瓶颈。
2. **新旧两套个人记忆被同一批成员同时写入**：
   - `agents/{main,data,ops,x,bilibili}/AGENTS.md`（12-21 14:51–15:06，合计 45 KB）与 `.roami/okr/memory/members/<乱码ID>/memory.md`（12-21 14:30–15:14，合计 95.5 KB，含 3 个退役僵尸目录）被同时写入。
   - 根因：`prompt_bootstrap.go` 未给精确路径；残留 `workspaces/*/AGENTS.md`（且与根 `AGENTS.md` 冲突，仍在教 submit 两文件）与 `okr-development` Skill 仍在引导写旧路径。
3. **OKR 运行时硬依赖（必须先改代码再迁移目录）**：
   - `internal/okr/project_files.go:563-580` 的 `decorateConfirmed` 强制读取 `AGENTS.md`、`agents/main.md`、`memory/team.md`，缺失即返回 `fs.ErrNotExist`，`internal/okr/store.go:200` 直接报错导致 OKR 项目加载失败；
   - `internal/okr/confirmed_publish.go:259-263` 发布时校验这三个文件；`internal/okr/project_capabilities.go:84` 的 `seedProjectCapabilities` 会在保存时重新种回 `agents/main.md`，`L46-75` 的 `seedProjectWorkspaceLayout` 会重新种回 `workspaces/` 和 `materials/`；
   - `frontend/src/components/projects/okr/ProjectOkr.tsx:305` 的团队记忆 Tab 硬编码指向 `.roami/okr/memory`。

### 2.3 团队产物实测问题

实测 `swarm.db` `artifacts` 表（51 条）+ `/home/ai/codes/roami-promotion/materials/`（663 文件 / 34 MB）：
- `SubmitArtifact` 无唯一索引，同路径重复登记（`README.md` ×3、`script.md` ×2、`subtitles.srt` ×2）；
- 51 条中 15 条 `task_id` 为空（29%），35 条为历史非 HTML 噪音（68.6%），缺少 `kind` 分级和归档/撤回入口；
- 前端 `swarm-v2-acceptance.ts:176-193` 的 `dedupeArtifactsByPath` 仅按路径去重，会静默吞掉跨任务同路径记录；
- `materials/` 顶层日期与 `metrics/`/`tracking/` 混排，混入 8 个一次性排障 `.py` 脚本与根目录 0 字节文件 `]*`。

---

## 3. 已定稿设计：目录结构与核心契约

### 3.1 四条底层原则

1. **人机彻底分治（Slug 归项目，随机 ID 归宿主）**：项目工作区内只允许人类可读 ASCII Slug 与 `YYYY-MM-DD`，机器 ID 留在 `~/.roami/` SQLite 中。
2. **宿主先兼容、再迁移（零破坏）**：OKR 运行时（`internal/okr/` + `ProjectOkr.tsx`）先完成双路径兼容读取与停止回种旧文件，并过集成测试，之后才对现网项目执行目录迁移。
3. **不丢弃写入安全（原子写 + CAS + Owner 守卫 + 自动滚动）**：新 `MEMORY.md` 体系保留原子写、CAS、按月滚动归档与最新回滚点，只去掉无限堆砌的 64 位 SHA256 散落文件。
4. **框架业务中立**：产物硬拦截只覆盖宿主内部、Git 内部、明确密钥/凭据与构建缓存，不禁止代码脚本（`.py`/`.sh`），也不误伤 `.gitignore` / `.gitkeep` / `.env.example` 或空占位文件。

### 3.2 统一项目目录规范（终版定稿：`.roami/teams/<team-slug>/` + 每角色单文件）

除项目总纲 `AGENTS.md` 留在项目根目录（所有 Coding Agent 原生自动读取、随业务 Git 走）外，所有 Swarm 团队协作资产统一收口在 `.roami/teams/<team-slug>/` 下——既保证代码仓库零污染（一行 `.gitignore` 忽略 `.roami/`），又天然支持同项目多个 Swarm 并行隔离：

```text
<PROJECT>/
  AGENTS.md                               # 【项目级共享，放外面】产品事实、全局红线、代码规范
  docs/ / src/ ...                        # 【项目自身业务目录】

  .roami/                                 # 【Roami 协作空间，一行 .gitignore 隔离业务代码库】
    teams/
      <team-slug>/                        # 例：promo / website / qa（人眼可读，对应 swarm_catalog.slug）
        MEMORY.md                         # 团队共享记忆（固定 3 段，仅 Main 受管写，≤ 150 行 / 16 KB）
        archive/                          # 80% 触发自动按月滚动归档（YYYY-MM.md，按需创建）
        roles/
          <role-slug>/                    # 例：main / data / ops / x / bilibili
            AGENTS.md                     # 角色唯一文件：静态 SOP + 独享「## 实操经验沉淀」（≤ 200 行 / 16 KB）
            archive/                      # 角色经验超限滚动归档（YYYY-MM.md，按需创建）
        deliverables/                     # 本团队正式交付区（允许 submit 登记）
          YYYY-MM-DD/
            <role-slug>-<topic-slug>/     # 例：2026-12-22/x-agents-on-schedule/
              index.html                  # 主交付件（kind=deliverable）
              assets/                     # 支撑素材（不逐项 submit；确需登记用 --kind evidence）
          tracking/                       # 跨日持续样本
    okr/                                  # 可选：仅 OKR 项目存在（okr.json / dashboard / scripts / data / state）
    tmp/                                  # 一次性调试脚本与缓存（硬拦截 submit，随时可清）
```

> **多 Swarm 同项目隔离**：同项目建多个 Swarm 时（如 `promo`、`website`、`qa`），各自独立占有 `.roami/teams/<team-slug>/` 目录与独立的 `~/.roami/swarms/<swarm_id>/swarm.db`；OKR 通过 `swarmId` 精确绑定其中一个团队；跨团队 `submit` 硬拦截其他团队目录 `.roami/teams/<other-slug>/`。

---

## 4. 四大工程契约（逐项闭环评审缺口）

### 4.1 Slug 唯一范围、退役复用、名称解析与改名闭环

| 维度 | 精确工程实现 |
|---|---|
| **Slug 格式** | 严格匹配 `^[a-z0-9][a-z0-9-]{0,31}$`。显式 `--slug` 优先；`swarm` Skill 引导 Main 为中文名提供语义英文 slug。 |
| **未传 `--slug` 生成规则** | Main 角色固定 `main`；含 ASCII 词根自动 lowercase + 非 `[a-z0-9]` 折叠为 `-` + 去首尾 `-` + 截断至 32 位；纯非 ASCII 名称递增生成 `role-1`/`role-2`（成员）或 `team-1`/`team-2`（团队），CLI 输出建议使用语义 slug；冲突追加 `-2`/`-3`。**严禁回退成 `mem-*` / `sw-*` 随机 ID**。 |
| **团队 Slug 唯一约束（含空 `project_id`）** | `swarm_catalog` 加 `slug TEXT NOT NULL DEFAULT ''` 与两条局部唯一索引：<br>1) `CREATE UNIQUE INDEX idx_swarm_catalog_active_dir_slug ON swarm_catalog(project_dir, slug) WHERE archived = 0;`（**核心防护**：即便 `project_id = ''`，共享同一 `project_dir` 的任意两个活跃团队绝不冲突）；<br>2) `CREATE UNIQUE INDEX idx_swarm_catalog_active_proj_slug ON swarm_catalog(project_id, slug) WHERE archived = 0 AND project_id != '';`（同一注册项目下活跃团队唯一）。 |
| **成员 `slug` 与 `name` 同步改造（消除与 `name UNIQUE` 冲突）** | Migration 重建 `members` 表，**移除跨退役成员的表级 `name TEXT NOT NULL UNIQUE`**（原 `schema.go:49`），改为两条现役局部唯一索引：<br>1) `CREATE UNIQUE INDEX idx_members_active_slug ON members(slug) WHERE retired = 0;`<br>2) `CREATE UNIQUE INDEX idx_members_active_name ON members(LOWER(name)) WHERE retired = 0;`<br>**闭环效果**：① 退役成员同时释放 `slug` 与 `name`，重建同角色沿用同名（如「数据分析」+ `--slug data`）零冲突并自动继承 `roles/data/{AGENTS,MEMORY}.md`；② 现役成员在大小写不敏感维度上天然唯一，杜绝歧义。 |
| **统一成员解析 `ResolveMember(ref)`** | 取消 `GetMemberByName` 的静默 `ORDER BY ... LIMIT 1`（原 `instance_store.go:553-560`）：<br>1) 写操作/派单/发信等一律只查**现役（`retired = 0`）**：exact `id` → exact `slug` → `LOWER(name) = LOWER(?)`；<br>2) 仅历史只读查询在现役未命中时回查 `retired = 1`，若多条退役记录匹配同一 `LOWER(name)` 或 `slug`，返回明确 **`ErrAmbiguousMember`**（提示使用 exact `id`），绝不静默取第一条。 |
| **Slug 改名策略闭环** | **默认不可变（Immutable）**：非空 `slug` 禁止通过常规 `PATCH /swarms/:id` 或 `PATCH /members/:id` 改写（返回 `ERR_SLUG_IMMUTABLE`），防止静默留下孤儿目录。<br>仅提供显式受控命令 `roami swarm slug rename <new-slug>` / `roami swarm member slug-rename <member> <new-slug>`：事务校验新 slug 唯一 → 若旧目录 `.roami/teams/<old>/` 或 `roles/<old>/` 存在且目标目录**不存在**则原子 `os.Rename`（目标已存在则直接报错中止、不覆盖）→ 更新 DB。 |
| **存量回填与会话保护** | `schema.go` migration 自动为存量 `swarm_catalog` 和 `members` 幂等回填 `slug`（尊重上述两条局部唯一索引）；`terminal_driver.go` 新会话短命名 `sw-<team-slug>-<role-slug>-<4位>` **仅对新建会话生效**，存量 `members.session_id` 保持原值不改写，在线会话零中断。 |

### 4.2 记忆契约：宿主受管写守卫、原子滚动与 OKR 运行时兼容

#### A. 宿主受管记忆读写与容量硬治理（`roami swarm memory`）
不再仅靠 Prompt 约定「成员别写团队记忆」「别超 150 行」，新增轻量宿主接口与 CLI（`roami swarm memory read|write|append|compact --scope team|member [--member <ref>]`）：

1. **Owner 权限守卫**：
   - `scope=team`（`.roami/teams/<team>/MEMORY.md`）：仅 `author.role == "main"` 或 `human` 可写；普通成员调用直接返回 **`ERR_MEMORY_FORBIDDEN`**。
   - `scope=member`（操作 `.roami/teams/<team>/roles/<slug>/AGENTS.md` 中的 `## 实操经验沉淀` 区段，不另建独立个人 `MEMORY.md`）：仅 `author.slug == targetSlug`、`main` 或 `human` 可写，否则返回 `ERR_MEMORY_FORBIDDEN`。
2. **原子写 + CAS + 滚动归档 + 回滚保护**：
   - 写入支持 `expectedSha256`（CAS 防并发覆盖），通过临时文件 + `fsync` + `os.Rename` 原子落盘；
   - 写入前自动将上一版内容写入宿主内部 3 槽循环回滚点 `~/.roami/swarms/<swarm_id>/memory-rollback/<scope>.prev.{1,2,3}.md`（**不再在项目目录堆积 87 个 64 位 SHA256 文件**）；
   - **容量硬治理**：团队 `MEMORY.md` 软预警线 **80%**（`12.8 KB` / `120 行`），硬上限 **`16 KB` / `200 行`**（角色 `AGENTS.md` 同为 `16 KB` / `240 行`）。当写入超过 80% 时，宿主先按日期段与过期条目自动滚动归档至同级 `archive/YYYY-MM.md`；若滚动后仍超硬上限，直接返回 **`ERR_MEMORY_CAPACITY`**（含当前字节/行数与建议操作）。
3. **外部 Agent 旁路编辑的诚实边界与检测**：
   - 外部终端 Agent（Claude/Codex/mcode）与用户在共享工作区同属一个 OS 用户，宿主无法在内核层阻止其直接执行 shell 写文件。
   - 因此宿主采用「**主路径硬守卫 + 旁路漂移检测**」双保险：每次受管写入在 `swarm.db` 记录 `memory_digests(scope_key, sha256, bytes, lines, updated_ms)`；`roami swarm status` / `doctor` 与 Swarm UI 自动核对磁盘实际 SHA 与体积——若检测到非受管旁路篡改或超限，立即标红告警，并支持一键 `roami swarm memory compact` 或从回滚点恢复。

#### B. `MEMORY.md` 固定 3 段模板 & 冷启动规则
- **冷启动创建归属**：宿主不自动在普通代码库写空文件；角色 `AGENTS.md`（静态 SOP + `## 实操经验沉淀`）由 Main 搭建团队时写入；团队 `MEMORY.md` 在首次受管写入时按需创建；短期流水账归 `swarm.db`（任务板 + 群聊 + 产物表），**不另建个人 `MEMORY.md`**。
- **`prompt_bootstrap.go` 精确注入**：按 `swarm.slug` + `member.slug` 注入准确路径：
  - 项目总纲：`AGENTS.md`（如存在则先读）
  - 你的角色手册与独享经验：`.roami/teams/<team-slug>/roles/<role-slug>/AGENTS.md`（如存在则先读；跑通新命令或踩坑直接沉淀到末尾 `## 实操经验沉淀`，推荐走 `roami swarm memory append --scope member`）
  - 团队共享记忆：`.roami/teams/<team-slug>/MEMORY.md`（`role == "main"` 通过 `roami swarm memory --scope team` 维护；`role == "member"` **只读参考，勿直接改写**，需沉淀团队规则在群聊向 `@Main` 提议）
- **固定 3 段结构**：

```markdown
# <团队名 / 角色名> 记忆

## 现行口径与约束（长期保留，规则变化时就地改写）
- [YYYY-MM-DD] <仍在生效的口径裁定 / 边界约定 / 关键常量>

## 实操避坑与有效命令（跨会话复用，淘汰失效条目）
- [YYYY-MM-DD] <实测跑通的命令 / 踩坑与规避方法>

## 当前交接上下文（滚动覆盖，结单即清）
- 进行中任务：<TASK_ID / 简述 / 下一步>
- 外部阻塞 / 待拍板：<阻塞点与对应 @human 或依赖方>
```

#### C. OKR 运行时兼容改造（解决阻断项 #1）
为保证 Phase 2 迁移后 OKR 项目零报错、记忆页正常显示、保存不再回种旧文件，**Phase 1 必须同步改造 `internal/okr/` 与 `ProjectOkr.tsx`**：

1. **`internal/okr/project_files.go:563-580`（`decorateConfirmed`）与 `confirmed_publish.go:259-263`**：
   - 解析顺序改为双路径兼容：若 OKR 绑定了带 `slug` 的 Swarm v2 团队（或项目根下存在 `.roami/teams/<bound-team-slug>/MEMORY.md`），`ProjectFiles.TeamMemoryFile` 指向 `.roami/teams/<bound-team-slug>/MEMORY.md`，`MainInstructionsFile` 指向 `.roami/teams/<bound-team-slug>/roles/main/AGENTS.md`（若不存在则回退读旧 `.roami/okr/memory/team.md` 与 `.roami/okr/agents/main.md`）；
   - 当新路径尚未按需创建（`fs.ErrNotExist`）时，视为合法空态（`""`），**不再直接向 `store.go:200` 抛 `fs.ErrNotExist` 阻断整个 OKR 项目加载**；仍对真实 IO/权限/超限错误报错；
   - `confirmed_publish.go:259-263` 同步改为按解析后的现行路径校验。
2. **`internal/okr/project_capabilities.go:46-95`**：
   - `seedProjectWorkspaceLayout`（L46-75）：停止对新项目自动种出 `workspaces/README.md` 与 `materials/README.md`（仅在旧项目已有对应目录时保持只读兼容，不覆写也不新建）；
   - `seedProjectCapabilities`（L84）：当项目已使用 `.roami/teams/<team-slug>/` 布局（或绑定 Swarm v2）时，**不再重新种回 `.roami/okr/agents/main.md`**。
3. **`frontend/src/components/projects/okr/ProjectOkr.tsx:305`**：
   - 团队记忆 Tab 不再硬编码 `.roami/okr/memory`，改为读取 `workspace.projectFiles.teamMemoryDir`（基于绑定团队的 `.roami/teams/<bound-team-slug>`，未迁移老项目自动回退 `.roami/okr/memory`）。
4. **集成测试门禁**：新增 `internal/okr/project_files_test.go` 集成测试，构造**无 `.roami/okr/agents/main.md`、无 `.roami/okr/memory/team.md`、无 `workspaces/`** 的新布局 OKR 项目，验证 `Load`、`Save`、`Publish` 与记忆读取全部通过且不会把旧文件重新写回磁盘。

### 4.3 团队产物契约：业务中立红线 + 唯一约束 Upsert + 全链路 `kind`/`archived`

| # | 规则 | 精确实现（DB + Go Service + API + CLI + UI） |
|---|---|---|
| 1 | **收窄硬拦截红线（真正业务中立 + 跨团队防串台）** | `SubmitArtifact` 放行当前团队交付区 `.roami/teams/<current-team-slug>/deliverables/` 及项目常规业务路径，仅硬拦截 5 类通用红线（返回 `ErrInvalid`）：<br>• `.roami/okr/`、`.roami/tmp/`、`.roami/archive/`、`.roami/cache/` 等宿主内部状态目录；<br>• 其他团队的 `.roami/teams/<other-slug>/` 以及本团队非 `deliverables/` 下的 `.roami/teams/<current-team-slug>/{MEMORY.md,roles/,archive/}`；<br>• `.git/` 目录内部对象与配置；<br>• 明确密钥/凭据文件（`.env`、`.env.local`、`.env.production`、`*.pem`、`*.key`、`id_rsa`、`id_ed25519`、`credentials.json`）；<br>• 常见构建/运行缓存（`__pycache__/`、`node_modules/`、`.pytest_cache/`、`*.tmp`、`*.swp`、`*.bak`、`*~`）。<br>**不硬拦** `.py`/`.sh` 脚本、`.gitignore`/`.gitkeep`/`.env.example` 合法点文件与 0 字节占位文件；对 **0 字节文件** 或 **位于 `.roami/teams/<team-slug>/deliverables/` 之外的路径** 返回非阻塞 `warnings: string[]`（不阻断提交）。 |
| 2 | **`(task_id, path)` 唯一约束 + 事务 Upsert + 作者归属** | • **Schema**：`artifacts` 表新增 `kind TEXT NOT NULL DEFAULT 'deliverable' CHECK(kind IN ('deliverable','evidence'))`、`revision INTEGER NOT NULL DEFAULT 1`、`archived INTEGER NOT NULL DEFAULT 0`、`updated_ms INTEGER NOT NULL DEFAULT 0`、`updated_by_member_id TEXT NOT NULL DEFAULT ''`、`updated_by_member_name TEXT NOT NULL DEFAULT ''`；<br>• **唯一索引**：`CREATE UNIQUE INDEX idx_artifacts_active_task_path ON artifacts(task_id, path) WHERE archived = 0;`（`task_id` 列为 `NOT NULL DEFAULT ''`，SQLite 对空串 `''` 严格判等，因此无任务游离提交 `('', path)` 同样幂等去重）；<br>• **事务 Upsert**：使用 `INSERT ... ON CONFLICT(task_id, path) WHERE archived = 0 DO UPDATE SET sha256=excluded.sha256, bytes=excluded.bytes, summary=excluded.summary, kind=excluded.kind, updated_ms=excluded.updated_ms, updated_by_member_id=excluded.member_id, updated_by_member_name=excluded.member_name, revision=artifacts.revision+1`，并发安全零重复；<br>• **作者归属**：保留首次提交者（`member_id` / `member_name`、`created_ms`），同时记录最近修订者（`updated_by_member_id` / `updated_by_member_name`、`updated_ms`），UI 展示「原作者（由 X 修订 vN）」，彻底消除跨人覆盖歧义。 |
| 3 | **`kind` 与 `archived` 全链路输入/查询** | • **写入侧**：`SubmitArtifactRequest`（`service.go:158-165`）、`V2SubmitArtifactRequest`（`v2_client.go:241-247`）、HTTP `POST /artifacts`、CLI `roami swarm submit --file ... --summary ... [--task <ID>] [--kind deliverable\|evidence]`（`v2_commands.go:1466`，默认 `deliverable`，非法值报错）；<br>• **任务校验与自动绑定**：传 `--task` 时校验任务存在；未传 `--task` 且当前成员恰好有 1 个 `doing` 任务时自动绑定；<br>• **查询侧**：`ListArtifacts(ArtifactFilter)`（`instance_store.go:1408-1422`）、HTTP `GET /artifacts?task=&kind=&archived=&limit=`、`V2ArtifactFilter`（`v2_client.go:235-239`）、CLI `roami swarm artifacts [ls] [--task <ID>] [--kind all\|deliverable\|evidence] [--archived active\|archived\|all] [--limit N]`：<br>&nbsp;&nbsp;- 后端/CLI 默认 `archived=active`、`kind=all`（向后兼容且自动隐藏已归档噪音）；<br>&nbsp;&nbsp;- Web UI 默认传 `archived=active&kind=deliverable`，顶部提供切换器查看 `evidence` 与 `archived`。 |
| 4 | **统一复数 CLI `artifacts` + 归档/撤回** | 对齐 `v2_commands.go:33-34,2336` 既有复数命名：<br>• `roami swarm artifacts [ls] [...]`（裸命令保持列表兼容）<br>• `roami swarm artifacts archive <id>` / `unarchive <id>`<br>• `roami swarm artifacts rm <id>`（仅移出 DB，不删磁盘文件）<br>• 同时注册 `artifact` 作为便利别名指向同一路由，避免误输报错。<br>对应 HTTP 路由：`PATCH /artifacts/:id`（`{archived: true|false}`）与 `DELETE /artifacts/:id`。 |
| 5 | **前端去重键修正（防吞跨任务同路径）** | 改造 `frontend/src/components/swarm/swarm-v2-acceptance.ts:176-193`、`SwarmV2ArtifactPreview.tsx:63-65`、`SwarmV2Workspace.tsx:187-191`：将 `dedupeArtifactsByPath` 改为按 **`(artifact.taskId || '', normalizeArtifactKey(artifact, projectDir))`** 联合去重（并支持展示同路径多任务的 `taskId` 徽标），不再把不同任务的同路径记录合并为一条。 |

---

## 5. 全量代码影响面与落地路线图

### Phase 1：Go 后端 + OKR 兼容 + 前端 UI + 全量 Skill 副本（完整清单）

1. **Swarm 内核（`internal/swarm/`）**：
   - `schema.go`：migration 新增 `swarm_catalog.slug`（+ 双局部唯一索引）、重建 `members`（加 `slug`、拆 `name` 为 `LOWER(name)` 现役局部唯一索引、加 `slug` 现役局部唯一索引）、升级 `artifacts`（加 `kind`、`revision`、`archived`、`updated_ms`、`updated_by_member_id`、`updated_by_member_name`、`idx_artifacts_active_task_path` 唯一索引）、新增 `memory_digests` 表；存量数据幂等回填。
   - `types.go`、`catalog.go`、`instance_store.go`、`service.go`：实现 slug 生成/不可变校验/受控重命名、`ResolveMember(ref)`（含歧义报错）、`SubmitArtifact`（收窄红线 + `warnings` + 事务 Upsert + 自动任务绑定）、`ListArtifacts(ArtifactFilter)`、`ArchiveArtifact`、`DeleteArtifact`，以及 `MemoryService`（`read/write/append/compact` + Owner 守卫 + CAS 原子写 + 自动滚动归档 + 漂移检测）。
   - `prompt_bootstrap.go`：按 `swarm.slug` + `member.slug` 注入精确手册/记忆路径与 Main/Member 写权限。
   - `terminal_driver.go`：新会话短命名 `sw-<team-slug>-<role-slug>-<4位>`，存量 `session_id` 原样保留。
2. **OKR 运行时兼容（`internal/okr/`）**：
   - `project_files.go:563-580`、`confirmed_publish.go:259-263`：支持 `.roami/teams/<bound-team-slug>/` 与 `.roami/okr/` 双路径兼容读取，缺失不阻断加载。
   - `project_capabilities.go:46-95`：停止自动创建 `workspaces/`、`materials/` 与向新布局回种 `agents/main.md`。
   - `memory_archive.go`：保留 CAS/滚动机制，补强日期型长条目滚动能力避免再次卡死。
   - `skills/okr_template.go:7-8` + `skills/okr-development/package.files` + `skills/okr-development/assets/`：同步更新 `//go:embed` 声明与 SHA256 清单，确保 `go build` 与 `go test ./internal/okr/...` 全绿。
3. **API & CLI（`internal/api/swarm/`、`internal/cli/swarm/`）**：
   - `routes.go`、`v2_client.go`、`v2_commands.go`：补全 `--slug`、`--kind`、`--archived`、`warnings` 输出、`artifacts [ls|archive|unarchive|rm]`（含 `artifact` 别名）、`slug rename`、`memory read|write|append|compact`。
4. **前端 UI（`frontend/src/components/`）**：
   - `swarm/SwarmBuilderWorkspace.tsx`（L98-106、L254、L511-545）：替换旧 `memberGuideSlug`（允许中文）与硬编码 `agents/${slug}/AGENTS.md`，改读后端 `swarm.slug` / `member.slug` 指向 `.roami/teams/${teamSlug}/roles/${memberSlug}/AGENTS.md`，并保留老项目 fallback。
   - `swarm/swarm-v2-acceptance.ts:176-193`、`SwarmV2ArtifactPreview.tsx:63-65`、`SwarmV2Workspace.tsx:187-191`：去重键改为 `(taskId, normalizedPath)`；补 `kind`/`archived` 筛选、`revision`/修订者展示与归档按钮；接入 `FileView` 团队 `MEMORY.md` / 角色 `AGENTS.md` 预览及漂移告警横幅。
   - `projects/okr/ProjectOkr.tsx:305`：记忆 Tab 改读 `workspace.projectFiles.teamMemoryDir`（`.roami/teams/<bound-slug>`），老项目回退 `.roami/okr/memory`。
5. **全量 Skill 副本同步（确保 `TestEmbeddedSkillsMatchRepoSources` 通过）**：
   - 三份强一致副本（`internal/cli/skill/skill_test.go:215-237` 校验）：
     1. `internal/cli/skill/builtin/roami/references/swarm.md:56`
     2. `skills/roami/references/swarm.md:56`
     3. `agent-runtime/src/roami_agent/skills/roami/references/swarm.md:56`
   - 外加 `skills/swarm/SKILL.md` 及运行时 `~/.gemini/config/skills/{swarm/SKILL.md, roami/references/swarm.md}`。

### Phase 2：`roami-promotion` 实地整理与无损迁移（自动化引用校验门禁）

**严禁凭人工肉眼判断某个文件是否被引用！** 执行顺序严格锁定为 4 步：

1. **Step 0 · 全量只读备份**：打包项目至 `.roami/archive/backup-pre-migration-20261221.tar.gz` 并备份 `swarm.db` 与 `swarm-catalog.db`。
2. **Step 1 · 自动化引用扫描脚本（硬门禁）**：
   - 只读扫描以下全部引用源，生成规范化相对路径集合 `referenced-paths.txt`：
     - `~/.roami/swarms/sw-63020cb635af47eeb76d1025a865aa56/swarm.db` 的 `artifacts.path`（全表）；
     - `.roami/okr/data/{observations,reviews,connector-batches}.jsonl` 内所有 `evidence` / `evidencePath` 字段；
     - `.roami/okr/evidence/*.json`、`.roami/okr/state/current.json`、`.roami/okr/state/confirmed-revisions/*.json` 内所有相对路径引用；
     - `~/.roami/database/project-okr.db` 中项目 `2026-1103-1155-3q0c` 的全部证据路径。
   - 对迁移计划中每一个待移动/删除的候选文件自动做交集校验：**只要命中 `referenced-paths.txt` 或扫描源解析失败，立即中止该项并原地冻结**，并输出详细报告供人工复核。
3. **Step 2 · 执行受控迁移（仅在 Phase 1 上线部署后执行）**：
   - 通过受控命令将 `sw-63020cb635af47eeb76d1025a865aa56` 设为 `slug = promo`，5 名现役成员设为 `main / data / ops / x / bilibili`（**不改动存量 `session_id`**）。
   - 删除经扫描确认无引用的根目录 0 B 垃圾文件 `]*`。
   - 将 5 位现役成员的 `agents/*/AGENTS.md` 与 `.roami/okr/memory/members/<ID>/memory.md` 合流去重为每角色单文件 `.roami/teams/promo/roles/<slug>/AGENTS.md`（静态 SOP + 精炼 `## 实操经验沉淀`，压至 ≤ 200 行），更新 `members.mission`。
   - 从 `.roami/okr/memory/team.md` 与 `decisions.md` 提炼现行有效规则写入 `.roami/teams/promo/MEMORY.md`（通过 `roami swarm memory write` 建立基线摘要）；经 Step 1 验证无引用后，将旧 `workspaces/`、`agents/`、`.roami/okr/memory/`（含 87 个 SHA 快照与 3 个僵尸成员目录）、过时 `team.json` 与经确认无引用的 9 个排障 `.py` 脚本移入 `.roami/archive/legacy-202612/` 或 `.roami/tmp/legacy-scripts/`。
   - 历史 `materials/` 全量原地冻结；`swarm.db` 中 35 条历史噪音通过 `roami swarm artifacts archive` 标归档；`collect_metrics.py` 新产出路径切到 `.roami/teams/promo/deliverables/YYYY-MM-DD/data-metrics/`。
4. **Step 3 · 迁移后验收**：
   - 运行 `roami okr validate --project 2026-1103-1155-3q0c --strict`、`roami okr show`、`roami swarm status`、`roami swarm artifacts`，并在 Web UI 验证 OKR 看板、OKR 记忆页、Swarm 群聊、产物预览、在线成员会话全部正常且旧文件未被重新种回。

---

## 6. 已定稿决策记录

| 决策项 | 定稿方案 | 核心理由 |
|---|---|---|
| **1. 团队目录层级与位置** | **终版定稿**：统一收口进 `.roami/teams/<team-slug>/`（仅根 `AGENTS.md` 放外面） | 一行 `.gitignore` 零污染业务代码库，同项目多 Swarm 按 `<team-slug>` 天然物理隔离。 |
| **2. 手册与记忆结构** | **终版定稿**：团队 1 份 `MEMORY.md`（固定 3 段）+ 每角色 1 份 `roles/<role>/AGENTS.md`（SOP + `## 实操经验沉淀`）+ `roami swarm memory` 宿主守卫/CAS/滚动归档 + OKR 双路径兼容 | 消灭二选一与双重写入，短期流水账归 `swarm.db`，同时保留原子写、归档与 OKR 零断链兼容。 |
| **3. 产物校验严格度** | **终版定稿**：放行本团队 `.roami/teams/<slug>/deliverables/` 与业务路径，硬拦其他团队/宿主内部/Git/密钥/缓存 + `(task_id, path)` 唯一索引 Upsert + `kind`/`archived` 全链路 + 前端联合去重 | 保持框架业务中立，防止跨团队串台、并发重复与跨任务覆盖。 |
