<!-- design-summary: 全局统一手机与桌面对话输入框高度、内边距、外边距与状态条尺寸，消除空白冗余 -->
# 全局输入框高度与边距统一设计

针对手机端与桌面端各对话场景（首页 Agent、会话对话、Swarm v2 群聊、Swarm 旧群聊/成员私聊）输入框高度过高、内部空隙过大、外边距与顶部分隔线不统一的问题，收敛为**单一 `.conversation-composer` + `.conversation-composer-dock` 尺寸契约**。

## 现状问题（基于当前代码与真机截图）

| 入口 | 现状问题 | 手机空态总高（含外边距） |
|---|---|---:|
| Swarm v2 群聊（`swarm-v2.css` + `conversation.css`） | `textarea` 硬编码 `min-height: 72px` + `minRows: 2` + 卡片 `padding: 12px`，空态文本与工具条之间约 50px 死白 | ~158px（卡 142px） |
| 会话对话（`ChatShell` + `chat-session.css`） | 叠加 `.cc-statusbar` 粗指针 `min-height: 44px` + `margin-bottom: 8px` + `textarea 72px` + dock 顶部分隔线，占屏近 1/4 | ~208px（卡 192px） |
| 首页 Agent（`agent-chat.css`） | 单独覆写 `padding: 0` 与 `min-height: 0`，与其他两处出现第三套内边距与高度 | ~112px（卡 96px） |
| 桌面端（各入口） | Swarm v2 侧边距 `24px`、底部 `16px`；ChatShell `16px/8px` 带 `border-top`；旧 Swarm 写在卡片 `margin` 上，三处视觉割裂 | 桌面卡 120–142px |

## 统一方案核心指标

1. **内容驱动高度，取消 72px 死白**：移除 `.conversation-composer textarea` 的 `min-height: calc(var(--sp-5) * 3)`，手机与桌面默认 **`minRows: 1`**（输入时按 `autoSize` 平滑撑高：手机最多 5 行 / 横屏 2 行，桌面最多 8 行）。
2. **卡片内零双重留白**：`.conversation-composer` 统一 `padding: 0`，由内部各区各自管好自己的留白：
   - 可选状态条（`.cc-statusbar`）：视觉高度收紧到 `28px`（`padding: 6px 12px 0`），可点项仍通过 `::after` 伪元素维持 `44px` 触控命中区。
   - 文本框（`textarea`）：手机 `8px 12px 4px`（`--sp-2 --sp-3 --sp-1`），桌面 `12px 12px 4px`（`--sp-3 --sp-3 --sp-1`），`line-height: 1.5`。
   - 底部控制条（`.conversation-composer-bar`）：统一 `padding: 4px 8px 8px`（`--sp-1 --sp-2 --sp-2`）；视觉按钮桌面 `28px`/`32px`、手机 `32px`/`36px`，触控命中区一律靠 `::after` 撑足 `44px`。
3. **全站工具条左端动作统一**：
   - 首页 Agent、会话对话、Swarm 群聊左端一律统一为同一枚 **`+` 按钮**（不再一边用 `+`、一边用 `📎 @`）。
   - 点 `+` 按场景展开轻量菜单：首页（添加文件 / 任务模式 / 技能 / 指令）、会话（添加文件 / 权限模式 / 压缩 / Git）、Swarm 群聊（添加文件与图片 / `@ 提及成员`，同时输入框直接键入 `@` 仍自动弹成员列表）。原型顶部也提供「全站统一 `+`（推荐）」与「群聊保留 `+` 与 `@`」一键对比。
4. **全局统一外边距容器（`.conversation-composer-dock`）**：
   - 去掉 dock 的 `border-top` 横线，卡片自身 `--bg-container` + `1px solid var(--border-subtle)` 即是边界。
   - 手机端：`padding: 8px max(12px, --safe-l/r) max(8px, --safe-b)`（原型中提供 `12px --sp-3` 与 `16px --sp-4` 一键对比）。
   - 桌面端：`padding: 8px 16px 12px`（`--sp-2 --sp-4 --sp-3`），与消息流同宽对齐。
4. **收益**：手机 Swarm 卡片空态 **`142px → 82px`（-42%）**；手机会话卡片（含状态条）**`192px → 108px`（-44%）**；全站四个对话入口 100% 同高同距。

## 渲染对话流（消息区）一并统一

除了底部的输入卡，上方的消息流目前也存在三套割裂样式，建议在本次改造中一并收口：

1. **AI 回复正文去外框**：首页 Agent（`side="native"`）已经是无框平面正文，但会话页（Claude / Codex / Antigravity）仍通过 `.conversation-message-prose` 给正文套一层带 `--border` 的灰底大卡片（挤掉手机 24px 宽度且与工具卡形成框套框）。统一改为全站 **无框平面正文**。
2. **用户消息轻量统一**：从高饱和实心蓝块统一为靠左轻量气泡（`--bg-container` + `1px solid --border-subtle`，`--r-card`，最大宽 `88%`），与平面 AI 回复形成清晰层级又不刺眼。
3. **Swarm 群聊手机端去左侧缩进死带**：手机端不再在左侧留出 44px 固定头像列，改为头部单行展示「`20px` 小头像 + 名字 + 角色 + 时间」，正文通栏铺满，每行多出 4–5 个汉字。
4. **消息流水平留白与底部操作对齐**：消息区水平 padding 与下方 `.conversation-composer-dock` 保持严格对齐；消息尾部操作统一为「时间 + 简洁 SVG 图标按钮」（桌面 hover 浮现，触屏常显 + 44px 命中区）。

## 文档入口

- [交互原型（prototype.html）](./prototype.html)：支持手机「改造前 vs 改造后」并排对比、桌面端 1280px 对比、四大入口统一矩阵、实时打字自动撑高测高、左端 `+` 菜单交互、手机外边距（12px vs 16px）切换、44px 触控热区透视与深浅主题切换。
- [技术方案（tech.html）](./tech.html)：定义 3 种消息角色 × 8 类标准内容块 Schema、四层单向渲染管道、全站 8 个 Agent 自定义能力深度盘点、**6 个标准自定义口子**，以及 **Go + TypeScript 双端 `BaseAgent` 统一抽象**（以后新增 Agent 只需 1 个 Go 文件 + 0~1 个 TS 文件）。
