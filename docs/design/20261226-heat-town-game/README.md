<!-- design-summary: 基于 Three.js 与 kayquer/kit-cidade-lowpoly（207 款免费 CC0 3D GLB 模型）的「Roami City 未来 3D 城建与世界仿真」收敛版设计方案与交互原型 -->
# 「Roami City · 3D 城建与世界仿真」设计方案（收敛版）

基于 **Three.js** 与公共领域资产库 **[kayquer/kit-cidade-lowpoly](https://github.com/kayquer/kit-cidade-lowpoly)**（CC0 1.0，207 个免费低多边形 `.glb` 模型），打造一套独立懒加载的 **3D 城市建造 + 底层世界仿真 + Agent 协同施工**玩法。

## 收敛后的核心架构（Review 定稿）

1. **3+1 未来通货经济（极简无负担）**：
   - **信用点 `₵`（唯一通用花费）**：由 Commit + 每日待办清零 + 城市税收产出，90% 建筑与铺路只花信用点。
   - **算力 `⚡`（AI 时代能源）**：由智能体会话 + 闲置 Token 产出，驱动生产大楼运转与雇佣 Agent 规划师。
   - **声望 `★`（只累计不消耗）**：由 GitHub PR 合并/Review 积累，达标永久解锁地标奇观与城市扩地批文。
   - **宜居度 `♥`（纯状态指标）**：由公园绿化与交通顺畅度计算，决定繁荣倍率与天气特效。
2. **正向增益型底层世界仿真（Web Worker）**：
   - 昼夜作息、R/C/I 人口就业、水电环卫管网与 A* 道路车流全部在独立 Worker 运行；供电/绿化充足带来 `100%→150%` 产出加成，缺电/离线仅降速至 `50%` 并发体检告警，**永不破产、永不塌房**。
3. **Agent 生产大楼 + 蓝图安全护栏**：
   - 真实运行的 Claude / Codex / 内置智能体入驻生产大楼并持续产出资源；Agent 帮用户建城统一走 **「体检诊断 → 3D 蓝图预览 → 用户批复（含区域锁与撤销快照）」**。
4. **长线无限成长（玩几个月/几年都玩不腻）**：
   - **20 级细粒度解锁**（207 款模型均匀拆分，每次升级解锁 8–12 款）+ **建筑三阶美术进化**（直接复用仓库自带 `models/` → `variants/detail/` → `variants/pbr/`+`motion/` 官方变体）+ **18 行业图鉴套装** + **满级开辟多座卫星浮岛/年度新城**。

## 文档导航

- [设计总览（index.html）](./index.html)
- [产品与数值设计（product.html）](./product.html)
- [技术架构方案（tech.html）](./tech.html)
- [真实 GLB 3D 交互原型（prototype.html）](./prototype.html)
