# Phase 5：Project / Session / Swarm 空间投影与 GitHub PR 声望系统

> **前置依赖**：Phase 3（多片区）+ Phase 4（仿真指标）· **预计工期**：4–6 天
> **交付目标**：把 Roami 的 Project、并发会话、Swarm 团队单向投影到 3D 城市空间，并独立落地 GitHub PR 同步与「声望」里程碑体系。

## 1. 核心交付范围

### 1.1 独立 GitHub PR 同步与 `is_merge` 扩展（`internal/api/activity/`）
- 扩展 `git_commits` 表新增 `is_merge INTEGER NOT NULL DEFAULT 0`（兼容旧库自动迁移），让 Commit 结算精确排除合并提交。
- 新增轻量 `PRFootprintStore`（复用本机 `gh` CLI 或已配置 GitHub Connector，低频增量拉取并受 rate limit 保护），按 `(repo, number, action)` 幂等记录 authored / reviewed / merged PR；未登录 GitHub 时优雅降级为 0 PR 不报错。
- 接入「声望」只升不降里程碑门槛（合并 `+15`、Review `+4`，同步奖励信用点，单日上限 120），用于解锁高阶地标与远区批文。

### 1.2 Roami 实体单向只读空间投影（严守 `AGENTS.md` 边界）
- **零反向侵入**：所有绑定均存在 `town-state.json` 的 `DistrictBindings`（片区 ↔ Project）与 `BuildingBindings`（大楼 ↔ Project / Swarm），绝不向 `agent-runtime` 或 `sessmeta` 写任何城市字段。
- **Project → `16×16` 片区**：片区标牌显示绑定项目名，项目归档/删除时自动解绑但保留建筑；点击片区标牌跳回 `#/projects/:id`。
- **Session → 生产大楼入驻状态**：复用现有 `useSessionOverview()`，每栋生产大楼最多展示 4 个并发活跃会话（楼层光点 + 品牌色）；点击生产大楼可直达会话，跳转前保存相机坐标到 `view-state` 以便返回无缝恢复。
- **Swarm → 综合总部**：由玩家手动购买地标大楼后绑定活跃 Swarm，展示成员巡逻与点击跳回 Swarm 群聊；Swarm 结束后大楼保留为历史纪念碑。

## 2. 验收清单
- [ ] `git_commits` 自动迁移与 `is_merge` 过滤单测通过；`PRFootprintStore` 去重与离线降级单测通过。
- [ ] 项目绑定/解绑、删除项目后建筑保留、点击生产大楼跳会话再返回恢复相机视角实测通过。
- [ ] 架构边界审计（`scripts/dev/quality/check.sh`）确认 `agent-runtime` 零游戏耦合。
