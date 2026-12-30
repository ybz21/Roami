<!-- design-summary: 基于 Three.js 与 kayquer/kit-cidade-lowpoly（207 款 CC0 GLB 模型）的 Roami City 桌面端 3D 城建与正向仿真设计方案（Phase 0 口径收敛定稿） -->
# Roami City · 桌面端 3D 城建与世界仿真设计方案

> **文档状态**：`v2.0 · Phase 0 口径收敛定稿`（2026-12-29）· 已结合 [独立设计 Review（review.md）](./review.md) 清零全部 9 项 P0 口径与契约阻塞。
> **首期平台范围**：**仅桌面端（Desktop-only）**；手机端访问 `#/town` 时给出轻量桌面端提示，完整移动端适配延后至后续阶段。

## 单一事实表（Single Source of Truth）

全套文档与后续实现严格引用以下唯一口径：

| 维度 | 唯一口径 |
|---|---|
| **世界总尺寸** | `128 × 128` 格（16,384 格），虚构山海多中心大城（云湖 / 北岭 / 南湾 / 东海港，纯属虚构非真实地图） |
| **Chunk 与片区单位** | 统一 `16 × 16` 格为唯一片区（District）与流式 Chunk 单位，全图共 `8 × 8 = 64` 片区（无 8×8 嵌套子区） |
| **起步开放区** | 中心「云湖起步区」1 个 `16 × 16` 片区（Phase 1 仅渲染与开放此片区） |
| **世界空间换算** | `1 格 = 2 × 2` 世界单位（`TILE_UNIT = 2`），平地高程 `0`，山丘台地高程 `0.6` |
| **成长等级** | `Lv.1 → Lv.20`（20 级细粒度解锁，按累计建城经验 XP 升级） |
| **通货与状态（2+1+1）** | 2 种消耗资源（**信用点 `₵`** / **算力 `⚡`**）+ 1 个只累计解锁门槛（**声望 `★`**，Phase 2 接入）+ 1 个环境状态（**宜居度 `♥`**）；全局只保留 **等级 `Lv` / 宜居度 `♥` / 活跃热力** 三个状态词 |
| **唯一记账源** | 真实事件由 Go 后端账本**单轨一次性幂等入账**（基线日=开启玩法当日，不回溯 370 天老提交）；生产大楼飘字仅为事件回放展示，绝不二次发钱 |
| **地形权威源** | **Go 后端唯一权威**（按 `seed` 生成静态地形掩码表 + Golden Hash 单测），前端拉取同源数据 |
| **API 前缀** | 全部统一为 `/api/town/*`（走现有鉴权中间件）；`GET` 纯只读无写副作用 |
| **CC0 资产全量支持** | **100% 全量支持**上游 `kayquer/kit-cidade-lowpoly`（itch.io: `low-poly-city-kit`，CC0 1.0，锁 commit SHA）全部 **18 大类 207 款模型**：`models/` 共 **11.3 MB**（本地预置）、`detail/` 33.8 MB、`pbr/` 90.4 MB（按需缓存）、`motion/` **173/207**（34 个静态降级）；数据驱动自动入库，不遗漏任何品类 |

## 文档导航

- [设计总览（index.html）](./index.html)：整体定位、四大支柱与收敛后的 Phase 0–3 路线图。
- [产品与数值设计（product.html）](./product.html)：单轨经济与反刷边界、20 级与 64 片区解锁、数值附录（建筑表/公式/3 类样例账本）、实体映射与非目标（Non-Goals）。
- [207 款全量建筑与价格目录（catalog.html）](./catalog.html)（数据真源：[catalog.json](./catalog.json)）：18 大类 207 款完整 Lv.1–Lv.20 等级解锁、信用点/算力/声望定价、Tier 2/3 升阶价与地形占地筛选。
- [技术架构方案（tech.html）](./tech.html)：Go 权威地形与白名单矩阵、顶点色合批与真实渲染预算、Web Worker 仿真协议、`/api/town/*` 幂等/并发/蓝图安全契约。
- [视觉概念原型（prototype.html）](./prototype.html)：*注：本原型为 24×24 视觉与交互概念稿（已修复共享材质与多格占位 bug），不代表最终 `128×128` Chunk 流式性能架构与数值；开发与验收以 `product.html` / `tech.html` 为准。*
- [资源短缺 3D 可视化原型（shortage-prototype.html）](./shortage-prototype.html)：专项演示电力、算力、供水与道路断连 4 类短缺的 3D 视觉语言、轻度（70–99%）vs 重度（<70%）克制分层、昼夜切换熄灯对比、按需热力覆盖图层与点击告警一键补救闭环（含离线 2.5D 等轴降级）。
- [智能体市长 3D 交互原型（agent-mayor-prototype.html）](./agent-mayor-prototype.html)：全屏毛玻璃滨海未来城 3D 场景与右侧「AI 市长工作室」原型，演示三大审美流派切换、蓝图提案/授权托管双模式护栏、4 步标准 CLI 协议实时报文、3D 青色蓝图虚影预览、弹性落成施工与不可篡改审计一键撤销（30 FPS 封顶、含 2.5D 离线降级）。
- [设计 Review 归档（review.md）](./review.md)：本轮独立评审发现的 9 项 P0 与完整核查记录。

## 分阶段实施文档（6 个可独立交付 Phase）

每个 Phase 均可独立开会话/Swarm 执行并单独验收合并：

1. [Phase 1：Go 后端核心底座、权威地形与本地资产管线](./phases/phase-1-backend-and-assets.html)
2. [Phase 2：桌面端 3D 城建 MVP（云湖起步 16×16 片区）](./phases/phase-2-desktop-mvp-city.html)
3. [Phase 3：128×128 山海大世界 Chunk 流式加载、64 片区扩张与多格奇观](./phases/phase-3-world-streaming-districts.html)
4. [Phase 4：Web Worker 正向增益世界仿真与交通车流](./phases/phase-4-world-simulation.html)
5. [Phase 5：Project / Session / Swarm 空间投影与 GitHub PR 声望系统](./phases/phase-5-roami-entity-projection.html)
6. [Phase 6：Agent 蓝图规划师、三阶 PBR 进化与 207 图鉴终局](./phases/phase-6-agent-planner-pbr-collection.html)
7. [Phase 7：反向 WebSocket 隧道与实时 3D 城市观光（远期独立扩展）](./phases/phase-7-ws-tunnel-visiting.html)
