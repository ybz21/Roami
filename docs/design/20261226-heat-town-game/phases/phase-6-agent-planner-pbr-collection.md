# Phase 6：Agent 蓝图规划师、三阶 PBR 进化与 207 图鉴终局

> **前置依赖**：Phase 4（体检数据）+ Phase 5（实体绑定）· **预计工期**：5–7 天
> **交付目标**：开放安全可控的 Agent 自定义建城（蓝图预览审批 + 区域锁），上线三阶模型进化（Detail/PBR/Motion）与 207 图鉴长线收集终局。

## 1. 核心交付范围

### 1.1 Agent 城市规划师与蓝图安全闭环
- `GET /api/town/telemetry`：输出当前供需瓶颈、缺电/拥堵点、可建空地与余额；对用户自定义 `label` 与项目名做长度截断与转义，防 Prompt Injection。
- `POST /api/town/blueprints`（多槽位、带 `id / baseVersion / TTL=24h`）：提供独立只读+提案权限的 `roami town` CLI/Skill（**规划师凭据禁止调用 `approve`**），拒绝触碰任何 `locked` 建筑。
- `POST /api/town/blueprints/:id/approve` & `reject`：前端在 3D 场景以半透明高亮网格预览 Agent 蓝图及预算清单；用户批准时服务端针对最新 `TownState` **全量重校验**（过期/余额不足/已被占返回 `409`），批准前自动拍 Undo 快照并写入审计日志。
- （可选，默认关闭）基于「有效完成任务」的算力回馈开关，严格日封顶。

### 1.2 建筑三阶美术进化与 173 款动效
- 后端 `/api/town/assets/*` 扩展按需代理缓存 `variants/detail/`（33.8 MB）与 `variants/pbr/`（90.4 MB），配 LRU 200 MB 上限与 SHA-256 校验。
- 玩家可通过 `PATCH /api/town/placements/:id` 将心爱建筑从 Tier 1 → Tier 2（`1.5×` 信用点 + 20 算力）→ Tier 3（`3×` 信用点 + 50 算力）升阶；叠加 `variants/motion/` 动画（173/207 款生效，缺失的 34 款静默静态降级）。

### 1.3 207 模型图鉴套装与脱敏明信片导出
- 上线「18 行业 207 模型图鉴」面板，集齐主题套装解锁永久外观滤镜（晴空 / 金秋日落 / 细雨星夜）。
- 支持一键导出 2048px 城市航拍 PNG 明信片（默认脱敏隐藏项目名、PR 标题与会话名）。

## 2. 验收清单
- [ ] 安全测试：规划师凭据调 `approve` 被拒（403）；蓝图触碰 `locked` 建筑被拒；过期蓝图与并发变更后批准返回 `409`；Undo 完整恢复快照。
- [ ] 三阶升阶后拆除按累计 `investedCredits` 退 50% 单测通过；34 款无 motion 模型升阶至 Tier 3 零报错。
- [ ] 明信片导出默认不包含任何敏感项目/会话文本，桌面端导出无显存溢出。
