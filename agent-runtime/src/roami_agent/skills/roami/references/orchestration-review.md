# 任务拆分、多模型路由、真环境验收与独立 Review 实战手册

当你面对**多模块、高风险或端到端**任务时，不要把自己当成孤立的单线程执行器。本手册说明如何利用 Roami 本机底座（`session fork`、`model`、`agent execution`、`swarm`、`chrome`、`adb`）完成**拆与配 → 实测验收 → 独立 Review → 清理收口**的工程闭环。

---

## 一、规模与模式门控（绝不为拆而拆）

| 任务规模与特征 | 正确模式 | 说明 |
|---|---|---|
| 单文件小修、明确问答、低风险改动 | **当前会话直接完成** | 严禁为了“显得专业”而硬拆子会话 |
| 可并行独立模块（如前后端）、大范围只读调研、高风险改动独立 Review、端到端实测 | **当前会话 + `roami session fork` 子会话** | 最常用编排模式；子会话挂在当前父会话下，用完清理 |
| 持续多轮、多角色分工、需群聊看板/任务板/记忆沉淀的项目级长期目标 | **`roami swarm`（见 `references/swarm.md`）** | 不要用一堆散 `fork` 会话冒充长期团队 |

---

## 二、先探测再配模：Harness × Model 动态路由

严禁在命令中硬编码过时或未核验的模型 ID。派活前先用两条只读命令摸清当前节点的真实可用能力：

```bash
# 1. 查看本机已安装的执行器（Harness）及支持状态
roami agent execution catalog --json

# 2. 查看本机网关已启用模型路由与免费池
roami model list --enabled --json
roami model list --free --json
```

### 2.1 任务特征 → Harness × Model 分层选型

| 子任务类型 | 模型能力档位 | 推荐通道与策略 |
|---|---|---|
| **架构设计 / 核心实现 / 疑难排错** | 高推理 / 代码主力模型（从 `--enabled` 选取） | 主会话或 `fork` + 独立 `git worktree` |
| **独立 Code Review / 方案 Challenge** | **异构模型家族**（与写代码模型不同） | 只读 `fork` + **异构 Harness**（如 Claude ↔ Codex），打破同源盲区 |
| **只读调研 / 日志排查 / 文档整理 / 批量校验** | 高速、低成本或 `--free` 免费池模型 | 只读 `fork`（不建 worktree），不浪费高配额度 |
| **Web / 真机端到端验收** | 具备视觉能力的模型（无视觉时用 DOM/脚本断言并如实说明限制） | 结合 `roami chrome` / `roami adb` / `isolated-roami.sh` |

### 2.2 各 Harness CLI 真实模型透传对照表

不同执行器 CLI 的传模参数并不统一，启动子会话执行器时严格按此表拼接：

| Harness (`executor`) | 交互式 CLI 传模型写法 | 避坑说明 |
|---|---|---|
| `claude` | `claude --model <MODEL>` | 支持网关路由模型与原生模型 ID |
| `codex` | `codex -m <MODEL>` | 参数是 **`-m`**，不是 `--model` |
| `antigravity` (`agy`) | `agy --model <MODEL>` | 首次使用可先 `agy --help` 核对当前版本支持 `--model` |
| `pi` | `pi --model <MODEL>` | 支持 `provider/model` 写法 |
| `mcode` | `mcode --model <MODEL>` | 走原生 profile，不经托管网关预检 |
| `opencode` | `OPENCODE_CONFIG_CONTENT='{"model":"<MODEL>"}' opencode` | **关键避坑**：根交互 TUI 拒绝 `--model` flag，必须通过环境变量注入 |
| `native` (`roami`) | `roami session new <名> --kind roami --model <MODEL> --task <任务>` | 由 Roami 原生运行时直接接管 |
| `roami swarm`（任意） | `roami swarm member add/switch <成员> --executor <E> --model <M>` | Go 宿主自动完成网关模型到各 Harness 原生模型 ID 的映射 |

---

## 三、任务拆分实战（`roami session fork` 标准闭环）

1. **拆分前先定契约与文件边界**：写代码的并行子任务必须明确各自负责的目录/文件与接口契约，禁止两个子会话并发改同一批文件。
2. **准备目录**：
   - 并行写代码：先建独立 worktree（`git worktree add .worktrees/<短名> -b <分支>`）。
   - 只读调研 / Review / 验收：直接复用当前工作目录，不建多余 worktree。
3. **派生并确认 shell 就绪（绝不把自然语言发给裸 shell）**：
   ```bash
   roami session fork "$ROAMI_SESSION" <短名> --dir <绝对目录> --detach --json
   roami session capture <子会话ID> --lines 30
   ```
4. **启动对应 Harness 并传模，等待就绪后下发结构化子任务包**：
   ```bash
   roami session send <子会话ID> '<按上表拼接的 Harness + Model 命令>'
   roami session capture <子会话ID> --lines 30
   roami session send <子会话ID> "目标：...；范围边界：只改 ...；必跑验证：...；完成后给出改动文件、验证命令与结果。"
   ```
5. **回收核验与清理**：
   - 用 `roami session capture <子会话ID> --lines 100` 核对真实产出与测试结果（结果不明先查产物与 `~/.roami/logs/<子会话ID>.log`，不盲目重开第二个会话）。
   - 主会话整合改动、清理不再需要的临时子会话：`roami session kill <子会话ID> --yes`（只清理自己创建的子会话，不动父会话或其他无关会话）。

---

## 四、真环境端到端验收

编译通过与单测绿灯只是底线，交付前按改动类型做真环境验证：

- **Web / 前端页面改动（`roami chrome`）**：
  - `roami chrome tabs` 查看或打开目标页，`roami chrome goto URL --target TAB_ID`。
  - 实际点击关键交互路径、检查控制台错误与布局溢出，必要时按仓库要求覆盖多视口并用 `roami chrome screenshot /tmp/verify.png --target TAB_ID` 留证。
- **Android / 移动端改动（`roami adb`）**：
  - `roami adb devices -l` 确认目标设备（多设备必带 `-s SERIAL`）。
  - 执行真实点按/滑动交互并截屏核对：`roami adb -s SERIAL exec-out screencap -p > /tmp/phone.png`。
- **Roami 自身 / 服务端改动**：
  - 统一使用隔离实例验证：`scripts/dev/isolated-roami.sh <测试目录> <命令...>`，测完用同一入口 `--stop` 清理；严禁拿用户活会话当测试夹具。

---

## 五、独立异构 Review 实战

同一上下文自审容易带着实现假设漏掉边界条件、漏改调用方或引入隐藏回归。对核心逻辑、跨模块重构、安全/权限/数据链路变更，在提交前主动做独立 Review：

```bash
# 1. 在当前目录起只读 Review 子会话（不建 worktree）
roami session fork "$ROAMI_SESSION" review-diff --dir "$(pwd)" --detach --json
roami session capture <子会话ID> --lines 20

# 2. 启动异构 Harness + 不同家族模型（例如主会话用 Claude/AGY，审阅用 Codex）
roami session send <子会话ID> 'codex -m <从 roami model list 选取的模型>'
roami session capture <子会话ID> --lines 20

# 3. 下发标准只读 Review 指令
roami session send <子会话ID> "请做只读 Code Review，不要修改任何文件。任务目标：<一句话需求>。请运行 git diff <base>...HEAD 查看全部改动，重点检查：1) 逻辑正确性与边界条件 2) 调用方/回归风险 3) 仓库规范与测试覆盖。按 Blocker（必改）与 Suggestion（建议）分级列出文件、行号与原因。"

# 4. 回收意见 -> 主会话逐条评估修复（不盲从误报）-> 必要时复核 -> 清理子会话
roami session capture <子会话ID> --lines 120
roami session kill <子会话ID> --yes
```

- **与「空闲自动互审」（`autoReview`）的衔接**：若开工准备已注明本次任务开启了「空闲自动互审」，宿主会在你空闲后自动安排另一 Agent 互审，常规改动无需手动重复起一轮 Review；仅在提交前需要定向深度审查（如架构/安全/复杂并发）时手动 `fork` 审阅。
