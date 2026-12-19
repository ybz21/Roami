# Swarm Skill 与统一构建 / 聊天调整（方案 B）

<!-- design-summary: 统一由 Swarm Main 承担普通 Swarm 与 OKR Swarm 的 0→1 搭建与 1→N 聊天调整，支持开局选主智能体与模型 -->

## 核心决策

1. **单一 Main 统一承担（方案 B）**
   - 取消旧 `OkrMainChat` 与 Swarm `Main` 的双脑割裂；从第 0 分钟起永远只有 1 个 Swarm `Main`。
   - **0→1 新建**：开局只需选 **Main 执行器 + 模型**、输入一句目标（可选是否附带 OKR 与数据看板），系统秒建只含 `Main` 的 Swarm v2 并进入左聊右预览分栏，由 `Main` 亲自通过 `swarm` Skill 逐步构建。
   - **1→N 聊天调整**：已有 Swarm（无论普通 Swarm 还是 OKR Swarm）点 `[聊天调整]`，左侧直连同一个 Swarm `Main` 会话（复用 `ExecutorSessionChat`，带 `渲染 / 终端` 切换），右侧实时预览最新状态。

2. **同时原生支撑「普通 Swarm」与「OKR Swarm」**
   - **同一组件、同一 Skill，按需挂接 OKR 模块**：
     - **普通 Swarm（默认无 OKR 负担）**：3 步构建（`1. 蓝图对齐` → `2. 团队与手册` → `3. 任务与定时`），右侧 2 Tab 实时预览（`团队` | `项目文件`）。
     - **OKR Swarm（挂接 OKR + 数据看板）**：5 步构建（`1. 蓝图对齐` → `2. OKR 目标` → `3. 数据看板` → `4. 团队与手册` → `5. 任务与定时`），右侧 4 Tab 实时预览（`OKR` | `数据看板` | `团队` | `项目文件`）。

3. **先聚焦桌面端**
   - 本期优先打磨桌面分栏构建与调整体验；通用 `swarm` Skill 同步至所有执行器目录。

## 交互原型

- [prototype.html](./prototype.html) — 桌面端可交互原型：包含 **新建普通 Swarm（0→1，3 步）**、**新建 OKR Swarm（0→1，5 步）**、**已有团队聊天调整（1→N，支持普通/OKR 切换）**，以及开局 **Main 执行器 + 模型联动选择**。
