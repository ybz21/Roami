<!-- design-summary: 主机监控插件（roam.host-monitor）从只读仪表盘升级为 CPU/内存归因与安全治理控制台 -->
# 主机监控插件（`roam.host-monitor`）CPU / 内存管理重构设计

> 交互式高保真原型：[prototype.html](./prototype.html)（支持暗/亮色切换、桌面/手机视口预览、分类归因筛选、会话压冷页/冻结、容器停止与孤儿清理交互演示）

## 一、现状痛点

结合当前 [`plugins/hostmonitor/`](../../../plugins/hostmonitor/) 与 [`HostMonitorPanel.tsx`](../../../frontend/src/components/plugins/HostMonitorPanel.tsx) 实测，现有面板存在四个核心短板：

1. **只有总量，没有归因**：能看到“CPU 22%、内存 16.2/31.0 GB、Swap 17.6/23.5 GB”，但完全看不出是谁吃掉了资源（是具体 Agent、`roami-term`、Chrome、Docker 还是 `/tmp` 孤儿进程）。
2. **Swap 与 zram 混为一谈，且缺少安全手段**：
   - 17.6 GB Swap 中实际 12.6 GB 在 `zram0`（zstd 7.5× 压缩仅占 1.9 GB 物理 RAM，属于良性压缩），真正拖慢响应的是 5 GB 磁盘 `/swap.img`，面板混成一条进度条极易误判；
   - 唯一的操作按钮是粗暴的“Swap 清空”（`swapoff -a && swapon -a`），在物理余量不足时反而会把机器拽爆。
3. **只看不治，无法管理 CPU / 内存**：
   - CPU 跑满时找不到元凶、无法一键冻结/降优先级；
   - 内存吃紧时无法针对高占用会话一键做无损 zram 压缩（`reclaim`）、`/compact` 或查看 `memory-patrol` 自动治理状态；
   - 无法直接清理 `/tmp` 测试孤儿进程或停掉闲置/异常 Docker 容器。
4. **空间利用与采集预算**：卡片网格存在空带（如网络卡片右侧留白），且重度进程扫描不能塞进 3s 高频 `stats` 轮询中。

---

## 二、设计目标与边界

- **核心原则**：从“哑巴仪表盘”升级为 **「看得清大头 + 管得住 CPU/内存 + 绝不误杀正常业务 Agent」** 的主机资源控制台。
- **采集与留存约束**：
  - 保持 `host-monitor.stats` 现有 JSON 字段完全向后兼容（`MobileHome`、底部状态栏、`HubPage` 零破坏）；
  - 遵守 `Refresh Budgets`：3s 轻量 `stats` 与 10s 按需 `breakdown` 分离，页面隐藏时自动暂停轮询；
  - **监控历史每日自动清理（硬约束）**：
    - 默认保留最近 **48 小时** 历史轨迹（支持 `15m / 1h / 6h / 24h / 48h` 切换），**每天自动清理超过 48h 的过期监控数据**（按自然日/48h TTL 自动裁切与删除旧文件，防止日志和历史点无限累积）；
    - 分层降采样：最近 15 分钟保留细粒度（3s，≤300 点），15m–48h 降采样为 1 分钟粒度（≤2880 点），总落盘体积恒定 `< 250 KB`；
  - 遵守 `AGENTS.md` 设计规范：纯 token、极简无多余外框、按钮全用 `.tt-act`、SVG 图标（`icons.tsx`）、全量 i18n、桌面 1280–3440px 与移动端自适应。

---

## 三、功能架构设计

### 3.1 顶部概览区（高密度、无空带）

1. **CPU 卡片**：
   - 保留总利用率、温度、负载（1/5/15m）与趋势线；
   - 新增 **CPU 压力（Linux PSI `/proc/pressure/cpu` `some avg10`）**，区分“正常满载编译”与“真正调度卡死”。
2. **内存 & Swap 卡片（核心升级）**：
   - 主数字明确区分 **已用 / 可用（`MemAvailable`）**；
   - **Swap 拆分为两层展示**：
     - **zram 内存压缩**：展示 `原始数据 → 实占物理 RAM（压缩比，如 12.0G → 1.9G · 6.3×）`；
     - **磁盘 Swap**：独立进度条，高于 50% 预警；
   - 主操作按钮改为 **「压缩空闲冷页」**（温和批量触发空闲会话 `reclaim`，绝不退出 Agent），原「清空 Swap」收进次级操作并加安全校验（当 `MemAvailable < DiskSwapUsed + 2GiB` 时禁用并提示原因）。
3. **GPU / 网络 / 磁盘**：按响应式栅格紧凑排布，消除右侧大片空带；无 GPU 时自动收起 GPU 卡片，把宽度还给 CPU/内存。

### 3.2 资源归因条（一眼看清谁是大头）

在概览区下方新增一行紧凑的 **内存 / CPU 归因分布条**（可切换看 `内存 (RSS+Swap)` 或 `CPU%`）：

- 自动将宿主机全部进程归类为 6 组：
  1. `Agent 会话`（按 `agy` / `minimax-code` / `claude` / `codex` 子标签细分）
  2. `roami-term`（区分活跃主 host 与 draining 老 host）
  3. `浏览器 (Chrome)`（含 `driver.mjs _daemon`）
  4. `Docker 容器`
  5. `测试与孤儿残留`（`/tmp/Test*`、`0-pane` 空 host 等）
  6. `系统及其他`
- 点击任一分类标签即可直接筛选下方排行榜。

### 3.3 可操作的 CPU / 内存治理列表（三视图 Tab）

支持按 **`CPU%` | `物理 RAM` | `RAM+Swap` | `Swap`** 排序与关键词过滤：

| 视图 | 展示字段 | 支持的安全动作（均经权限校验与操作反馈） |
| :--- | :--- | :--- |
| **会话（默认）** | 会话名、Agent 类型、状态（活跃 / 空闲时长 / 已冻结 / 软限中）、CPU%、物理 RAM、Swap、限额占比 | **压缩冷页**（`reclaim` 进 zram，不退出 Agent）、**整理上下文**（`/compact`，按支持态显示）、**冻结 / 恢复**（`cgroup.freeze`，瞬时刹住失控 CPU/内存）、**打开会话** |
| **进程 / 容器** | PID / 容器名、类型标签、状态（标记 `unhealthy` / 孤儿）、CPU%、RSS、Swap、命令行摘要（折叠详情） | Docker 容器：**停止（Stop，二次确认）**；普通/孤儿进程：**降优先级（renice +10）** / **终止（SIGTERM，二次确认）**；核心系统与活跃 `roami`/`roami-term` 进程内置防误杀锁 |
| **自动治理** | `memory-patrol` 后台巡检说明、在线会话数与 `memory.high` 节流会话数、`roami-term` 多代 host 状态（注：`memory-patrol` 手动立即巡检与历史回收计数接口作为后续宿主 API 增强） | **一键清理测试孤儿进程**（仅限 `/tmp/Test*` 与 0-pane 滞留 host，展示清单后确认） |

---

## 四、后端命令协议设计（`plugins/hostmonitor/` + 宿主 API 协作）

为保持插件职责清晰且遵守安全边界，**只读采集归插件，会话/进程治理复用宿主已有安全 API**：

1. **新增插件命令 `host-monitor.breakdown`**（10s 节流，仅面板可见时调用）：
   - 读取 `/proc/<pid>/{status,stat,cmdline,cgroup}`（按两次采样差分计算进程 CPU%）、`/sys/block/zram*/mm_stat`（零子进程直接读 zram 压缩率）、`/proc/pressure/{cpu,memory}`（PSI），以及可选 `docker ps`/`docker stats` 缓存；
   - 按 `roami-native-pane-*.scope` 聚合会话级 CPU/RSS/Swap，其余进程按类别分组返回：
     - `summary`: 按类别汇总（进程数、CPU%、RSS、Swap、PSS）
     - `zram`: `{ diskSize, origDataSize, comprDataSize, memUsedTotal, ratio }`
     - `psi`: `{ cpuSomeAvg10, memSomeAvg10, memFullAvg10 }`
     - `sessions`: Top 会话资源列表（含 `scope`、`pids`、`cpuPercent`、`rssBytes`、`swapBytes`、`frozen`）
     - `processes`: Top 30 进程列表（含分类、`orphan` 标记、`protected` 防误杀标记）
     - `containers`: 运行中 Docker 容器列表（含 `name`、`status`、`unhealthy`、`memBytes`）
2. **治理动作路由（复用现有安全链路，不重复造轮子）**：
   - 会话 `reclaim` / `compact` / `freeze` / `unfreeze` → 直接调用现有 Roami 会话内存 API（已有 cgroup 边界与审计）；
   - 新增受限主机动作端点（带白名单/防误杀校验与确认）：
     - `host-monitor.process-action`：`renice` / `terminate`（拒绝 PID 1、当前 `roami` server、有活跃 pane 的 `roami-term` 及系统关键进程）；
     - `host-monitor.container-stop`：`docker stop <name>`（仅允许停止容器，不提供 `rm`）；
     - `host-monitor.clean-orphans`：仅清理经路径白名单校验的 `/tmp/Test*` 孤儿进程与 `panes=0` 的 draining `roami-term`。

---

## 五、分阶段落地计划

| 阶段 | 交付内容 | 价值 |
| :--- | :--- | :--- |
| **Phase 1（看得清）** | `host-monitor.breakdown`（zram 压缩率 + PSI + 分类归因条 + 会话/进程/容器 CPU&内存排行）+ 紧凑无空带布局重构 | 打开面板 1 秒看清 CPU/内存/Swap 到底被谁吃掉 |
| **Phase 2（管得住）** | 会话行内一键 **压缩冷页 / 整理上下文 / 冻结恢复** + 顶部「压缩空闲冷页」替换粗暴「清空 Swap」+ `memory-patrol` 状态视图 | 不退出 Agent 即可在 UI 里安全降内存、刹住高 CPU |
| **Phase 3（清得掉）** | 受保护的进程 `renice`/`SIGTERM`、Docker 容器一键 `Stop`、测试孤儿与 0-pane host 一键清理（均带防误杀白名单与二次确认） | 彻底告别手工 SSH/脚本清理宿主机内存 |
