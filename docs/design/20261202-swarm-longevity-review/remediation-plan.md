# Swarm 与 OKR 长跑可靠性治理及「零 OKR」分阶段工作计划

> **配套文档**：[`report.md`](./report.md)｜[`architecture.md`](./architecture.md)｜[目录入口](./README.md)
> **制定日期**：2026-12-03（基线 `c6d0092f` + 首轮边界整改 W-00）
> **总追踪 Issue**：[#1287](https://github.com/ybz21/Roami/issues/1287)
> **目标**：分 **4 个阶段 / 11 个原子 Issue（1 Issue ≈ 1 PR）**，按「先止血防丢写/防变砖 → 再破长跑性能与断崖 → 再实现 Agent 框架零 OKR 清零 → 最后补齐交互与结构收口」的顺序稳步交付，支持多智能体按模块并行推进且尽量避免文件冲突。

---

## 1. 工程约束与执行原则

1. **一 Issue 一主题、按改动域并行**：每个 Issue 尽量收口在独立子系统（如纯 Go `internal/okr`、纯 Python `roami_agent/dispatch`、纯 `frontend/src`），Phase 1 的 4 个 P0 Issue 几乎零文件重叠，可完全并行。
2. **先立测试与隔离复现，再改状态机**：所有重启恢复、回执重投、SQLite 锁与 OKR 快照修复必须以 `scripts/dev/isolated-roami.sh <dir> <cmd>` 跑隔离测试，严禁碰触线上用户会话或生产库。
3. **严守「零 OKR」红线**：从本计划起，任何新增 PR 禁止向 `roami_agent/**`、`internal/cli/swarm/**`、`internal/agent/execution/**`、`frontend/src/components/{swarm,agent}/**` 引入 OKR / 社媒发布 / 每日运营业务假设。
4. **遵循 `AGENTS.md` 质量门禁**：Conventional Commits 提交规范、`scripts/dev/quality/check.sh full`、前端改动过 `npm run typecheck && npm run i18n:check && npm run hover:check && npx vitest run && npm run build` 与桌面+手机真机验收，每个 PR 经 `scripts/dev/pr-shot.sh` 附截图。

---

## 2. 阶段编排、依赖图与 Issue 总表

```mermaid
flowchart LR
    Base["前置：首轮拆包与 v38 迁移<br/>W-00（待合入）"]

    subgraph P1["Phase 1 · P0 止血（4 路可并行）"]
        W01["#1288 W-01<br/>OKR 丢写/32MiB/采集隔离"]
        W02["#1289 W-02<br/>Swarm 停机/回执/调度器/pause"]
        W03["#1290 W-03<br/>Socket 鉴权/工具旁路/信标"]
        W04["#1291 W-04<br/>前端切页/独立 Swarm 解耦"]
    end

    subgraph P2["Phase 2 · P1 长跑稳定性（3 路并行）"]
        W05["#1292 W-05<br/>SQLite 索引/64MiB/SSE/launch"]
        W06["#1293 W-06<br/>选模上限/分裂写/compact"]
        W07["#1294 W-07<br/>OKR 归档/Skill 预算/重入锁"]
    end

    subgraph P3["Phase 3 · Agent 框架零 OKR 清零"]
        W08["#1295 W-08<br/>后端能力归位/Schema/SPI/CI"]
        W09["#1296 W-09<br/>前端 Swarm & Agent 零 OKR"]
    end

    subgraph P4["Phase 4 · P2 交互补齐与结构收口"]
        W10["#1297 W-10<br/>群聊协议/成员管理/前端债"]
        W11["#1298 W-11<br/>三账本状态机/旧群/文档"]
    end

    Base --> W01 & W02 & W03 & W04
    W02 --> W05 & W06
    W01 --> W07
    W05 & W06 & W07 --> W08
    W04 --> W09
    W09 --> W10
    W08 --> W11
```

| 阶段 | 编号 | GitHub Issue | 优先级 | 核心主题 | 对应缺陷 ID | 主要改动域 | 状态 |
| :---: | :---: | :---: | :---: | :--- | :--- | :--- | :---: |
| **前置** | **W-00** | 本次 W-00 | P0 | 首轮拆包（`roami-agent` 入口恢复、`roami_publication` 拆出、`--application`、`v38` 表改名） | §4.1 | `agent-runtime/`、`internal/cli/agent/`、`arch-boundary-audit.py` | **已实现待合 PR** |
| **Phase 1**<br>P0 止血 | **W-01** | [#1288](https://github.com/ybz21/Roami/issues/1288) | **P0** | 修复 `team.md` 历史碰撞丢写、32 MiB 快照撕裂与单项目采集阻断 | O-C1, O-C2, O-H1, O-M1, O-M2, O-M5 | `internal/okr/`、`internal/api/projects/` | **已合入 main**（[#1302](https://github.com/ybz21/Roami/pull/1302)） |
| | **W-02** | [#1289](https://github.com/ybz21/Roami/issues/1289) | **P0** | 修复优雅停机标 `failed`、回执冻结丢失、调度器死亡与 `resume_work` 死锁 | S-C1, S-C2, S-C3, S-C4, S-C7, S-H6, S-H8, S-M3 | `roami_agent/{app,dispatch,storage}/` | **已合入 main**（[#1301](https://github.com/ybz21/Roami/pull/1301)） |
| | **W-12** | [#1299](https://github.com/ybz21/Roami/issues/1299) | **P0** | 持久化 Main/成员会话 `SESSION_TARGET_NOT_FOUND` 自动复活、`team.md` 自动滚动归档与连续失败告警 | Roami宣传实盘 7 大阻塞 #1/#2/#4 | `roami_agent/dispatch/`、`roami_okr/`、`internal/okr/` | 待开始 |
| | **W-03** | [#1290](https://github.com/ybz21/Roami/issues/1290) | **P0** | 封堵本地 Socket 身份伪造、`project_okr_update` 旁路与 Markdown 信标 | S-C6, O-H5, F-M1, O-M4 | `roami_agent/server/`、`roami_okr/`、`internal/cli/swarm/`、`frontend/src/components/markdown/` | 待开始 |
| | **W-04** | [#1291](https://github.com/ybz21/Roami/issues/1291) | **P0** | 修复切页卸载团队视图、`OkrProjectFiles` 失活、独立团队被 `/okr` 封死与选模卡死 | F-C1, F-C2, F-H1, F-H2, F-H3, F-H4 | `frontend/src/` | 待开始 |
| **Phase 2**<br>P1 稳定 | **W-05** | [#1292](https://github.com/ybz21/Roami/issues/1292) | **P1** | 补 SQLite 8 组索引、消 10Hz/1Hz 无效写、破 Claude 64 MiB 断崖、SSE 扇出与 `launch` 超时 | S-C5, S-H1, S-H2, S-H3, S-M1, S-M2, S-M4 | `agent-runtime/migrations/`、`roami_agent/`、`internal/agent/execution/` | 待开始 |
| | **W-06** | [#1293](https://github.com/ybz21/Roami/issues/1293) | **P1** | 修复选模/等待无限重试、Codex 崩溃、blocker 白名单、跨事务分裂写与 compact livelock | S-H4, S-H7, S-H9, S-M6, O-H6 | `roami_agent/{dispatch,storage,context}/`、`roami_okr/` | 待开始 |
| | **W-07** | [#1294](https://github.com/ybz21/Roami/issues/1294) | **P1** | 修复归档团队锁死主对话、Go/Python Skill 预算漂移与持锁跨进程重入 | O-H2, O-H3, O-H4, O-M3, O-L1 | `internal/okr/`、`internal/api/projects/`、`roami_okr/`、`workspace_files.py` | 待开始 |
| **Phase 3**<br>零 OKR | **W-08** | [#1295](https://github.com/ybz21/Roami/issues/1295) | **P1** | 11 个通用框架模块归位、Schema 去项目/渠道硬绑、6 窄 SPI 与后端 CI 红线 | §4.2–4.4 后端全部残留 | `roami_agent/`、`roami_okr/`、`migrations/`、`internal/cli/swarm/`、`internal/server/`、`arch-boundary-audit.py` | 待开始 |
| | **W-09** | [#1296](https://github.com/ybz21/Roami/issues/1296) | **P1** | 彻底清除前端 `components/{swarm,agent}` 的 OKR 耦合、去宣传硬编码与前端 CI 门禁 | §4.2 前端全部残留 | `frontend/src/components/{swarm,agent,projects/okr}/`、`arch-boundary-audit.py` | 待开始 |
| | **W-13** | [#1300](https://github.com/ybz21/Roami/issues/1300) | **P1** | 彻底移出 `agent-runtime/src/roami_publication` 下沉为项目 Skill/Connector，并完成「Roami宣传」自动运转端到端验收 | `roami_publication` 错放 + 北极星 Case | `agent-runtime/src/roami_publication/`、`case_build.py`、项目 Skills/Connectors | 已实现待合 PR（[验收记录](./w13-acceptance.md)） |
| **Phase 4**<br>P2 收口 | **W-10** | [#1297](https://github.com/ybz21/Roami/issues/1297) | **P2** | 补齐群聊协议渲染、成员增删/退休恢复、NULL 模型配置、`view-state` 与 `Race.tsx` 治理 | §3.1, F-H5, F-M2, F-M3, F-M4 | `frontend/src/components/{swarm,projects/okr}/`、`MobileNavigation.tsx` | 待开始 |
| | **W-11** | [#1298](https://github.com/ybz21/Roami/issues/1298) | **P2** | 统一轮次/回执/交接状态机、收编 `meta.db` 旧群、清理旧设计与硬编码 kickoff prompt | S-H5, S-M5, S-M6, O-M5 | `roami_agent/{storage,dispatch}/`、`dormant-prune.go`、`project_okr_legacy.go`、`docs/design/swarm/`、`prompts/` | 待开始 |

---

## 3. 分阶段详细落地规格

### Phase 1：P0 止血（优先连续合入，4 路可并行）

#### W-01 · [#1288](https://github.com/ybz21/Roami/issues/1288) `fix(okr): 修复 team.md 历史碰撞丢写、32 MiB 快照膨胀撕裂与单项目采集阻断`
- **关键改动**：
  1. `internal/okr/memory-append-receipts.go` & `memory-edit.go`：移除以 `memory/history/<sha>.md` 存在判定已生效的逻辑，严格以 `project_operations` 已完成回执 + 当前文件内容比对做幂等，确保 `B → A → B` 新操作键正确落盘。
  2. `internal/okr/project-files.go`：`confirmedSnapshot` 不再内嵌全量 `Evidence map[string]Workspace`，改为写入并按需读取 `evidence/<reviewID>.json`；先序列化并校验体积与完整性再原子替换 JSONL 和 `state/current.json`；为 `state/confirmed-revisions/` 增加保留数量/时间清理。
  3. `internal/okr/project-files.go` & `collector.go`：`Store.workspaces()` 单项目失败不中断遍历，按项目记录诊断错误，保证健康项目 `/api/okr` 与定时采集不受影响。
  4. `project-fact-receipts.go` / `project-operation-receipts.go` / `project-capabilities.go` / `overview.go`：为过期 `prepared` 操作定义失效终态；消除 `GET` 无锁写与 `updateMemory` 先解锁再读；`overview.go` 按 `CapturedAt` 排序计算基线与最新值。
- **验收**：`scripts/dev/isolated-roami.sh <dir> go test -count=1 ./internal/okr/... ./internal/api/projects/...` 覆盖上述 4 组隔离复现场景全部通过。

#### W-02 · [#1289](https://github.com/ybz21/Roami/issues/1289) `fix(swarm): 修复优雅停机失败标记、回执冻结丢失、调度器异常死亡与 resume_work 死锁`
- **关键改动**：
  1. `app.py`、`dispatch/scheduler.py`、`dispatch/runner.py`：启用 `jobs.lease_owner/lease_until_ms/lease_epoch`；优雅停机 `CancelledError` 保持/回退可恢复状态而非写 `state='failed'`；`dispatch.recover()` 增加 `tasks.state='verifying'` 恢复。
  2. `storage/swarm_coordination_results.py` & `swarm_completion_bridge.py` & `swarm_inbox_recovery.py`：以 `swarm_result_observations` 作为消费依据，允许在冻结后、观察前中断的回执被原 Main 重新接收；`swarm_inbox_recovery` 补 `turns.state='interrupted'`；`swarm_completion_bridge` 妥善处理非白名单错误。
  3. `dispatch/scheduler.py` & `app.py`：全部后台循环统一 `except Exception:` 记录告警并带退避继续（或经监督器拉起），杜绝单次 `sqlite3.OperationalError` 静默杀停调度器。
  4. `dispatch/swarm_work_control.py` & `storage/swarm_work_pause.py`：将 `swarm.work.pause` 升级为 `pausing → paused → resuming → done` 状态机，支持 `resume_work` 任意目标失败后的安全幂等重试；补 `waiting_user`/死批次/`dispatch_error` 超 SLA 看门狗巡检与升级。
- **验收**：隔离复现 `SIGTERM` 重启、冻结回执未观察即重启、`resume_work` 目标 2 失败重试、`sqlite3.OperationalError` 注入，pytest 全绿。

#### W-03 · [#1290](https://github.com/ybz21/Roami/issues/1290) `fix(security): 封堵本地 Socket 身份伪造、project_okr_update 权限旁路与 Markdown 外链信标`
- **关键改动**：
  1. `server/swarm_routes.py`、`dispatch/swarm_message_binding.py`、`internal/cli/swarm/`：为受管执行 run 签发 per-run/per-role 本地凭证（token/HMAC），服务端校验调用者角色与 `{taskId, runId}`，阻断成员伪造 `human`、同行 `yieldToMain` 或调用 `/control`。
  2. `roami_okr/{tools.py,swarm_tools.py,review.py}`：移除 `project_okr_update` 的 `memory`/`review` 旁路，强制经带宿主 `operationKey` 的专用工具；`sync` 与 `swarm_project_update(save)` 补全 `conversation_id` 校验。
  3. `frontend/src/components/{markdown,swarm}/` & `internal/okr/dashboard-markup.go`：Swarm Markdown 禁用外链图片自动请求并收紧本地文件 URI 改写；补齐 Dashboard HTML/CSS `xlink:href`/`poster`/`ping`/`url()`/`@import` 过滤。
- **验收**：越权伪造回归测试（Python/Go/Vitest）全部返回 403/409 或正确拦截。

#### W-04 · [#1291](https://github.com/ybz21/Roami/issues/1291) `fix(frontend): 修复切标签页卸载 Swarm、OKR 文件页失活、独立 Swarm 被 /okr 封死与选模卡死`
- **关键改动**：
  1. `useSwarmSnapshot.ts` & `Swarm.tsx`：移除 `usePageEffect` 内重置 `data = null`（仅在 `scope` 实际变化时清空），保留 DOM、弹窗与 WebGL 现场。
  2. `OkrProjectFiles.tsx`：`usePageEffect` 重新挂载 `visibilitychange` 时立即执行 `update()`。
  3. `AppRoutes.tsx` & `useProjectDirectory.ts`：独立 `#/swarm/<id>` 路由不等待也不受 `/okr` 目录失败影响。
  4. `SwarmTeamSettings.tsx`、`ProjectOkr.tsx`、`api.ts`、`useAgentThread.ts`、`OkrHtmlDashboard.tsx`、`dashboard-datasets.ts`：修复选模吞错永久禁用、共享 AbortController 误取消、SSE `status`/401/退避、HTML Dashboard 切页保活与日期过滤。
- **验收**：`npm run typecheck && npm run i18n:check && npm run hover:check && npx vitest run && npm run build` 全绿 + 桌面/手机实测切标签页与 `/api/okr` 500 独立 Swarm 场景。

---

### Phase 2：P1 长跑性能与健壮性

#### W-05 · [#1292](https://github.com/ybz21/Roami/issues/1292) `perf(swarm): 补齐 SQLite 高频索引、消除 10Hz/1Hz 无效写、破除 Claude 64 MiB 转录断崖与 SSE 扇出风暴`
- 补齐 8 组缺失索引 + 只读连接分离 + 停空闲 10Hz `MemoryJobs.scan()` 与 1Hz `CodingExecutor.record()` 写事务；`launch` 与 Go `flock` 加有界超时、`poll()` 有界并发；`internal/agent/execution/claude/report.go` 改为偏移/尾部增量读破除 64 MiB 静默断崖；SSE 按群合并增量推送并去 8MB 硬墙、`main()` 鉴权改轻量查询；control 退避 + 历史表留存 GC + `SwarmPlans.locks` 回收。

#### W-06 · [#1293](https://github.com/ybz21/Roami/issues/1293) `fix(swarm): 修复选模/等待无限重试、阻塞白名单过窄、跨事务分裂写与上下文压缩 livelock`
- 成员与 Main 选模及 `swarm_model_wait` 设最大重试上限、取消 API 与服务端 pending 投影，修 `attempts == 0` 逻辑错误与 Codex `KeyError: 'nativeLaunchKey'`；扩宽 `swarm_goal_checkpoint` 失败错误码白名单；合并 `verify/create/send` 事务并加固 `advance()`；`context.maintenance` 消除 `SOURCE_CHANGED` livelock 并补关键证据按需重载；修无 artifact 验收与 `swarm_goal_enable/revoke` 同 turn 键冲突。

#### W-07 · [#1294](https://github.com/ybz21/Roami/issues/1294) `fix(okr): 修复归档蜂群锁死主对话、Go/Python Skill 预算漂移与持锁跨进程重入`
- `project_main` 先复用既有 `project_mains` 再校验蜂群；Go/Python 统一 project+connector skills 总上限、重名与 UTF-8 及 memory 容量；团队绑定校验改按 Swarm ID 查询并移出 `.roami/okr/.lock` 排他锁；修复 `workspace_files.py` 符号链接解析与 `goal_schedule.py` 硬编码 `/usr/bin/python3`。

---

### Phase 3：Agent 框架「零 OKR」彻底清零

#### W-08 · [#1295](https://github.com/ybz21/Roami/issues/1295) `refactor(agent-runtime): 归位通用框架能力、Schema 去项目/渠道绑定并定义公开 SPI（零 OKR 后端清零）`
- 承接首轮 W-00：① 将错放在 `roami_okr/` 的 11 个通用框架模块及通用 `execution_routes.py` 迁回 `roami_agent/`；② 新迁移将 `swarm_groups` 改为不透明 `(scope_kind, scope_id)`，解除 `0025`/`0031` 的 `scope_project_id IS NOT NULL` 限制，抽离通用 `ActionApprovalLedger` 替代 `0027` 里的 `CHECK(channel IN ('x','bilibili'))`；③ 定义公开 `roami_agent.spi` 替换 `okr_facade` 原生 SQL 与 `runtime.py` 属性 monkey-patch；④ 清除 `roami_agent` 内 `publication_media` 特判与 `swarm.goal.daily` / `internal/cli/swarm/daily.go` / `agent-runtime.go` `retry-daily`；⑤ 升级 `arch-boundary-audit.py` 与 CI 独立框架测试门禁。

#### W-09 · [#1296](https://github.com/ybz21/Roami/issues/1296) `refactor(frontend): 彻底清除 Swarm 与共享 Agent UI 中的 OKR 耦合及 CI 门禁`
- 清除 `components/swarm/` 对 `okr-directory`、`/okr/legacy-swarm`、`project_main`、`.okr-*`、「本 OKR 的负责人」的全部依赖并向独立 Swarm 开放 Main/Review 模型配置；将 `components/agent/` 的 `okrContext`、OKR 错误码与 `#/okr/:id` 通知路由抽象为通用扩展槽位；移除 `OkrConfiguration.tsx` 硬编码 `ybz21/Roami` 宣传模板；将前端零 OKR 边界写入 `arch-boundary-audit.py`。

---

### Phase 4：P2 交互补齐与结构收口

#### W-10 · [#1297](https://github.com/ybz21/Roami/issues/1297) `feat(swarm): 补齐群聊协议渲染、成员管理/退休恢复、NULL 模型配置与前端规范治理`
- 群聊渲染作者身份、`kind`/`replyTo`/`revision`、执行回报与分页加载；消费 `retiredMembers` 补退休名单与恢复入口；补成员管理与 NULL 模型配置入口并展示失败 reason 码；归档加确认并统一文案；接入 `view-state.tsx` 替换全局 Map 与裸 `localStorage`；修复 `studio-scene.ts` 60fps 重排、整改 `Race.tsx` 与移动端返回栏、清理 5 个死组件与时区硬编码。

#### W-11 · [#1298](https://github.com/ybz21/Roami/issues/1298) `refactor(swarm): 统一轮次/回执/交接状态机、收编 metadb 旧群并治理历史文档与 Prompt`
- 收敛轮次/回执/交接三账本为单一权威状态机；`dormant-prune.go` 保护纯 native 成员台账、归档收编 `meta.db` 旧僵尸群、加固 `project_okr_legacy.go` 临时拷贝与 `ORDER BY`；标注 `docs/design/swarm/` 旧设计废弃并将硬编码 kickoff prompt 迁入 `prompts/` 模板化管理。
