# Swarm v2 UI 定稿原型落地验收记录（2026-12-18）

- **集成提交基线**：`feat/go-native-swarm-kernel`（合入 6A `9ab083a96` + `495bf8ab9` 与 6B `2b8dc51af` + `5066e8517` + `b5fac4970` + `01312bcf0` → `d676b4ac2`，定稿原型同步提交 `41f8de868`）
- **定稿原型对照**：`docs/design/20261217-go-native-swarm/prototype.html`（已由 `swarm-ui-redesign` 2026-12-18 15:14 定稿版 200,093 bytes 逐字节同步，源目录全程只读未改）
- **隔离测试方式**：`scripts/dev/isolated-roami.sh /tmp/roami-swarm-ui-qa-20261218` 启动全新隔离实例（未触碰用户在线会话与 `~/.roami`），验收完毕已通过同入口 `--stop` 清理。

## 1. 全量检查与测试门禁结果

| 检查项 | 命令 | 结果 |
| --- | --- | --- |
| Go 后端并发单测（含 6A 新增契约与 cron CAS 竞态回归） | `go test -race -count=1 ./internal/swarm/... ./internal/api/swarm/... ./internal/cli/swarm/... ./internal/okr/... ./internal/api/projects/... ./internal/cli/okr/...` | **PASS**（6 个测试包全部通过） |
| 前端 TypeScript | `cd frontend && npm run typecheck` | **PASS** |
| 前端 i18n 审计 | `cd frontend && npm run i18n:check` | **PASS**（`7046 locale keys checked`） |
| 前端 Hover 作用域审计 | `cd frontend && npm run hover:check` | **PASS** |
| 前端全量单测（含 34 条 `swarm-v2.test.tsx` 回归与新 UI 用例） | `cd frontend && npx vitest run` | **PASS**（309 文件 / 2429 用例全绿） |
| 前端生产构建 | `cd frontend && npm run build` | **PASS**（`built in 44.92s`） |
| 仓库快速质量门禁 | `bash scripts/dev/quality/check.sh quick` | **PASS** |
| MiniMax Code Review | 6A（0 P0 / 1 P1 已修 `495bf8ab9`）、6B（0 P0 / 3 P1 已修 `b5fac4970`） | **PASS**（P0/P1 全清零） |

## 2. 复审整改闭环（5 项）

1. **手机双返回栏与消息头防折行（`01312bcf0`）**：手机群聊态不再渲染内层 `< 群聊` 返回栏，仅保留外层 `< 团队` 单返回栏；成员抽屉入口收口到手机单行子 Tab 栏最左侧；消息头（角色/模型/时间 + 回复/复制按钮）锁定单行布局防折行。
2. **补拍成员直连终端与设置抽屉**：新增 [qa-1920-member-terminal.png](acceptance-20261218/qa-1920-member-terminal.png) 与重拍 [qa-1920-member-settings.png](acceptance-20261218/qa-1920-member-settings.png)，实证打开「终端」时仅展示真实 xterm 输出且底部保留唯一统一输入框，设置抽屉完整展示 7 种执行器、4 步交接方案及「本轮结束后 / 立即中断」。
3. **移除侧栏冗余「已暂停」胶囊（`01312bcf0`）**：团队暂停时不再在左侧栏标题旁叠加多余胶囊，`Roami宣传执行` 完整展示无截断，中间常驻暂停横幅与播放切换图标清晰表达状态。
4. **纯文本预览剥离轻量 Markdown 符号（`01312bcf0`）**：顶部系统/产物提示、「待处理 → 等你回复」摘要、「舞台 → 协作交接」与滚动条、侧栏 `# 群聊` 最新预览均已剥离 `**加粗**` 与反引号。
5. **同步 15:14 定稿原型文档（`41f8de868`）**：已将 `swarm-ui-redesign` 中 15:14 定稿版 `prototype.html` 与 `README.md` 同步至本分支并校验 `cmp` 逐字节一致。

## 3. 多分辨率 & 手机逐屏对照验收矩阵（13 屏）

所有视口实测 `docOverflowX = 0`、`docOverflowY = 0`、`rawUUIDLeaks = 0`（刻意注入 36 位裸 UUID 模型 `8262b57d-14d7-46c6-a394-97ecdd0c0d21` 验证零泄露）、`pageErrors = []`。

| 视口 / 场景 | 截图 | 关键实测验证 |
| --- | --- | --- |
| 桌面 `1280×800`（默认「待处理」Tab） | [qa-1280-inbox.png](acceptance-20261218/qa-1280-inbox.png) | 侧栏群聊最新预览 + 成员左头像/上名字/状态标签/零裸 UUID；右栏 5 纯文字 Tab 默认「待处理」（待你验收 2 + 等你回复 3），纯文本摘要无裸 `**` 或反引号；统一输入框无模型选择 |
| 桌面 `1920×1080`（「舞台」Tab） | [qa-1920-stage.png](acceptance-20261218/qa-1920-stage.png) | 复用原版 Three.js 3D 等距办公场景；无「实时动态」，仅留「协作交接」且无裸 Markdown 符号；`chatInnerW = 880px` |
| 桌面 `1920×1080`（「产物」详情 + 对话验收） | [qa-1920-artifact.png](acceptance-20261218/qa-1920-artifact.png) | 单行精简头 + 共享 `FileView` 渲染 Markdown 表格/JSON；点击「通过」在群聊发出确认消息，内外状态同步由对话推导变为「已通过」 |
| 桌面 `1920×1080`（「成员私信」只读审计 + 「任务」Tab） | [qa-1920-dm-audit-tasks.png](acceptance-20261218/qa-1920-dm-audit-tasks.png) | 实调 `GET /api/v2/swarms/:id/messages?kind=direct` 返回 2 条成员间私信，底部只读提示替代输入框；任务按进行中置顶并附关联产物 |
| 桌面 `1920×1080`（成员直连 + 打开「终端」） | [qa-1920-member-terminal.png](acceptance-20261218/qa-1920-member-terminal.png) | 成员直连页单行头含「终端」「设置」；打开「终端」展示实时 xterm 输出与「返回对话」按钮，底部保留唯一统一输入框，无重复输入框 |
| 桌面 `1920×1080`（成员直连 + 「设置」抽屉） | [qa-1920-member-settings.png](acceptance-20261218/qa-1920-member-settings.png) | 设置抽屉完整展示 7 种执行器、模型选择、换执行器 4 步交接方案、「本轮结束后 / 立即中断」、长久主线（Mission）、会话控制与暂停开关 |
| 桌面 `1920×1080`（团队暂停 + 「定时」Tab） | [qa-1920-paused-crons.png](acceptance-20261218/qa-1920-paused-crons.png) | 侧栏标题 `Roami宣传执行` 完整无截断（无冗余胶囊）；聊天区顶部常驻「团队已暂停」横幅 + 恢复按钮；定时页显示「已随团队暂停」与行尾弱化 cron 表达式 + 单条启停开关 |
| 桌面 `2560×1440`（宽屏） | [qa-2560-wide.png](acceptance-20261218/qa-2560-wide.png) | 聊天正文与输入框严格限宽 `880px`；右栏按 `clamp(380px, 30vw, 760px)` 比例自适应，无异常溢出 |
| 桌面 `3440×1440`（超宽屏） | [qa-3440-ultrawide.png](acceptance-20261218/qa-3440-ultrawide.png) | 聊天正文与输入框 `880px`，右栏上限 `760px`，零溢出 |
| 手机 `390×844`（群聊、`coarse` 粗指针） | [qa-mobile-390-chat.png](acceptance-20261218/qa-mobile-390-chat.png) | 仅保留单一 `< 团队` 返回栏，子 Tab 栏含成员图标与「待处理 2」，长模型名下消息头回复/复制保持单行不折行，统一输入框不溢出 |
| 手机 `390×844`（「待处理」子 Tab） | [qa-mobile-390-inbox.png](acceptance-20261218/qa-mobile-390-inbox.png) | 单一 `< 团队` 返回栏；待你验收 + 等你回复完整展示，无裸 Markdown 符号，≥44px 触控热区 |
| 手机 `390×844`（「任务」子 Tab） | [qa-mobile-390-tasks.png](acceptance-20261218/qa-mobile-390-tasks.png) | 单一 `< 团队` 返回栏；任务状态筛选折行不截断，关联产物与快捷操作清晰 |
| 手机 `390×844`（成员抽屉） | [qa-mobile-390-members.png](acceptance-20261218/qa-mobile-390-members.png) | `MobileSubPage` 单返回栏；含暂停团队与添加成员按钮、群聊最新预览、5 成员头像/状态/未读数、零裸 UUID |
