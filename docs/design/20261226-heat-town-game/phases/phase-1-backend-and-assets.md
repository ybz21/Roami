# Phase 1：Go 后端核心底座、权威地形与本地资产管线

> **前置依赖**：Phase 0 设计定稿（v2.0）· **平台**：后端（与桌面端契约对齐）· **预计工期**：3–5 天
> **交付目标**：不依赖前端页面，交付完整可单测的 `/api/town/*` 后端账本、Go 权威地形生成器与本地 CC0 GLB 资产管线。

## 1. 核心交付范围

### 1.1 Go 权威 `128×128` 地形生成器（`internal/api/town/terrain.go`）
- 按固定 `seed` 确定性生成 `128×128` 虚构山海大世界（`8×8 = 64` 个 `16×16` 片区），每个格子输出 `{terrain: grass|forest|water|sand|hill|ramp, elevation: 0|0.6, rampDir}`。
- 中心起步片区 `chunk_3_3`（云湖起步区，`x∈[48..63], z∈[48..63]`）保证 ≥ 70% 为可建平地、带一角湖面与初始十字主干道。
- 地形合法性白名单校验器：`grass|forest`（常规建筑）、`hill` 白名单（`energia/torre_celular`、`energia/parque_eolico`）、`ramp`（`residencial/casa_encosta`）、`water`（`trapiche` 需邻陆、`barco_pesca`、`ponte` 桥梁）。

### 1.2 跨模块只读端口与单轨幂等结算器（`ports.go` + `ledger.go`）
- 在 `internal/api/town/ports.go` 定义只读 `ActivitySource` 接口，在 `internal/api/wiring.go` 注入 `GitFootprintStore`、`DailyJournalStore`、`AIFootprintStore` 适配器（任一源异常时优雅降级）。
- 首次开启玩法记录 `baselineDay`（宿主本地时区 `time.Local`）并发放启动资金 `300 信用点`，**绝不回溯 370 天历史老提交**。
- 幂等结算规则：
  - Commit：每个新唯一 OID `+12 信用点`（自然日上限 `240`）。
  - 每日待办清零：当日 `total >= 1 && done === total` 一次性 `+30 信用点`（空待办不发、补签历史日不发）。
  - 对话/任务：每轮 `+6 算力`（自然日上限 `120`）。
- `SettledDays` 滚动保留近 60 天，防止存储无限膨胀。

### 1.3 状态持久化与 `/api/town/*` HTTP API（`store.go` + `handler.go`）
- 存储：原子写 `town-state.json`（带 `.bak` 备份）或复用 `internal/storage` SQLite；内置 `Version` 乐观锁与最近 1 份 Undo 快照。
- 接口清单（全部挂载在现有 `/api/*` 鉴权中间件下）：
  - `GET /api/town/state`（纯只读，返回 `ETag / version`）
  - `POST /api/town/settle`（显式增量结算，返回本次新增明细供前端飘字回放）
  - `GET /api/town/chunks/:cx/:cz/terrain`（`Cache-Control: immutable`）
  - `POST /api/town/buy`（必传 `operationId` + `version`，409 冲突检测，校验片区/地形/占位/等级/余额）
  - `PATCH /api/town/placements/:id`（旋转/搬迁/锁定）
  - `DELETE /api/town/placements/:id`（拆除未锁定建筑，退还 `floor(0.5 * investedCredits)`）
  - `POST /api/town/undo`（回滚 `balance/placements/roads/locks`，**绝不回滚 `settledDays`**；若有后续手动写操作则 409 失效）
  - `PUT /api/town/roads`（批量铺路/桥，单次 ≤ 64 格）

### 1.4 CC0 资产本地代理与目录生成脚本
- `GET /api/town/assets/*path`：白名单防穿越，优先读 `<dataDir>/town-assets/` 本地预置的 11.3 MB 基础 GLB，响应 `Cache-Control: immutable`。
- `scripts/town/gen-catalog.mjs`：锁定 `kayquer/kit-cidade-lowpoly` 上游 commit SHA + 仓库 `NOTICE`，**自动解析全部 18 大类 207 款模型**（含水务 18、能源 14、废弃物 6、公共服务 14、工业 14、公园 5、休闲 5、交通 3、住宅 27、商业 13、农业 8 及道路/地形/滨水/植被/车辆/家具/附件），实测每个 GLB 的 `Box3` 换算真实占地 `(w, h)`，合并中文名称与地形/属性覆盖表，可选执行构建期顶点色烘焙，输出全量 `town-catalog.json`（零手写硬编码）。

## 2. 验收清单
- [ ] Go 单测：默认 `seed` 地形 Golden Hash 稳定；地形×建筑白名单矩阵全覆盖；`baselineDay` 屏蔽历史 370 天提交；空待办不发钱；`operationId` 重放幂等；`version` 并发冲突返回 `409`；Undo 不回滚已结算收入。
- [ ] `go test ./internal/api/town/... ./internal/api ./internal/server` 全绿。
- [ ] 资产代理防 `../` 路径穿越测试通过。
