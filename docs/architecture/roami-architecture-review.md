# Roami 架构评审报告

- **评审基线**：`origin/main` @ `87c235d72`（2026-12-16）
- **方法**：程序化扫描（import 图、go vet、行数统计、模式匹配）+ 定点代码阅读；所有结论附文件/行号证据，可复核。
- **配套**：[整体架构图（HTML）](roami-architecture.html)

## 结论摘要

tmux 兼容层遗留问题（原第 1、2 条）已随 #1441 彻底移除，会话后端统一契约真正生效。当前主要架构债务集中在：**路径/配置职责分散**（存储、网关、CLI 各自为政）、**错误静默吞掉**、**modelgateway 链路无测试**、**并发全局状态无保护**，以及若干巨型文件。以下按优先级排列。

---

## 一、已解决（对照早期评审）

| 问题 | 状态 | 证据 |
|---|---|---|
| application 层 tmux 双分支，统一契约被绕过 | ✅ 已修复 | `internal/terminal/tmux` 整包删除；`BackendTmux` 全仓 0 残留（#1441）；`internal/application/session.go:25` 直接走 `Backend()` |
| 目录 `tmux` 包名 `runtime` 错位 | ✅ 基本修复 | 改为独立 `internal/runtime`，内部仅剩旧数据目录迁移（`runtime.go:58-86` 处理 `.roam`/`.ttmux` 别名），无 tmux 执行逻辑 |

---

## 二、遗留问题（早期评审，复查仍在）

### P1 · 路径职责不中立：metadb 为取路径依赖 runtime
- **证据**：`internal/metadb/metadb.go:61` — `Open()` 里 `rt := runtime.New()` 仅为取 `HomeDir/DataDir`；`internal/storage/layout.go:43` 已有中立的 `ResolvePaths` 但未被此处使用。`internal/runtime` 被 **57 个**文件 import（agent/execution 9、cli/swarm 6、cli/spawn 4、api/sessions 4…）。
- **影响**：存储层、CLI、API 全部吊在 runtime 包上；改名/合并路径逻辑要动 57 处。
- **建议**：把 `storage.ResolvePaths` 提为唯一路径入口，runtime 只保留 env 别名兼容；metadb 直接调 `ResolvePaths`。改动小、解耦面大。

### P2 · agent ↔ agents 双向包级耦合
- **证据**：`internal/agent` 引用 `internal/agents/*` 11 个文件（`internal/agent/execution/resident_tui_*.go` 每个 Agent 一个硬编码文件）；`internal/agents/*` 反向引用 `internal/agent` 5 个文件（`antigravity/launch.go`、`opencode/launch.go` 等）。
- **影响**：新增一个编程 Agent 要同时改两处；无法独立测试单侧。
- **建议**：抽 driver 注册接口，`agents/*` 实现、`agent/execution` 消费，消除反向依赖。

### P3 · go vet 76 处 unkeyed struct 警告长期存在
- **证据**：`go vet ./...` 输出 76 条 `struct literal uses unkeyed fields`，集中在 `modelgateway/accounting`、`routing`、`service`。
- **影响**：质量门禁（`scripts/dev/quality/arch-boundary-*.go` 等）不跑 `go vet` 或容忍告警，静态检查存在盲区。
- **建议**：一次性修掉（多为机械改动），并把 `go vet` 加进质量门禁。

### P4 · 巨型文件
- **证据**（Go，非测试）：
  - `internal/worktree/service.go` — 1873 行
  - `internal/cli/session/native_session_cli.go` — 1781 行（tmux 移除后反而增长）
  - `internal/session/host/vt.go` — 1343 行
  - `internal/remote/browser/screencast.go` — 1051 行
- **证据**（Python）：
  - `agent-runtime/src/roami_agent/dispatch/swarm_plans.py` — **2447 行**
  - `dispatch/runner.py` — 1128、`server/http.py` — 1107、`dispatch/tasks.py` — 1052
- **建议**：worktree 按生命周期/合并/会话家拆；native CLI 按命令族拆；swarm_plans 按计划构建/执行/对账拆层。

---

## 三、新发现问题

### P5 · 配置读取严重分散
- **证据**：`ROAMI_*`/`ROAM_*` 环境变量在 **122 处**直接 `os.Getenv`，散布 **74 个文件**；`internal/server/config` 存在但 CLI/runtime/api 各自裸读。
- **影响**：默认值、校验、文档（`configs/config.yaml.template`）无法单点核对；env 别名兼容靠人肉扩散，易漏。
- **建议**：收敛到单一 config 访问器（含默认值与校验），其余位置只接受注入。

### P6 · 关键路径静默吞错
- **证据**（`_ = err` 集中点）：
  - `internal/worktree/service.go` — 11 处
  - `internal/storage/legacy.go` — 11 处
  - `internal/sdk/state_store.go` — 11 处
  - `internal/sdk/overlay.go` — 10 处
  - `internal/agents/claude/model_input.go` — 10 处
- **影响**：storage/sdk 是持久化与状态关键路径，失败静默降级，线上排障困难。
- **建议**：按包分批处理：可恢复错误记日志/上报，不可恢复错误上抛；先做 `storage` 与 `sdk/state_store`。

### P7 · 轮询代替事件
- **证据**：裸 `go func()` 90 处；业务路径 `time.Sleep` 循环集中在 `internal/remote/browser/`（browser.go 3 处 100-150ms、screencast.go、lifecycle.go）、`internal/server/stream/stream.go:189`（400ms）、`internal/session/host/pane.go:487`（15ms）。
- **影响**：延迟叠加、空转开销、退出路径依赖 Sleep 超时。
- **建议**：browser 镜像优先改事件/回调驱动（CDP 本身支持事件流）。

### P8 · 包级可变全局状态无并发保护
- **证据**：`internal/agent/inventory/quota.go:169` `quotaResults`、`professional-version.go:18` `professionalVersions` 为包级匿名 struct（未见 mutex）；`professional.go:19,22` 裸 var `antigravityInstaller`/`mcodeInstaller`；`inventory/upgrade.go:21` 包级 channel。
- **影响**：配额/版本查询并发调用存在数据竞争风险。
- **建议**：封装为带 `sync.Mutex`/`atomic` 的小服务结构体，或改用请求内缓存。

### P9 · 测试盲区：modelgateway 整链与部分 CLI
- **证据**（无测试且 ≥3 源文件的包）：
  - `internal/modelgateway/catalog` — 7 文件
  - `internal/api/internal/apitest` — 7
  - `internal/modelgateway/httpapi` — 6
  - `internal/modelgateway/storage` — 3
  - `internal/cli/db`、`internal/cli/command`、`internal/agent/execution/output` — 各 3
- **影响**：modelgateway 同时是 go vet 警告重灾区（P3）与计费/路由核心，风险叠加。
- **建议**：先补 catalog/httpapi 的契约测试，再把 vet 修复与补测绑定提交。

### P10 · api 层绕过应用服务直摸内部
- **证据**：`internal/api` 有 5 个文件直接 import `internal/metadb`，2 个直接 import `internal/session`，绕过 `internal/application`。
- **影响**：业务规则出现第二条入口，应用层不变式可被旁路。
- **建议**：把直读改为经 application 服务方法；确需直读的（只读展示）在类型上收窄。

---

## 三点五、文件层级问题（第二轮扫描）

### F1 · 目录名与包名不一致：`internal/storage` 实际包名是 `metadb`
- **证据**：`internal/storage/layout.go`、`internal/storage/schema.go` 声明 `package metadb`；而目录 `internal/metadb/metadb.go` 也声明 `package metadb` 并 `import core "github.com/ybz21/Roami/internal/storage"`——两个不同目录顶着同一个包名，靠 import 别名 `core` 区分。`internal/storage/legacy.go`（499 行）与 `internal/metadb/legacyfiles.go`（78 行）职责重叠。
- **影响**：新人无法从路径推断包名；`storage` 与 `metadb` 两个"唯一数据库管理者"并存，正是 P1（路径职责）的根因之一。
- **建议**：合并为一处（保留 `internal/storage` 或 `internal/metadb` 其一），包名与目录对齐。

### F2 · 文件命名分隔符混用：下划线 279 vs 连字符 138
- **证据**：`internal` 下非测试 go 文件两种风格并存；同一目录混用最严重：`internal/modelgateway/service`（下划线 63 + 连字符 36）、`internal/okr`（26 + 25）、`internal/agent`（12 + 1，如 `antigravity-capabilities.go`）。
- **影响**：检索、补全、脚本匹配都要兼容两种模式；diff/rename 历史更易断。
- **建议**：Go 惯例用下划线；定一个脚本化 rename 提交统一，并加门禁禁止新增连字符命名。

### F3 · 平铺过度：单目录文件数失控
- **证据**（非测试 go 文件数/目录）：`internal/agent` 139、`internal/api` 124、`internal/modelgateway` 94、`internal/cli` 85、`agent/execution` 54、`session` 51、`modelgateway/service` 40（87 个 go 含测试）。
- **影响**：`internal/agent` 顶层同时放 6 个 Agent 的实现文件（claude.go/codex.go/opencode.go/pi.go/mcode.go/antigravity*.go），与 `internal/agents/` 子目录并存（见 F4）；`api` 顶层 19 个文件全是 `*_routes.go` + wiring，与 16 个 handler 子目录形成两层结构但归属模糊。
- **建议**：`internal/agent` 按 Agent 分子目录（与 F4 合并解决）；`modelgateway/service` 40 文件按 catalog/routing/accounting 已有子包收敛。

### F4 · `agent/` 与 `agents/` 一字之差双目录
- **证据**：`internal/agent/`（139 文件，含 execution 执行层）与 `internal/agents/`（claude/codex/opencode/pi/antigravity/mcode 六个驱动）并存，且互相 import（P2 已述）。目录名仅差一个 s，import 时靠 `agent`/`agentruntime` 区别符区分（`cmd/roami/server.go`）。
- **影响**：认知成本高，import 别名易错；两层职责（驱动定义 vs 执行编排）未在目录上表达。
- **建议**：`agents/` 更名表达职责（如 `internal/agentdriver/`）或并入 `agent/drivers/`，同时落 P2 的注册表方案。

### F5 · 测试 fixture/样例文件混在包根
- **证据**：`internal/api` 顶层混有 `project_fixture_test.go`、`session_activity_integration_test.go`、`storage_test_instance_test.go` 等集成测试，与 12 个路由文件同层；`internal/api/internal/apitest` 是测试辅助包但无测试文件（7 个源文件，见 P9）。
- **建议**：集成测试归入 `apitest` 包或 build tag 隔离；`apitest` 补最小自测。

### F6 · 顶层与 docs/scripts 层级基本健康，小问题
- 根目录仅 `start.sh`/`install.sh` 两个脚本外露（安装器入口，可接受）；`docs/` 与 `scripts/` 均已按 build/deploy/dev/install 分类。
- 唯一例外：`docs/architecture/`（本轮新增）与 `docs/design/`（37+ 个日期前缀设计目录）并存，设计文档与架构文档入口分离；建议在 `docs/README.md` 建立索引。
- `agent-runtime/` 作为 Python 子项目自带 src/tests/pyproject，层级清晰，无问题。

---

## 四、做得好的（本轮确认）

- 无 SQL 字符串拼接（`fmt.Sprintf` + SELECT/UPDATE/DELETE 0 命中）。
- 无 TODO/FIXME/HACK 欠账标记（0 命中）。
- gin.Recovery 在 `server.go:84` 与 `hub.go:22` 两条路由都挂载。
- Go 侧无 `recover()` 滥用（0 文件）。
- Go 单一认证边界、Python 助手经 roami CLI 派单、后端 Router 支持多宿主排空，分层意图清晰。

---

## 五、建议执行顺序

1. **P1 路径收敛** — 改动小、解开 57 文件耦合面，收益最大。
2. **P8 inventory 加锁** — 局部小改，消除并发风险。
3. **P3 go vet 清零 + 门禁加 vet** — 机械修复，防止回潮。
4. **P6 吞错分批治理** — 先 storage/sdk。
5. **P5 配置收敛** — 面广但机械，可脚本化推进。
6. **P9 modelgateway 补测**、**P2 driver 注册表**、**P4/P12 大文件拆分**、**P7 事件化**、**P10 api 旁路收口** — 按排期推进。
