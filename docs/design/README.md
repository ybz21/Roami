# 设计归档

[Roami 文档索引](../README.md)提供现行架构和开发规范。这里收录设计提案、交互原型、修订与验收记录，按主题的建档日期从新到旧排列。

新主题使用 `YYYYMMDD-topic/`，在主题的 `README.md` 中链接设计、原型和验收记录即可；**无需在业务 PR 中手工修改下方表格首行**（避免并行 PR 在索引顶部冲突）。需要同步索引时运行 `node scripts/dev/design-index.mjs --write`（可选在主题 `README.md` 中添加 `<!-- design-summary: 一句话摘要 -->` 自定义「内容」列）。

## 按日期归档

<!-- BEGIN:DESIGN-INDEX -->
| 主题 | 设计入口 | 内容 |
| --- | --- | --- |
| 全局输入框高度与边距统一设计 | [20261225-unified-composer-layout](20261225-unified-composer-layout/README.md) | 全局统一手机与桌面对话输入框高度、内边距、外边距与状态条尺寸，消除空白冗余 |
| 浏览器自动化演进技术方案（借鉴 ego-lite） | [20261225-browser-automation-ego-borrow](20261225-browser-automation-ego-borrow/README.md) | 借鉴 ego-lite 的无 Runtime.enable 反风控、跨 iframe 统一 @ref 快照、单轮脚本批处理与人机接管协议，在不魔改 Chromium 的前提下演进 roami chrome 驱动 |
| 智能体会话浏览器与手机实时屏设计（大道至简版） | [20261223-session-device-screen](20261223-session-device-screen/README.md) | 智能体会话零负担归属浏览器与手机，自动弹屏/空闲收起并支持多形态实时观察 |
| 插件前后端分离架构设计（Plugin UI Decoupling） | [20261222-plugin-frontend-separation](20261222-plugin-frontend-separation/README.md) | 插件前后端分离架构设计：消除宿主前端硬编码面板，建立独立插件 UI 包 + Sandboxed Webview + Bridge SDK 机制 |
| 主机监控插件（roam.host-monitor）CPU / 内存管理重构设计 | [20261222-host-monitor-resource-control](20261222-host-monitor-resource-control/README.md) | 主机监控插件（roam.host-monitor）从只读仪表盘升级为 CPU/内存归因与安全治理控制台 |
| 后端会话内存占用排查与节省内存方案（Agent 零退出版） | [20261221-session-memory-optimization](20261221-session-memory-optimization/README.md) | 后端会话内存占用实测归因（roami-term vs Agent）与不退出 Agent 的分层省内存方案 |
| 项目内新建 OKR 与团队入口设计 | [20261221-project-okr-swarm-entry](20261221-project-okr-swarm-entry/README.md) | 项目详情页与左侧项目树新建 OKR / 团队（Swarm v2）交互设计 |
| 团队记忆、交付产物与目录 ID 治理方案（v4 · 终版） | [20261221-memory-artifact-governance](20261221-memory-artifact-governance/README.md) | 团队记忆、交付产物与目录/ID 命名规范治理方案（v4 终版：.roami/teams/<team-slug>/ 统一收口 + 每角色单文件 + 宿主受管守卫） |
| Swarm Skill 与统一构建 / 聊天调整（方案 B） | [20261219-swarm-skill-and-builder](20261219-swarm-skill-and-builder/README.md) | 统一由 Swarm Main 承担普通 Swarm 与 OKR Swarm 的 0→1 搭建与 1→N 聊天调整，支持开局选主智能体与模型 |
| Static website (GitHub Pages) | [20261218-static-website](20261218-static-website/README.md) | Static product website on GitHub Pages, bilingual, built from site/ and docs screenshots. |
| Go 原生极简 Swarm 内核技术设计与任务拆分 | [20261217-go-native-swarm](20261217-go-native-swarm/README.md) | Go 原生极简 Swarm 内核技术设计与 6 阶段任务拆分（每 Swarm 独立 DB、任意换框架/模型、共享目录并发、Idle Tick/Cron 与 OKR 极简接入） |
| 多形态发版打包方案（Release Packaging） | [20261216-release-packaging](20261216-release-packaging/README.md) | 四形态统一发版打包方案：完整运行包 + 启动脚本、Linux deb、macOS dmg（含菜单栏 Roami.app）与 Windows msi，统一只读载荷/可写环境边界、Windows 适配缺口审计、升级回滚契约、签名预留钩子与 CI 矩阵 |
| Swarm 极简群聊中间件与界面设计 | [20261215-swarm-minimal-chat](20261215-swarm-minimal-chat/README.md) | Swarm 极简群聊架构与界面重设计：后端收敛为轻薄 IM 中间件与自主常驻会话（chatState/autoWakePaused/增量 swarm.message/多成员 @/零登录 inbox&say），前端重设计为极简桌面两栏+按需抽屉与移动端适配。 |
| 三层会话驱动架构与单向边界门禁 | [20261210-session-driver-architecture](20261210-session-driver-architecture/README.md) | #1366 Phase 4 三层目录显性化（driver/{term,api} 分叉、session/recovery、terminal 底座、6 类独立 CLI agents）、catalog 暴露 driverMode 与单向静态边界门禁 |
| MiniMax Code 自定义模型与网关绑定 | [20261210-mcode-custom-models](20261210-mcode-custom-models/README.md) | MiniMax Code 在「能力 → 智能体 → 模型」复用模型网关与高级预设。覆盖保存、编辑、获取模型、应用、恢复、原厂模式和删除。「启动命令」接受 `mcode` 或可执行文件的绝对路径，可附加 `--model`。 |
| 工作区远端同步与本地基线恢复 | [20261209-worktree-remote](20261209-worktree-remote/README.md) | #1360 的超时预算、并发拉取、失败诊断与显式恢复 |
| Agent UI SDK 第三方嵌入方案 | [20261208-agent-ui-sdk](20261208-agent-ui-sdk/README.md) | 将 Roami 多智能体控制台产品化为可独立发布与远程接入的 Agent UI SDK（v2 升级：复用 Roami 原生对话+右侧文件内核、持久化会话列表与清空/新建、四层多用户隔离、上传 Skill 压缩包/目录与导入 MCP 配置）。 |
| 团队定时节拍 | [20261207-native-team-cadence](20261207-native-team-cadence/README.md) | Schema v51、宿主日历调度、团队脉搏配置与验收 |
| 全局定时任务 | [20261207-global-builtin-cron](20261207-global-builtin-cron/README.md) | 原生调度、兼容迁移、全局 CLI 与桌面和手机界面 |
| 持久目标驱动团队持续运转 | [20261206-persistent-goal-runtime](20261206-persistent-goal-runtime/README.md) | L0/L1/L2 外围框架架构、控制循环、健康脉搏看板原型与 8 个原子 Issue 拆解（PR #1327 已合入 main 04ef7c36） |
| 团队管理与聊天调整 | [20261204-swarm-management-chat](20261204-swarm-management-chat/README.md) | 启停与恢复守卫、模型回执、项目 Main 调整与桌面及手机原型 |
| 网络与传输当前链路 | [20261203-网络与传输状态](20261203-网络与传输状态/README.md) | 设置页显示本次 STUN、实时上下行与带宽口径；含可交互原型、打洞原理图与技术方案 |
| Swarm 与 OKR 长期运行可靠性评审 | [20261202-swarm-longevity-review](20261202-swarm-longevity-review/README.md) | Swarm/OKR/前端综合评审、Agent 框架「零 OKR」边界审计及 4 阶段 11 Issue 整改计划（#1287） |
| 仓库代码结构梳理与整改 | [20261201-repo-structure-audit](20261201-repo-structure-audit/README.md) | 全仓目录与依赖审计报告（Go/Python/前端/CI 门禁）及 3 阶段 16 PR 整改方案 |
| 产品层独立窗格分屏 | [20261126-workspace-pane-split](20261126-workspace-pane-split/README.md) | 独立 Terminal 个体、产品界面层 DOM 递归分屏（SplitTree）、原生跨行复制/全选/滚动与手机折叠原型 |
| Gemini CLI | [20261123-gemini-cli-agent](20261123-gemini-cli-agent/README.md) | Gemini CLI 的原始接入与验收，后续由 Antigravity CLI 接替 |
| 会话请求频率优化 | [20261121-session-request-budget](20261121-session-request-budget/README.md) | 请求来源、30 秒受控复现与分阶段降频方案 |
| 聚合监控与请求链路 | [20261121-aggregation-request-traces](20261121-aggregation-request-traces/README.md) | |
| 创建任务时的互审会话 | [20261120-review-session](20261120-review-session/README.md) | 审查 Agent、双向会话消息、按版本持续复审设计 |
| 三平台原生终端 | [20261120-native-pty](20261120-native-pty/README.md) | 跨平台 PTY 选型、Unix 宿主升级、tmux 能力迁移及 Windows 整包移植 |
| Agent 渲染视图宽度统一 | [20261119-agent-render-width](20261119-agent-render-width/README.md) | 所有 Agent 消息、输入及附属状态铺满可用宽度与桌面/真机验收 |
| 顶部标签选中态 | [20261119-active-workspace-tab](20261119-active-workspace-tab/README.md) | 内容侧强调线、标题强调与桌面/真机验收 |
| 后台任务确认与停止核对 | [20261116-task-confirmation](20261116-task-confirmation/README.md) | 停止检查重试、回报旁确认入口与桌面/真机验收 |
| 会话标签行尾间距 | [20261116-session-tab-spacing](20261116-session-tab-spacing/README.md) | 鼠标端动作紧邻排列、统一尺寸与桌面/真机验收 |
| 手机恢复会话后页面空白 | [20261115-手机页面空白](20261115-手机页面空白/README.md) | |
| 消息空摘要崩溃修复 | [20261115-inbox-null-summary](20261115-inbox-null-summary/README.md) | |
| 终端中文输入完整性 | [20261114-terminal-ime](20261114-terminal-ime/README.md) | |
| 会话与文件导航 | [20261114-session-file-navigation](20261114-session-file-navigation/README.md) | 智能体 Logo 与会话名直达对话，有打开文件时才显示下拉，含历版快照（未改产品） |
| 移除独立 DeepSeek Harness | [20261114-remove-deepseek-harness](20261114-remove-deepseek-harness/README.md) | 撤下执行器与适配，保留 API 模型和通用注册机制 |
| 页面状态保留与统一仓库 | [20261113-文件工作区状态](20261113-文件工作区状态/README.md) | 主导航页面保留、后台活动暂停与桌面 / 真机验收 |
| 旧会话记录分批加载 | [20261113-transcript-paging](20261113-transcript-paging/README.md) | 最新 50 条首屏、向前游标分页、只读历史身份校验与桌面/真机验收 |
| 团队一键暂停与恢复 | [团队一键暂停与恢复](20261113-team-work-pause/README.md) | 团队操作入口与验收 |
| CLI 帮助统一 | [20261113-cli-help](20261113-cli-help/README.md) | 同一帮助结构、子命令参数与隔离回归 |
| 关闭会话合入状态 | [20261112-worktree-merge-status](20261112-worktree-merge-status/README.md) | 关闭预检即时同步远端、离线本地状态刷新与隔离回归 |
| 首页委派任务与对话排版 | [20261112-home-delegated-activity](20261112-home-delegated-activity/README.md) | 委派工具步骤收在详情；正文阅读排版、紧凑输入区与整行任务导航 |
| 首页上下文自动整理与历史检索 | [20261112-home-context-lifecycle](20261112-home-context-lifecycle/README.md) | 第一期后端：近期窗口、工作简报、日归档和原文检索；未部署 |
| DeepSeek Harness 与 Agent 注册（历史） | [20261112-deepseek-harness](20261112-deepseek-harness/README.md) | 主机统一列表、单次执行能力与桌面/真机验收 |
| 压缩状态反馈 | [20261112-compact-status](20261112-compact-status/README.md) | 状态行反馈、按需读取摘要与手机全屏详情，修复重复清空造成的闪烁 |
| 浏览器导航等待与卡死检测 | [20261112-browser-navigation-recovery](20261112-browser-navigation-recovery/README.md) | 慢导航保留连接、超时恢复、新标签回执与桌面/手机验收 |
| 普通回复预览与问题卡交付 | [20261111-streamed-reply-and-question](20261111-streamed-reply-and-question/README.md) | |
| 技能市场失败恢复 | [20261111-skill-market-recovery](20261111-skill-market-recovery/README.md) | 原请求重试、错误原因与桌面/手机验收 |
| Bash 命令执行与最终回复交付 | [20261111-shell-capability-admission](20261111-shell-capability-admission/README.md) | |
| 设置智能体入口整理 | [20261111-settings-agent-navigation](20261111-settings-agent-navigation/README.md) | 去掉旧模型入口、统一记忆迁入 Roami、旧链接兼容与桌面/真机验收 |
| 会话创建与关闭反馈 | [20261111-session-creation-loading](20261111-session-creation-loading/README.md) | |
| 会话关闭首次点击反馈 | [20261111-session-close-feedback](20261111-session-close-feedback/README.md) | 检查状态即时反馈、等待请求去重、失败重试 |
| 热门技能与本机 Agent 安装 | [20261111-popular-skills](20261111-popular-skills/README.md) | skills.sh 热门榜、固定版本审核、本机与全部 Agent 安装 |
| 导航顶栏全屏入口 | [20261111-navigation-fullscreen](20261111-navigation-fullscreen/README.md) | |
| 派生任务提示词与 Main 回复 | [20261111-derived-task-prompts](20261111-derived-task-prompts/README.md) | Markdown 任务置顶、旧执行校验兼容与回复交付记录收拢 |
| 简洁返回按钮 | [20261111-back-navigation](20261111-back-navigation/README.md) | 统一左向 Chevron、无文字按钮、辅助技术名称与触控命中区 |
| 会话进程与内存管理 | [20261110-session-processes](20261110-session-processes/README.md) | |
| 会话关闭阻塞 | [20261110-native-close-blockers](20261110-native-close-blockers/README.md) | 原生会话保留未知历史归档，分离 HEAD 工作区支持确认和清理 |
| Python 测试缓存与检查范围（#728） | [20261109-python-cache-scope](20261109-python-cache-scope/README.md) | |
| 长期会话增量整理 | [20261109-incremental-context](20261109-incremental-context/README.md) | 复用有效摘要、保留完整来源与记忆版本校验 |
| 受管会话的停止对账 | [20261108-session-stop-reconciliation](20261108-session-stop-reconciliation/README.md) | |
| 原会话续派的启动前诊断 | [20261108-session-claim-diagnostics](20261108-session-claim-diagnostics/README.md) | |
| OKR 发布后的动态取数 | [20261108-okr-publication-data](20261108-okr-publication-data/README.md) | 项目 SQLite 发布登记、稳定集合来源与 Main 确认边界 |
| 受管命令与普通 Shell 的边界 | [20261108-managed-command-context](20261108-managed-command-context/README.md) | |
| 文件选择后的异步读取 | [20261108-browser-upload-bytes](20261108-browser-upload-bytes/README.md) | |
| 任务创建与关闭异步化 | [20261108-async-task-lifecycle](20261108-async-task-lifecycle/README.md) | 持久受理、后台准备与清理、草稿恢复及桌面／手机实现验收 |
| 会话内存误杀与恢复 | [20261107-memory-scope-recovery](20261107-memory-scope-recovery/README.md) | 两次退出原因、原对话恢复与测试限额隔离回归 |
| 后台任务详情展示 | [20261106-task-detail-polish](20261106-task-detail-polish/README.md) | 结果优先、命令用途、窄栏溢出修复与桌面/真机验收 |
| 关闭会话后的 worktree 清理 | [20261106-session-worktree-cleanup](20261106-session-worktree-cleanup/README.md) | 断连收尾、已关闭会话重试与 squash 恢复回归 |
| 会话同等展示 | [20261105-task-session-separation](20261105-task-session-separation/README.md) | 统一会话列表与聊天入口，关闭会话后任务独立留存 |
| 会话列表精简 | [20261105-session-list-metadata](20261105-session-list-metadata/README.md) | 侧栏只保留会话身份与状态，分支与目录集中到顶部查看 |
| Python 与 Skill 检查分流 | [20261105-python-check-scope](20261105-python-check-scope/README.md) | 完整 PR 范围、共享依赖回退与发布回归 |
| Main 普通 CLI 参数与调用拒绝 | [20261105-main-cli-arguments](20261105-main-cli-arguments/README.md) | 普通参数、真实模型提醒闭环与桌面/真机验收 |
| 工作区标签恢复当前页面 | [20261104-tab-page-memory](20261104-tab-page-memory/README.md) | |
| 侧栏会话派生层级 | [20261104-sidebar-session-identity](20261104-sidebar-session-identity/README.md) | 项目下的父、子、孙会话导航 |
| OKR 活动场景与项目归属 | [20261104-okr-studio-project-ownership](20261104-okr-studio-project-ownership/README.md) | 历史场景、归属修复与分工验收 |
| OKR 固定主智能体与目录 | [20261104-okr-main-workspace](20261104-okr-main-workspace/README.md) | 持久负责人、目录归档与会话收拢 |
| 工作区围栏启动诊断 | [20261103-workspace-launch-diagnostics](20261103-workspace-launch-diagnostics/README.md) | 启动前拒绝、阻塞执行证据、历史频次与回归 |
| 蜂群 Main 编排与 Three.js | [20261103-swarm-main-three](20261103-swarm-main-three/README.md) | Roami Main、多执行器、三页签与受管验收 |
| 真实项目 OKR 工作台 | [20261103-project-okr · 真实项目 OKR 工作台](20261103-project-okr/README.md) | 项目入口、真实指标、Swarm 关联和验收记录。 |
| 专业执行器默认工作区隔离 | [20261103-professional-task-directories](20261103-professional-task-directories/README.md) | |
| 内置工具输入简化与过程错误计量 | [20261103-builtin-tool-inputs](20261103-builtin-tool-inputs/README.md) | |
| 思考强度四档与对齐 | [20261102-thinking-levels](20261102-thinking-levels/README.md) | 竞品调研、四档提案与旧配置兼容 |
| 任务结果文件预览 | [20261102-task-file-preview](20261102-task-file-preview/README.md) | 独立预览页、手机全屏阅读与文件入口 |
| 后台任务失败与中断分类修复 | [20261102-task-failure-diagnosis](20261102-task-failure-diagnosis/README.md) | |
| 公网首次加载诊断 | [20261102-initial-load](20261102-initial-load/README.md) | 公网响应传输、消息分页与数据库布局排查 |
| 多轮聊天与任务构建回归 | [20261102-conversation-stacking](20261102-conversation-stacking/README.md) | |
| 标签右键菜单稳定性 | [20261030-标签右键菜单](20261030-标签右键菜单/README.md) | |
| 大模型与智能体统一管理 | [20261030-智能体模型切换](20261030-智能体模型切换/README.md) | |
| 对话文件链接 | [20261030-对话文件链接](20261030-对话文件链接/README.md) | |
| 工作区会话跨端同步 | [20261030-server-workspace-state](20261030-server-workspace-state/README.md) | |
| OKR 每日行动 | [20261030-OKR 每日行动](20261030-okr每日行动/README.md) | [Roami 宣传工作台](20261030-okr每日行动/promotion-workbench.html)、[交互形式设计书](20261030-okr每日行动/interaction-design.html)、[智能体动态构建原型](20261030-okr每日行动/prototype.html#/generate)、[每日实验闭环](20261030-okr每日行动/prototype.html#/cycle/creator)、[用户故事](20261030-okr每日行动/user-stories.html)、[产品调研与交互](20261030-okr每日行动/index.html)、[技术设计](20261030-okr每日行动/technical-design.html)。 |
| 新用户引导 | [20261030-new-user-onboarding · 新用户引导](20261030-new-user-onboarding/README.md) | |
| 本次规则精简与迁移校验 | [本次规则精简与迁移校验](20261028-agent-instructions/README.md) | |
| 设置分类 | [20261027-设置分类](20261027-设置分类/README.md) | [2 条](20261027-设置分类/records/README.md) |
| 手机文档预览 | [20261024-手机文档预览](20261024-手机文档预览/README.md) | [1 条](20261024-手机文档预览/records/README.md) |
| 运行时分发与安装 | [20261023-运行时分发与安装](20261023-运行时分发与安装/README.md) | [1 条](20261023-运行时分发与安装/records/README.md) |
| 任务会话与工作习惯 | [20261022-任务会话与工作习惯](20261022-任务会话与工作习惯/README.md) | [2 条](20261022-任务会话与工作习惯/records/README.md) |
| 专业任务常驻会话 | [20261022-专业任务常驻会话](20261022-专业任务常驻会话/README.md) | [4 条](20261022-专业任务常驻会话/records/README.md) |
| Roami Agent RSI | [20261022-roami-agent-rsi](20261022-roami-agent-rsi/README.md) | [42 条](20261022-roami-agent-rsi/records/README.md) |
| 能力中心 | [20261021-能力中心](20261021-能力中心/README.md) | [7 条](20261021-能力中心/records/README.md) |
| 浏览器标签管理 | [20261021-浏览器标签管理](20261021-浏览器标签管理/README.md) | [7 条](20261021-浏览器标签管理/records/README.md) |
| 查询任务导航失败恢复 | [20261021-查询任务导航失败恢复](20261021-查询任务导航失败恢复/README.md) | |
| 会话CLI隔离 | [20261021-会话CLI隔离](20261021-会话CLI隔离/README.md) | |
| 任务进展与执行记录 | [20261021-任务进展与执行记录](20261021-任务进展与执行记录/README.md) | [1 条](20261021-任务进展与执行记录/records/README.md) |
| 主会话任务交接 | [20261021-主会话任务交接](20261021-主会话任务交接/README.md) | [1 条](20261021-主会话任务交接/records/README.md) |
| 主会话上下文与检索恢复 | [20261021-主会话上下文与检索恢复](20261021-主会话上下文与检索恢复/README.md) | |
| 执行链路追踪 | [20261020-执行链路追踪](20261020-执行链路追踪/README.md) | |
| 前端应用拆分 | [20261020-前端应用拆分](20261020-前端应用拆分/README.md) | [1 条](20261020-前端应用拆分/records/README.md) |
| 会话刷新负载 | [20261020-会话刷新负载](20261020-会话刷新负载/README.md) | [1 条](20261020-会话刷新负载/records/README.md) |
| 任务主题与交付详情 | [20261020-任务主题与交付详情](20261020-任务主题与交付详情/README.md) | |
| 记忆管理展示 | [20261019-记忆管理展示](20261019-记忆管理展示/README.md) | [2 条](20261019-记忆管理展示/records/README.md) |
| 派活回报 | [20261019-派活回报](20261019-派活回报/README.md) | [1 条](20261019-派活回报/records/README.md) |
| 桌面智能体工作台 | [20261019-桌面智能体工作台](20261019-桌面智能体工作台/README.md) | |
| 执行器边界与路由 | [20261019-执行器边界与路由](20261019-执行器边界与路由/README.md) | [2 条](20261019-执行器边界与路由/records/README.md) |
| 对话输入交互 | [20261019-对话输入交互](20261019-对话输入交互/README.md) | [2 条](20261019-对话输入交互/records/README.md) |
| 对话体验优化 | [20261018-对话体验优化](20261018-对话体验优化/README.md) | [1 条](20261018-对话体验优化/records/README.md) |
| agent委派验收 | [20261018-agent委派验收](20261018-agent委派验收/README.md) | |
| Agent机制对照 | [20261018-Agent机制对照](20261018-Agent机制对照/README.md) | |
| agent框架设计 | [20261017-agent框架设计](20261017-agent框架设计/README.md) | |
| CLI统一设计 | [20261017-CLI统一设计](20261017-CLI统一设计/README.md) | |
<!-- END:DESIGN-INDEX -->

## 按主题组织的设计资料

| 主题 | 档案 |
| --- | --- |
| 网关模型系统 | [产品工作台、模型发现与能力调度](gateway-model-system/README.md) |
| 多机管理 | [设计目录](cluster/) · [视觉](cluster/ui.html) · [设置](cluster/settings.html) · [架构](cluster/architecture.html) · [交互原型](cluster/mockups/index.html) |
| 插件 | [插件机制](plugin/README.md) · [智能评审](plugin/智能评审插件设计.md) · [飞书常驻管家](plugin/10-feishu-concierge.md) |
| 蜂群 | [设计目录](swarm/) · [编排](swarm/蜂群编排设计.md) · [广场与看板](swarm/蜂群广场与看板设计.md) · [广场监听](swarm/蜂群广场监听循环设计.md) · [Web 接入](swarm/蜂群%20Web%20接入设计.md) · [启动与提示词模板](swarm/蜂群成员启动与提示词模板设计.md) · [成员角色](swarm/蜂群成员角色模型设计.md) |
| Web 控制台 | [Web 设计总览](web/README.md) |
| 点对点连接 | [P2P 设计目录](p2p/) |
| 手机 | [手机端设计目录](phone/) |
| 可靠性 | [可靠性设计目录](reliability/) |
| 设置 | [设置设计入口](settings/index.html) |
