<!-- design-summary: 后端会话内存占用实测归因（roami-term vs Agent）与不退出 Agent 的分层省内存方案 -->
# 后端会话内存占用排查与节省内存方案（Agent 零退出版）

> 采集时间：2026-12-21 17:30 CST | 宿主机：30 GiB RAM + 23.5 GiB Swap（15.5 GiB zram0 + 8 GiB `/swap.img`）

## 一、核心结论：谁是大头？

**绝对大头是具体的 Agent 进程，不是 `roami-term`**；但 `roami-term` 自身及周边基础设施也存在多处可立竿见影修复的内存膨胀与滞留问题。

1. **具体 Agent 进程占全部会话内存的 ~90%+（12.06 GiB RSS+Swap）**：
   - `minimax-code`：29 个进程（全部在 pane scope 内），**6.58 GiB**（RSS 4.85 GiB + Swap 1.71 GiB），单进程 300–660 MiB。
   - `agy`（Antigravity）：15 个 pane scope 内进程，**5.01 GiB**（RSS 4.44 GiB + Swap 0.54 GiB），单进程 300–735 MiB。
   - `claude` + `codex`：合计 **0.53 GiB**。
   - 全部 43 个 `roami-native-pane-*.scope` 合计占用 **`memory.current = 13.56 GiB` + `memory.swap.current = 2.59 GiB` = `16.15 GiB`**（含 Agent 及会话内 node/shell 等子进程）。
2. **`roami-term` 自身占 ~5.5%（744 MiB），但存在明显异常膨胀**：
   - 主生产 `roami-term`（PID 14177，22 个会话）单进程高达 **528.8 MiB RSS**。
   - 另有 **3 个旧版本 draining `roami-term`** 因上面挂着长期空闲会话无法退休，合占 **195 MiB**，并拖住 **4.4 GiB** 旧会话子树。
   - 根因在代码里已定位：`vtCell` 结构体 48 字节 + 真彩色字符串堆分配 + `appendScrollback`/`appendReplayLocked` 的 Go slice 头部引用泄漏。
3. **周边放大器与非会话因素**：
   - `roami _antigravity-start` 常驻 wrapper：24 个进程占 **214 MiB**（每会话多一个 ~9–23 MiB Go 进程）。
   - 测试/临时目录孤儿进程（`/tmp/Test...`、`roami-agy-focus-instance` 等）：43 个进程占 **284 MiB**（含 5 个测试 `roami-term`）。
   - 同机非会话大户：2 个本地 `llama-server` 占 **7.2 GiB**（几乎全在 Swap），`chrome` 占 **2.34 GiB**，直接把 23.5 GiB Swap 吃满到只剩 **312 MiB**，导致 `memory.reclaim` 全部因 `no-swap` 失效。

---

## 二、宿主机实测数据明细

### 2.1 全机进程按类别汇总（RSS + Swap）

全机概览：`Mem 20/30 GiB used (10 GiB available)`，`Swap 23.1/23.5 GiB used (312 MiB free)`，`zram0 15.3/15.5 GiB`，`/swap.img 7.8/8.0 GiB`。

| 类别 | 进程数 | RSS (MiB) | Swap (MiB) | RSS+Swap (MiB) | PSS (MiB) | 占全机比例 |
| :--- | ---: | ---: | ---: | ---: | ---: | ---: |
| `agent:minimax-code` | 27 | 4,970.9 | 1,755.8 | **6,726.7** | 4,673.0 | 23.7% |
| `agent:agy` | 17 | 4,541.5 | 547.9 | **5,089.4** | 3,834.5 | 17.9% |
| `browser/chrome` | 41 | 1,917.8 | 425.4 | 2,343.2 | 964.5 | 8.3% |
| `python` | 19 | 188.2 | 804.9 | 993.1 | 184.6 | 3.5% |
| **`roami-term`** | **7** | **689.6** | **54.1** | **743.7** | **689.5** | **2.6%** |
| `agent:claude` | 2 | 109.3 | 223.6 | 332.9 | 108.2 | 1.2% |
| `test/tmp-orphan` | 43 | 195.5 | 88.5 | 284.0 | 170.2 | 1.0% |
| `shell` | 126 | 44.7 | 204.3 | 249.0 | 18.6 | 0.9% |
| `node/frontend-dev` | 3 | 143.2 | 87.1 | 230.3 | 127.5 | 0.8% |
| `roami-wrapper(agy)` | 24 | 199.1 | 15.1 | 214.2 | 128.5 | 0.8% |
| `agent:codex` | 4 | 106.7 | 94.0 | 200.6 | 95.7 | 0.7% |
| `roami-server` | 3 | 188.1 | 10.2 | 198.3 | 173.1 | 0.7% |
| `roami-plugin-daemon` | 4 | 83.7 | 36.6 | 120.2 | 76.6 | 0.4% |
| `other`（含 2 个 `llama-server` 7.2 GiB） | 701 | 1,946.7 | 8,599.4 | 10,546.1 | 1,878.4 | 37.1% |

### 2.2 Live 会话空闲分布与多代 Host 滞留

当前 `roami session ls` 共 **42 个 `live` 会话**：

- **空闲时长分布**：
  - `< 10 分钟（活跃）`：21 个
  - `10 分钟 – 1 小时`：3 个
  - `1 小时 – 24 小时`：5 个
  - **`> 24 小时（僵尸/长闲置）`：13 个**
  - 合计 **50%（21/42）处于非活跃状态**，其中 **18 个闲置超 1 小时**，但背后的 Agent 进程（每个 300–700 MiB）全部常驻内存，估占 **5–7 GiB** 无效内存。
- **Host 实例碎片化**：42 个会话分散在 **6 个不同 `hostInstanceId`** 上（主 host 22 个，其余 5 个老 host 分别滞留 7/5/4/2/2 个），且发现 1 个 0 后代的老 `roami-term`（PID 1211746）及 5 个 `/tmp/Test*` 测试 `roami-term` 未退出。

---

## 三、代码级根因定位

### 3.1 Agent 侧：运行时未控堆 + 后台自动压缩未接通 + Swap 被挤满

1. **不同 Agent 的底层运行时默认策略极度偏“吃内存”**（已通过 `/proc/<pid>/maps` 实测确认）：
   - `minimax-code` 基于 **`/usr/bin/node`（Node.js / V8）**：默认堆上限高（4 GiB+），V8 在空闲时不积极收缩旧生代，导致 27 个进程每个常驻 380–660 MiB；
   - `agy` 基于 **Go runtime**（`[anon: Go: heap]`）：未设 `GOMEMLIMIT` 且默认 `GOGC=100`，堆按 2× live heap 膨胀、空闲页归还慢，导致 17 个进程每个常驻 300–735 MiB；
   - 部分 `agy` scope 内额外挂载了多份 `node`/MCP 子进程（最高单个 scope 达 1.39 GiB / 16 个进程）。
2. **自动内存守护循环未接线**：
   - `internal/memguard/throttle/memthrottle.go`（L2 总量闸）、`internal/memguard/pause/policy.go`（自动暂停）、`internal/memguard/relief/policy.go`（`memory.reclaim` + `/compact`）均已实现纯策略函数；
   - 但全仓检索显示 `ReclaimNativeSession` 和 `CompactNativeSession` 仅在手动 CLI/API 路径以 `automatic=false` 调用，**后台没有定时巡检驱动它们**。
3. **Swap/zram 通道被非会话进程堵死**：
   - 不退出 Agent 的前提下，**把空闲 Agent 的冷匿名页压入 zram（`memory.reclaim`）** 是最核心的物理 RAM 压缩手段（Node/Go 空闲堆压缩率通常 3:1~4:1，且切回会话微秒级透明解压、零中断）；
   - 但宿主机 23.5 GiB Swap 目前只剩 **312 MiB**（其中两个本地 `llama-server` 占了 7.2 GiB Swap），导致 `memory.reclaim` 直接返回 `no-swap` 失效。

### 3.2 `roami-term` 侧：单进程 528.8 MiB 的三个直接原因

1. **`vtCell` 过大且含堆指针**（[`internal/session/host/vt_screen.go`](../../../internal/session/host/vt_screen.go#L3-L13)、[`vt_csi.go`](../../../internal/session/host/vt_csi.go#L337-L348)）：
   - `vtCell` 大小 **48 字节**（含两个 16 字节 `fg`/`bg` `string`）。
   - `DefaultScrollback = 5000` 行，160 列 pane 单 scrollback 矩阵就占 `5000 × 160 × 48B = 38.4 MiB`，且每次 24-bit TrueColor SGR 都 `fmt.Sprintf` 分配新字符串，带来巨量堆对象和 GC 指针扫描开销。
2. **Go Slice 头部引用泄漏（两处）**：
   - [`internal/session/host/vt_screen.go`](../../../internal/session/host/vt_screen.go#L102-L108)：`s.scrollback = s.scrollback[drop:]` 未清空被裁掉区间的元素指针，底层数组扩容前被淘汰的 `[]vtCell` 行永远无法被 GC 回收，可额外放大 1.5×–2× 内存。
   - [`internal/session/host/pane.go`](../../../internal/session/host/pane.go#L225-L231)：`p.replay = p.replay[1:]` 同样把已淘汰的 `outputChunk.data` 留在 backing array 头部。
3. **无闲置/脱屏 Scrollback 裁剪**：
   - `roami-term` 同时为每个 pane 维护：5000 行 VT scrollback + 2 MiB `replay` 原始字节环 + 磁盘 `outputLog`。对于已脱离前端（`attached == 0`）且长时间无输出的 pane，三份历史同时常驻内存没有必要。

---

## 四、节省内存优化方案（原则：绝不退出 Agent 进程）

> **硬约束**：所有优化均保持 Agent 进程持续在线、不杀进程、不中断会话上下文。

### P0（收益最大，预计物理 RAM 立省 4–6 GiB）：打通「空闲主动 zram 压缩」闭环

**核心原理**：对空闲会话的 cgroup 主动写入 `memory.reclaim`，将长时间未访问的冷匿名页压缩进 zram。Node/Go 堆的 zram（zstd）压缩比通常为 **3:1 – 4:1**（500 MiB 空闲 Agent 压入后仅占 ~130–170 MiB 物理 RAM）；用户切回会话发消息时内核按页透明解压，**微秒级无感恢复、Agent 进程全程不退出**。

1. **先打通 Swap/zram 落点（前置条件）**：
   - 当前 `zram0`（15.5G）与 `/swap.img`（8G）已用 98.7%，主要被两个 `llama-server`（7.2 GiB）等非会话大户占满；
   - 为本地推理模型配置空闲卸载或独立 cgroup `memory.swap.max`，释放 Swap 空间；并确保 `zram0` 使用 `zstd` 压缩算法，为会话冷页回收保留充足压缩缓冲。
2. **在 `roami` 服务端接通后台内存巡检 Loop（每 30–60 秒）**：
   - **空闲主动压缩（Idle Reclaim，不等快 OOM 才动手）**：
     - 对 `attached == 0` 且空闲超过 **15 分钟**、当前内存 `> 128 MiB` 的 pane scope，按批温和触发 `memory.reclaim`（单轮上限 128–256 MiB，带冷却期，不阻塞主循环）；
     - 进程继续保持运行态，不发送任何退出/停止信号。
   - **高压软限兜底（Pressure Throttle）**：
     - 当整机 `MemAvailable < 15%` 时，启用已写好的 [`memthrottle.Plan`](../../../internal/memguard/throttle/memthrottle.go) 对最大内存会话温和压低 `memory.high` 迫使内核回收冷页；仅在极端濒临全局 OOM 时才触发 `mempause` 临时冻结并通知用户。

### P1（预计压低 Agent 自身堆内存 25%–35%，省 2.5–4 GiB）：运行时精准控堆 + 上下文压缩 + 共享子进程

**核心原理**：不退出 Agent，而是让每个活着的 Agent 自身“少占堆、及时把空闲堆还给 OS”。

1. **按 Agent 底层运行时注入省内存环境变量**（在 Roami 启动 Agent 的环境准备层统一注入，允许用户配置覆盖）：
   - **Node.js 类 Agent（`minimax-code`、`claude` 等）**：
     - 注入 `NODE_OPTIONS="--max-old-space-size=1024 --optimize-for-size"`（可配，默认 1024–1536 MiB）：限制 V8 老生代无节制膨胀并启用省内存 GC 模式；
     - 注入 `MALLOC_ARENA_MAX=2`：减少 glibc 多线程 malloc arena 碎片。
   - **Go 类 Agent（`agy` 等）及 `roami-term` / `roami` 自身**：
     - 注入 `GOGC=50` + `GOMEMLIMIT=384MiB`（`agy` 可配，如 384–512 MiB；`roami-term` 设 `128MiB`）：这是 Go 官方软内存上限，不会 OOM 杀进程，而是驱动 GC 在接近软顶时提前回收并更快通过 `madvise(MADV_DONTNEED)` 将空闲堆页归还 OS。
2. **接通空闲自动 `/compact`（从源头瘦身对话堆）**：
   - 复用已有的 [`CompactNativeSession`](../../../internal/runtime/memory_recovery.go#L278) 和 [`memrelief.EmptyPrompt`](../../../internal/memguard/relief/policy.go#L60)，在后台巡检中对**空闲且处于空输入提示符**、内存偏高的会话自动触发 `/compact`；
   - 后续将 `EmptyPrompt` 适配从 `claude`/`codex` 扩展到 `minimax-code` 和 `agy`（视其支持的压缩指令）。
3. **共享无状态 MCP Server，减少会话内重复子进程**：
   - 实测单个 `agy` scope 内挂了 16 个子进程（含 `node` 等）占到 1.39 GiB；
   - 将跨会话通用的无状态 MCP Server 改为本机共享常驻服务（HTTP/SSE），避免 40 个会话各拉一份重复的 `node`/`python` stdio 进程，预计每个会话可省 100–300 MiB。

### P2（零风险、完全不影响 Agent，预计立省 ~950 MiB）：`roami-term` 与 Roami 基础设施瘦身

1. **`roami-term` VT 与缓冲瘦身（529 MiB → < 80 MiB，省 ~450 MiB）**：
   - **压缩 `vtCell` 为无指针 16 字节结构（`noscan`）**：将 `fg`/`bg` 从 `string`（各 16B + 堆分配）改为紧凑 `uint32`（高 2 bit 区分 ANSI16 / 256色 / 24-bit RGB，低 24 bit 存色值），标志位打包进 `uint8`；`vtCell` 从 **48B → 16B**（直降 67%），且 0 指针免去 Go GC 扫描；
   - **修复两处 Slice 头部引用泄漏**：[`vtScreen.appendScrollback`](../../../internal/session/host/vt_screen.go#L102-L108) 与 [`managedPane.appendReplayLocked`](../../../internal/session/host/pane.go#L225-L231) 改用固定容量环形缓冲（或在裁切前 `clear` 已淘汰槽位）；
   - **无人观看 pane 自动收缩内存缓冲**：`DefaultScrollback` 降为 2000 行；当 pane 连续 10 分钟 `attached == 0` 且无输出时，将 `replay` 缩至 64 KiB、scrollback 缩至 500 行（全量历史已有磁盘 `outputLog` 兜底，前端重连按需读取）。
2. **消除 `roami _antigravity-start` 常驻进程（省 ~214 MiB）**：
   - 启动移交完成（`HandedOff`）后退出中继或 `syscall.Exec`，避免 24 个 `agy` 会话各多养一个 9–23 MiB 的 Go wrapper 进程。
3. **清理测试孤儿进程与滞留空 Host（省 ~284 MiB）**：
   - 为测试 `roami-term` / fixture 设置 `Pdeathsig: SIGTERM`，防止 `go test` 中断后在宿主机残留 `/tmp/Test*` 进程；
   - 修复 draining `roami-term` 在 `ActivePaneCount() == 0` 时未退出的边界条件（如本机 PID 1211746）。

---

## 五、分阶段落地路线与预期收益（全程不退出 Agent）

| 阶段 | 内容 | 改动范围 | 预计节省物理内存 | 风险 |
| :--- | :--- | :--- | :--- | :--- |
| **Phase 1（立即可做）** | `vtCell` 16B 无指针化 + 修复 `scrollback`/`replay` slice 泄漏 + 清理 43 个测试孤儿进程 + `roami-term` 设 `GOMEMLIMIT` | `internal/session/host/` | **~730 MiB**（`roami-term` 降 70–85% + 孤儿清理） | 极低（纯内部实现，有单测覆盖） |
| **Phase 2（核心降本）** | 接通后台巡检 Loop 实现**空闲主动 `memory.reclaim`（压入 zram）** + 配合解堵 Swap/zram + 空闲自动 `/compact` | `internal/runtime/`, `internal/server/`, `internal/memguard/` | **4–6 GiB 物理 RAM**（Agent 100% 在线无感解压） | 低（内核级透明压缩，不杀进程） |
| **Phase 3（源头控堆）** | 为 `minimax-code`（Node）和 `agy`（Go）注入运行时内存参数 + `_antigravity-start` 移交后退出 + 公共 MCP 共享化 | `internal/agent/startup/`, `internal/cli/spawn/` | **2.5–4 GiB**（新建/重启后生效） | 低–中（参数均支持配置覆盖） |
