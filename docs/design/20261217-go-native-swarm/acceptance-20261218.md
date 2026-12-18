# Swarm v2 UI 定稿原型落地验收记录（2026-12-18）

- **集成提交基线**：`feat/go-native-swarm-kernel`（合入 6A `9ab083a96` + `495bf8ab9` 与 6B `2b8dc51af` + `5066e8517` + `b5fac4970` → `b59e3db17`）
- **定稿原型对照**：`docs/design/20261217-go-native-swarm/prototype.html`（2026-12-18 15:14 定稿版，全程只读未改）
- **隔离测试方式**：`scripts/dev/isolated-roami.sh /tmp/roami-swarm-ui-qa-20261218` 启动全新隔离实例（未触碰用户在线会话与 `~/.roami`），验收完毕已通过同入口 `--stop` 清理。

## 1. 全量检查与测试门禁结果

| 检查项 | 命令 | 结果 |
| --- | --- | --- |
| Go 后端并发单测（含 6A 新增契约与 cron CAS 竞态回归） | `go test -race -count=1 ./internal/swarm/... ./internal/api/swarm/... ./internal/cli/swarm/... ./internal/okr/... ./internal/api/projects/... ./internal/cli/okr/...` | **PASS**（6 个测试包全部通过） |
| 前端 TypeScript | `cd frontend && npm run typecheck` | **PASS** |
| 前端 i18n 审计 | `cd frontend && npm run i18n:check` | **PASS**（`7046 locale keys checked`） |
| 前端 Hover 作用域审计 | `cd frontend && npm run hover:check` | **PASS** |
| 前端全量单测（含 33 条 `swarm-v2.test.tsx` 回归与新 UI 用例） | `cd frontend && npx vitest run` | **PASS**（309 文件 / 2427 用例全绿） |
| 前端生产构建 | `cd frontend && npm run build` | **PASS**（`built in 45.70s`） |
| 仓库快速质量门禁 | `bash scripts/dev/quality/check.sh quick` | **PASS** |
| MiniMax Code Review | 6A（0 P0 / 1 P1 已修 `495bf8ab9`）、6B（0 P0 / 3 P1 已修 `b5fac4970`） | **PASS**（P0/P1 全清零） |

## 2. 多分辨率 & 手机逐屏对照验收矩阵

所有视口实测 `docOverflowX = 0`、`docOverflowY = 0`、`rawUUIDLeaks = 0`（刻意注入 36 位裸 UUID 模型 `8262b57d-14d7-46c6-a394-97ecdd0c0d21` 验证零泄露）、`pageErrors = []`。

| 视口 / 场景 | 截图 | 关键实测验证 |
| --- | --- | --- |
| 桌面 `1280×800`（默认「待处理」Tab） | [qa-1280-inbox.png](acceptance-20261218/qa-1280-inbox.png) | 侧栏群聊最新预览 + 成员左头像/上名字/状态标签/零裸 UUID；右栏 5 纯文字 Tab 默认「待处理」（待你验收 2 + 等你回复 3）；统一输入框无模型选择 |
| 桌面 `1920×1080`（「舞台」Tab） | [qa-1920-stage.png](acceptance-20261218/qa-1920-stage.png) | 复用原版 Three.js 3D 等距办公场景；无「实时动态」，仅留「协作交接」；`chatInnerW = 880px` |
| 桌面 `1920×1080`（「产物」详情 + 对话验收） | [qa-1920-artifact.png](acceptance-20261218/qa-1920-artifact.png) | 单行精简头 + 共享 `FileView` 渲染 Markdown 表格/JSON；点击「通过」在群聊发出确认消息，内外状态同步由对话推导变为「已通过」 |
| 桌面 `1920×1080`（「成员私信」只读审计 + 「任务」Tab） | [qa-1920-dm-audit-tasks.png](acceptance-20261218/qa-1920-dm-audit-tasks.png) | 实调 `GET /api/v2/swarms/:id/messages?kind=direct` 返回 2 条成员间私信，底部只读提示替代输入框；任务按进行中置顶并附关联产物 |
| 桌面 `1920×1080`（成员页 + 「设置」抽屉） | [qa-1920-member-settings.png](acceptance-20261218/qa-1920-member-settings.png) | 成员页移除顶部「长久主线」框与「实时终端/私聊」混淆切换，单行头含「终端」与「设置」；设置抽屉展示 7 种执行器、4 步交接说明、「本轮结束后 / 立即中断」选项、长久主线与会话控制 |
| 桌面 `1920×1080`（团队暂停 + 「定时」Tab） | [qa-1920-paused-crons.png](acceptance-20261218/qa-1920-paused-crons.png) | 聊天区顶部常驻「团队已暂停」横幅 + 恢复按钮；输入框提示已暂停；定时页显示「已随团队暂停」与行尾弱化 cron 表达式 + 单条启停开关 |
| 桌面 `2560×1440`（宽屏） | [qa-2560-wide.png](acceptance-20261218/qa-2560-wide.png) | 聊天正文与输入框严格限宽 `880px`；右栏按 `clamp(380px, 30vw, 760px)` 比例自适应，无异常溢出 |
| 桌面 `3440×1440`（超宽屏） | [qa-3440-ultrawide.png](acceptance-20261218/qa-3440-ultrawide.png) | 聊天正文与输入框 `880px`，右栏上限 `760px`，零溢出 |
| 手机 `390×844`（群聊、`coarse` 粗指针） | [qa-mobile-390-chat.png](acceptance-20261218/qa-mobile-390-chat.png) | 顶栏/底栏完整，子 Tab 含「待处理 2」，统一输入框不溢出 |
| 手机 `390×844`（「待处理」子 Tab） | [qa-mobile-390-inbox.png](acceptance-20261218/qa-mobile-390-inbox.png) | 待你验收 + 等你回复完整展示，≥44px 触控热区 |
| 手机 `390×844`（「任务」子 Tab） | [qa-mobile-390-tasks.png](acceptance-20261218/qa-mobile-390-tasks.png) | 任务状态筛选折行不截断，关联产物与快捷操作清晰 |
| 手机 `390×844`（成员抽屉） | [qa-mobile-390-members.png](acceptance-20261218/qa-mobile-390-members.png) | 含暂停团队与添加成员按钮、群聊最新预览、5 成员头像/状态/未读数、零裸 UUID |
