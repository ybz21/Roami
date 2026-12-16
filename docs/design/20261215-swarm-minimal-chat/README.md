<!-- design-summary: Swarm 极简群聊架构与界面重设计：后端收敛为轻薄 IM 中间件与自主常驻会话（chatState/autoWakePaused/增量 swarm.message/多成员 @/零登录 inbox&say），前端重设计为极简桌面两栏+按需抽屉与移动端适配。 -->
# Swarm 极简群聊中间件与界面设计

- 交互式架构图解与目录结构说明：[架构总览与通信机制（index.html）](./index.html)
- UI 设计方案与交互式高保真原型：[群聊与 3D 协作实况 UI 重设计（product.html）](./product.html)

## 一、后端架构：轻薄 IM 群聊中间件与自主常驻会话

以 **「Swarm = 轻薄 IM 群聊中间件 + 高度自主常驻 Agent 会话」** 为核心原则，保持 `agent-runtime` 独立于特定业务（OKR）规则，同时对既有字段与客户端保持向后兼容。

### 1. 成员与常驻会话直连（解绑强制 `work_id / task_revision`）

- **即时可达与自动拉起**：任何活跃注册成员（包括尚无 `work_id` 的新成员、或底层 CLI 会话已关闭的成员）在群聊 `@提及` 与私聊（`audience: "member"`）中立即可达。`SwarmPlans.send()` 自动按成员配置（`executor`、`model`、`duty`）创建/恢复工作项并异步入队 `swarm.advance`；省略 `taskRevision` 时自动补齐当前修订号，同时将幂等收据摘要锚定在调用方原始请求体上，确保重试不受修订号推进影响。
- **收敛的 4 态 `chatState`**：在 `storage/swarm_members.py` 与 Go CLI `snapshot.go` 中保留原有 `state` 字段的同时，为所有成员新增统一的 4 态 `chatState`（`"idle" | "working" | "offline" | "retired"`）。
- **统一 `autoWakePaused` 语义**：快照新增布尔字段 `autoWakePaused`（兼容原有 `paused` 与 `workPause`），清晰表达是否暂停自动唤醒。

### 2. 极速消息总线 + 增量 SSE 推送

- **轻量写路径**：`POST /v1/swarms/{id}/messages` 在单事务内落库消息并记录目标收件箱/异步唤醒任务，随后直接构造轻量增量广播帧 `{swarmId, sequence, post}` 推入内存 SSE 通道，不在 HTTP POST 路径上等待全量快照重算或终端启动。
- **0ms 增量 `swarm.message` 事件**：
  - `server/swarm_stream.py` 新增有界消息队列与 `publish_message()`；
  - `server/swarm_routes.py` 的 `/v1/swarms/{id}/events` 独立维护 `message_cursor` 与快照 `cursor`，收到新消息立即下发 `event: swarm.message`，且不破坏后续 `event: swarm.delta` 的 `base` 序列对齐；
  - Go CLI `chat-stream.go` / `chat.go` 直接消费 `swarm.message` 并按 `post.id` 去重渲染。
- **强化 `@提及` 路由（`storage/swarm_mentions.py`）**：支持句中任意位置 `@成员名`、最长名称优先匹配、邮箱地址豁免、单条消息同时 `@多个成员` 全部唤醒、群聊未 `@任何人` 默认通知 Main，以及成员发帖 `@队友` 自动入箱与唤醒。

### 3. 自主常驻 Agent 极简群聊协议

- **本机 Unix Socket 自主发现**：新增 `POST /v1/swarms/member-session`（`server/swarm_socket_auth.py` + `server/swarm_routes.py`），通过 Unix Peer PID + `ROAMI_PANE` 校验当前受管 CLI 成员进程并签发短期成员凭证。
- **零登录零手填参数 CLI**：`roami swarm inbox` 与 `roami swarm say "消息内容 @队友"` 在受管成员终端内自动发现当前会话并直连成员接口，无需人工 Web 登录态，同时保留 `ROAMI_AGENT_CALLER_ROLE` 防伪造限制与人类 `say` 回退路径。
- **精简自主唤醒提示词**：收敛 `context/execution_brief.py` 与 `dispatch/swarm_plans.py` 下发给成员的提示词，突出用 `roami swarm inbox` 看消息、自主完成工作并随时用 `roami swarm say` 同步进展或 `@队友` 协作。

### 4. 无阻塞热切换与一键移出

- **热改模型 / 跨引擎切换**：`PATCH /v1/swarms/{id}/members/{memberId}` 无需暂停团队；同引擎原地更新配置，跨引擎平滑升级 `execution_generation` 并调度旧任务会话关闭（`task.close_session`），`storage/swarm_member_messages.py` 改用 `LEFT JOIN` 确保群聊与私聊历史跨引擎完整保留。
- **一键干净移出**：`retire` + `removeFromDelegation=true` 对未派发、空闲、运行中的成员统一生效：清理委派关系、取消活跃任务/待执行 steer 并调度 `task.close_session` 关闭专属常驻会话，不留僵尸会话。

---

## 二、前端界面：极简高质感群聊体验（桌面 + 手机）

1. **桌面两栏 + 按需右抽屉（默认收起占 0px）**
   - 左栏固定 240px（`calc(var(--sp-5) * 10)`）：置顶 `# 群聊` 频道与在线/处理中人数摘要；成员区展示裸露 `AgentLogo`、角色名（去除 `-rN` 派生后缀与历史/未分配噪音）、CSS 4 态状态点与简短模型名；底部固定 `+ 添加成员`；已移出成员折叠于底部单行。
   - 中栏铺满 100% 剩余宽度：极简顶栏（至多 3 个图标按钮：私聊原生终端、右抽屉开关、群设置），无固定像素限宽死带。
   - 右抽屉默认收起，打开时支持拖拽调宽；仅保留 **任务与产出**（产出物置顶直达 + 精简任务列表）与 **定时节拍** 两个业务 Tab。
2. **高质感消息流与 0 延迟交互**
   - 3 分钟内同作者连续消息自动分组；人的消息使用 `--bg-container` + `--r-card` 轻卡片，Agent / Main 消息全宽 `--bg-base` 排版，清洗「执行回报」前缀与内部 ID 噪音。
   - 轻交互操作条（桌面悬停、触屏常驻）：提及、引用回复（携带 `replyTo`）、复制；紧贴输入框上方的实时活动状态条；0 延迟乐观上屏与句中任意光标 `@` 成员补全。
3. **统一精简设置与手机端适配**
   - 成员设置单一表单 + 一键移出无弹窗确认；群设置单一「暂停自动唤醒」开关；手机端遵循 Mobile Material UI，全屏 `MobileSubPage`、统一返回栏、单一滚动容器与 ≥44px 触控热区。

## 关键模块

- 后端：`agent-runtime/src/roami_agent/dispatch/swarm_plans.py`、`swarm_member_config.py`、`swarm_member_lifecycle.py`、`server/swarm_routes.py`、`swarm_stream.py`、`swarm_socket_auth.py`、`storage/swarm_mentions.py`、`swarm_members.py`、`internal/cli/swarm/`
- 前端：`frontend/src/components/swarm/ManagedSwarm.tsx`、`SwarmConversations.tsx`、`SwarmGroupChat.tsx`、`swarm-chat-model.ts`、`swarm.css`
