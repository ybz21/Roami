# Roami Agent UI SDK 第三方集成指南

本指南面向需要将 Roami 多智能体控制台嵌入第三方平台的开发者。SDK 通过远端宿主的统一注册表（`GET /api/sdk/agents`）动态发现全部已注册智能体（如 Claude Code、Codex、OpenCode、Pi、Antigravity、MiniMax Code `mcode`、Roami 内置助手及未来扩展的任意 CLI 智能体），无需在前端写死列表。

核心场景：**Roami 部署在远端开发机或中心集群（Hub），第三方平台作为独立客户端，通过配置远程地址（`serverUrl` + 可选 `nodeId`）安全接入**，并在 UI 中切换智能体、传入 Skill / MCP / 上下文文件夹与设置工作目录。

关联资料：
- [集成效果展示页（HTML）](./index.html)
- [设计方案与交互原型](../design/20261208-agent-ui-sdk/README.md)
- [SDK 包源码与导出清单](../../frontend/sdk/README.md)
- [第三方集成可运行 Demo](../../frontend/sdk/examples/third-party-demo/README.md)（`cd frontend/sdk && npm run demo`）

---

## 集成效果预览

> 完整交互式画廊、放大预览与代码片段见 [docs/integration/index.html](./index.html)。

### 1. 第三方平台集成示例（全宽工作台）

![第三方平台集成示例：全宽工作台](./screenshots/third-party-demo-studio.png)

### 2. 多智能体动态发现与切换（官方品牌 Logo）

![多智能体动态发现与官方品牌 Logo](./screenshots/third-party-demo-agents.png)

### 3. 宿主业务页右侧抽屉嵌入（460px 自适应）

![第三方平台集成示例：右侧抽屉嵌入](./screenshots/third-party-demo-drawer.png)

### 4. 多会话列表与生命周期管理（切换 / 清空 / 新建）

![第三方平台集成示例：多会话列表与管理](./screenshots/third-party-demo-sessions.png)

### 5. Skill / MCP 能力抽屉与上传管理

![Skill 与 MCP 能力管理抽屉](./screenshots/third-party-demo-capabilities.png)

---

## 接入拓扑

```text
┌──────────────────────────────┐        HTTPS (Master SDK Key)        ┌─────────────────────────────────┐
│  第三方后端 BFF / 业务服务端  │ ─────── POST /api/sdk/tokens ──────▶ │  远端 Roami 服务端（单机 / Hub） │
│  (签发受限短期 EmbedToken)    │ ◀────── { token, expiresAt } ─────── │  https://roami.example.com:13579│
└──────────────┬───────────────┘                                      └───────────────▲─────────────────┘
               │ 下发短期 EmbedToken                                                  │
               ▼                                                                      │
┌──────────────────────────────┐   Bearer EmbedToken + CORS / 一次性 WS Ticket        │
│  第三方前端宿主应用           │ ─────────────────────────────────────────────────────┘
│  React / Vue / 原生 / Iframe │   /api/sdk/* · /api/term/native/:id · /n/:nodeId/*
└──────────────────────────────┘
```

**安全原则：**
- 浏览器端**只持有短期、受限范围的 `EmbedToken`**，绝不持有 Roami 管理员口令或 Master `api_key`。
- 工作目录白名单（`allowedRoots`）、允许的智能体（`allowedAgents`）、允许的远程 MCP 域名（`allowedMcpHosts`）均由服务端强制校验；前端 Props 只能在其授权子集内做展示与进一步收窄。

---

## 第一步：配置远端 Roami 服务端

### 方式 A：通过 Roami Web 设置页一键配置（推荐，保存即热生效）

打开 Roami Web 界面，进入 **设置 › Agent UI SDK**：
1. 打开 **启用 SDK** 开关；
2. 点击 **生成密钥**（会生成专用 `rsk_...` Master SDK Key，**不要**把 Roami 管理员登录密码当成 SDK Key）；
3. 填写 **允许来源（Allowed Origins）**（如 `https://platform.example.com`）与 **允许访问的工作目录（Allowed Roots）**；
4. 点击 **保存** — 配置立即写入 `~/.roami/config.yaml` 并热生效，**无需重启 Roami**。

### 方式 B：编辑 `~/.roami/config.yaml` 或环境变量

```yaml
sdk:
  enabled: true
  # 供第三方服务端 BFF 换取 EmbedToken 的 Master Key（建议通过环境变量 ROAMI_SDK_API_KEY 注入）
  api_key: ""
  # 允许跨域调用 API 与建立终端 WebSocket 的第三方前端来源
  allowed_origins:
    - https://platform.example.com
    - http://localhost:5173
  # 允许通过 <iframe src=".../embed/agent"> 嵌入的宿主来源
  frame_ancestors:
    - https://platform.example.com
  # 允许 SDK 绑定或访问的宿主机目录白名单（强制防 .. 与符号链接逃逸）
  allowed_roots:
    - /srv/workspaces
  # 允许前端动态接入的远程 HTTP/SSE MCP 主机白名单（支持 *.domain 通配）
  allowed_mcp_hosts:
    - mcp.example.com
    - "*.internal.example.com"
  # 单工作区文件夹上传上限（字节，默认 100 MiB）
  max_upload_bytes: 104857600
```

也可通过环境变量覆盖（优先级高于配置文件）：

| 环境变量 | 对应配置 | 示例 |
| --- | --- | --- |
| `ROAMI_SDK_ENABLED` | `sdk.enabled` | `true` |
| `ROAMI_SDK_API_KEY` | `sdk.api_key` | `<your-random-key>` |
| `ROAMI_SDK_ALLOWED_ORIGINS` | `sdk.allowed_origins` | `https://platform.example.com,http://localhost:5173` |
| `ROAMI_SDK_FRAME_ANCESTORS` | `sdk.frame_ancestors` | `https://platform.example.com` |
| `ROAMI_SDK_ALLOWED_ROOTS` | `sdk.allowed_roots` | `/srv/workspaces,/data/repos` |
| `ROAMI_SDK_ALLOWED_MCP_HOSTS` | `sdk.allowed_mcp_hosts` | `mcp.example.com,*.internal.example.com` |

### 验证远端服务连通性

```bash
curl -sS https://roami.example.com:13579/api/sdk/health
```

预期返回：

```json
{
  "data": {
    "ok": true,
    "sdkVersion": "1.0.0",
    "roamiVersion": "v0.x.y",
    "nativeTerminal": true,
    "agents": 6,
    "serverTime": "2026-12-08T12:00:00Z"
  }
}
```

---

## 第二步：第三方服务端（BFF）签发 EmbedToken

用户打开你的页面时，由你的后端接口校验当前登录用户权限后，向远端 Roami 换取一枚短期 `EmbedToken`（默认 30 分钟，最长 24 小时）：

### Node.js / TypeScript 示例

```ts
import { RoamiClient } from '@roami/agent-sdk/client'

const bffClient = new RoamiClient({
  serverUrl: process.env.ROAMI_SERVER_URL!, // 如 https://roami.example.com:13579
  apiKey: process.env.ROAMI_SDK_API_KEY!,
})

// 暴露给你的前端的 BFF 接口，如 GET /bff/roami-token
// 多用户平台务必传入真实唯一的 appId + tenantId + subject（userId），Roami 据此强制做多用户会话/历史/能力库隔离！
export async function issueUserEmbedToken(tenantId: string, userId: string, teamRepoRoot: string) {
  return bffClient.mintEmbedToken({
    appId: 'corp-dev-portal',
    tenantId,
    subject: `user:${userId}`,
    ttlSeconds: 1800,
    scopes: ['session:read', 'session:write', 'terminal:attach', 'files:read', 'files:upload'],
    allowedAgents: ['claude', 'codex', 'opencode', 'pi', 'antigravity', 'mcode', 'roami'],
    defaultAgent: 'claude',
    allowedRoots: [teamRepoRoot], // 必须落在服务端 sdk.allowed_roots 之内
    allowCreateEphemeral: true,
    allowWorktree: true,
    allowInlineSkills: true, // 允许用户上传 Skill 包/目录与内联 Skill
    allowedMcpHosts: ['mcp.example.com'],
    // 敏感 MCP 凭证留在服务端映射，前端只传 secretRef 名称
    secretBindings: {
      jira_bot_token: `Bearer ${process.env.JIRA_BOT_TOKEN}`,
    },
  })
}
```

### 通用 HTTP（Go / Python / Java / curl）示例

```bash
curl -sS -X POST https://roami.example.com:13579/api/sdk/tokens \
  -H 'Content-Type: application/json' \
  -H "X-Roami-SDK-Key: ${ROAMI_SDK_API_KEY}" \
  -d '{
    "appId": "corp-dev-portal",
    "tenantId": "org-a",
    "subject": "alice",
    "ttlSeconds": 1800,
    "allowedAgents": ["claude", "codex", "mcode", "roami"],
    "defaultAgent": "claude",
    "allowedRoots": ["/srv/workspaces/team-a"],
    "allowedMcpHosts": ["mcp.example.com"]
  }'
```

---

## 第三步：获取与构建 `@roami/agent-sdk`

SDK 位于仓库 `frontend/sdk/` 目录，导出 5 个子路径与 1 份作用域 CSS：

```bash
cd frontend/sdk
npm install
npm run build
```

本地调试可通过 `npm pack` 生成 `.tgz` 在第三方项目中安装，或发布至私有 npm 仓库：

| 导入路径 | 用途 | 适用技术栈 |
| --- | --- | --- |
| `@roami/agent-sdk/client` | 零 UI 协议客户端（REST / WS / 文件上传 / 探活） | 任意 JS/TS（含 Node BFF） |
| `@roami/agent-sdk/react` | `RoamiProvider` 与 Headless Hooks | React 18 / 19 |
| `@roami/agent-sdk/ui` | `<RoamiAgentStudio />`、`<RoamiAgentChat />` | React 18 / 19 |
| `@roami/agent-sdk/style.css` | 作用域 `.roami-sdk` 样式（不污染宿主 `html/body`） | React 18 / 19 |
| `@roami/agent-sdk/element` | Shadow DOM `<roami-agent-studio>` Web Component | Vue / Angular / Svelte / 原生 HTML |
| `@roami/agent-sdk/embed` | `createRoamiIframe()` PostMessage 桥接器 | 强隔离多租户 / 零构建页面 |

---

## 第四步：在第三方前端中嵌入

### 4.1 React 完整工作台（推荐）

```tsx
import { RoamiProvider, RoamiAgentStudio } from '@roami/agent-sdk'
import '@roami/agent-sdk/style.css'

export function AgentWorkbench() {
  return (
    <RoamiProvider
      // 远端 Roami 地址；连 Roami Hub 时再传 nodeId 指定开发机
      serverUrl="https://roami.example.com:13579"
      nodeId="devbox-sh-01"
      token={async () => {
        const res = await fetch('/bff/roami-token')
        const { token } = await res.json()
        return token
      }}
      theme="dark"
      locale="zh-CN"
    >
      {/* 外层容器需有明确高度且 minHeight: 0 */}
      <div style={{ height: '100vh', minHeight: 0, display: 'flex', flexDirection: 'column' }}>
        <RoamiAgentStudio
          // 默认 'multi'：自动恢复当前用户最近活跃会话 + 顶栏「会话列表 / 清空 / + 新建」
          // 如需按业务实体绑定，设为 sessionMode="bound" + scopeKey={`plan:${planId}`}
          sessionMode="multi"
          defaultView="chat"
          defaultAgent="claude"
          allowedAgents={['claude', 'codex', 'opencode', 'pi', 'antigravity', 'mcode', 'roami']}
          defaultModel={{ claude: 'claude-sonnet-4-5', codex: 'gpt-5.3-codex' }}
          agentSwitchStrategy="ask"
          workspace={{ mode: 'path', path: '/srv/workspaces/team-a/billing-api' }}
          folders={[
            {
              alias: 'prd-docs',
              type: 'path',
              path: '/srv/workspaces/team-a/prd',
              access: 'ro',
              locked: true,
            },
            {
              alias: 'ticket-context',
              type: 'virtual',
              access: 'ro',
              files: [{ path: 'TICKET-408.md', content: '# 修复账单聚合超时\n...' }],
            },
          ]}
          skills={[
            {
              source: 'inline',
              name: 'corp-code-review',
              description: '企业 Go 服务代码规范',
              skillMd: '---\nname: corp-code-review\n---\n修改后必须运行 go test。',
              locked: true,
            },
          ]}
          mcps={[
            {
              name: 'jira',
              transport: 'streamable_http',
              url: 'https://mcp.example.com/jira',
              headerSecretRefs: { Authorization: 'jira_bot_token' },
              locked: true,
            },
          ]}
          features={{
            terminal: true,         // 顶栏「对话 | 终端」实时 xterm.js 终端
            liveTerminalTail: true, // 对话视图底部可折叠「实时输出（终端）」小窗
            fileExplorer: true,     // 右侧可折叠文件工作区（支持在线预览与 @ 引用）
            folderUpload: true,     // 工作区上传文件 / 目录
            fileUpload: true,       // 对话输入区上传附件并自动插入 @path
            voiceInput: true,       // 对话输入区语音输入（走 /api/sdk/speech/transcribe）
            skillDrawer: true,      // 右侧 Skill/MCP 抽屉（含上传 Skill 包/目录与导入 mcp.json）
            sessionHistory: true,   // 顶栏会话列表与 + 新建会话
            sessionReset: true,     // 顶栏清空当前会话（保留工作区文件与能力）
            serverConfig: true,     // 顶栏远程地址状态与可编辑弹层
          }}
          permissions={{
            allowAgentSwitch: true,
            allowWorkdirChange: true,
            allowUserManageSkills: true,
            allowUserManageMcps: true,
            allowServerConfig: true,
          }}
          onSessionChange={(sess) => console.log('Active session:', sess.sessionId)}
          onAgentChange={(evt) => console.log('Agent switched:', evt)}
          onWorkspaceChange={(workdir, wsId) => console.log('Workdir changed:', workdir, wsId)}
        />
      </div>
    </RoamiProvider>
  )
}
```

> **集成最佳实践**：如果你的业务页面有「精简对话 / 完整工作台」这类视图切换按钮，请始终渲染**同一个 `<RoamiAgentStudio />` 实例**，只通过切换 `features.fileExplorer` / `permissions.allowWorkdirChange` 控制布局，不要条件卸载替换组件——这样切布局时正在执行的会话和对话流完全不会闪烁或断开。

如果只需要嵌入极简侧边栏，也可使用 `<RoamiAgentChat />`（默认收起右侧文件树，保留对话/实时终端、会话列表、文件上传与语音输入）：

```tsx
import { RoamiAgentChat } from '@roami/agent-sdk/ui'

<RoamiAgentChat
  sessionMode="multi"
  defaultAgent="codex"
  workspace={{ mode: 'managed', files: [{ path: 'schema.json', content: '{}' }] }}
/>
```

### 4.2 React Headless Hooks（完全自绘 UI）

```tsx
import { useRemoteConnection, useAgentSession } from '@roami/agent-sdk/react'

function CustomAgentPanel() {
  const { endpoint, status, probe, configure } = useRemoteConnection()
  const {
    agents, agent, switchAgent,
    sessions, session, selectSession, newSession, resetSession, interruptSession, deleteSession,
    workdir, setWorkdir, files, readFile,
    skills, userSkills, uploadSkill, userMcps, importMcps,
    messages, awaitingReply, send,
  } = useAgentSession({
    sessionMode: 'multi',
    defaultAgent: 'claude',
    workspace: { mode: 'path', path: '/srv/workspaces/team-a/app' },
    pollTranscript: true,
  })

  // 运行时切换远程 Roami 地址：
  // await configure({ serverUrl: 'https://roami-bj.example.com:13579', nodeId: 'gpu-02', token: newToken })
  return (
    <div>
      <div>远程状态：{status}（{endpoint.serverUrl}，{probe?.latencyMs ?? '-'}ms）</div>
      {/* 自行渲染会话列表、智能体列表、消息、文件预览与 Skill/MCP 上传 */}
    </div>
  )
}
```

### 4.3 Web Component（Vue 3 / Angular / 原生 HTML）

Shadow DOM 完全隔离宿主 CSS，不依赖宿主 React 环境：

```html
<roami-agent-studio
  id="agent-studio"
  server-url="https://roami.example.com:13579"
  node-id="devbox-sh-01"
  agent="codex"
  workdir="/srv/workspaces/team-a/billing-api"
  theme="dark"
  locale="zh-CN"
  style="height: 680px"
></roami-agent-studio>

<script type="module">
  import { registerRoamiElements } from '@roami/agent-sdk/element'

  registerRoamiElements()

  const el = document.getElementById('agent-studio')
  el.config = {
    serverUrl: 'https://roami.example.com:13579',
    nodeId: 'devbox-sh-01',
    token: async () => (await fetch('/bff/roami-token').then((r) => r.json())).token,
    defaultAgent: 'codex',
    workspace: { mode: 'path', path: '/srv/workspaces/team-a/billing-api' },
    folders: [{ alias: 'specs', type: 'path', path: '/srv/workspaces/team-a/specs', access: 'ro' }],
    skills: [{ source: 'registry', name: 'corp-code-review', locked: true }],
    mcps: [{ name: 'jira', transport: 'streamable_http', url: 'https://mcp.example.com/jira' }],
  }

  el.addEventListener('roami:agent-change', (e) => console.log('agent:', e.detail))
  el.addEventListener('roami:workspace-change', (e) => console.log('workspace:', e.detail))
</script>
```

### 4.4 Hosted Iframe（强隔离 / 零构建接入）

```ts
import { createRoamiIframe } from '@roami/agent-sdk/embed'

const handle = createRoamiIframe({
  container: document.getElementById('agent-slot')!,
  serverUrl: 'https://roami.example.com:13579',
  token: async () => (await fetch('/bff/roami-token').then((r) => r.json())).token,
  initialProps: {
    defaultAgent: 'claude',
    workspace: { mode: 'path', path: '/srv/workspaces/team-a/billing-api' },
    skills: [{ source: 'registry', name: 'corp-code-review' }],
    mcps: [{ name: 'jira', transport: 'streamable_http', url: 'https://mcp.example.com/jira' }],
  },
})

handle.on('roami:ready', (payload) => console.log('Iframe ready:', payload))

// 运行时动态更新工作目录或智能体
await handle.updateProps({
  defaultAgent: 'codex',
  workspace: { mode: 'path', path: '/srv/workspaces/team-a/orders-api' },
})
```

---

## 核心配置详解

### 1. 远程地址与多机 Hub 路由

- **直连单机 Roami**：只传 `serverUrl: "https://devbox.example.com:13579"`，请求打向 `https://devbox.example.com:13579/api/...`。
- **经由 Roami Hub 路由到指定机器**：同时传 `serverUrl: "https://hub.example.com"` 和 `nodeId: "devbox-sh-01"`，SDK 自动将业务 API 与终端 WS 路由到 `/n/devbox-sh-01/api/...`，同时保持换票端点 `/api/sdk/tokens` 走 Hub 本地。
- **运行时动态切服**：调用 `client.setEndpoint({ serverUrl, nodeId, token })`（或在 UI 顶栏点击远程连接按钮修改），所有已订阅的 React 组件会自动重连并刷新智能体列表。
- **HTTPS 与自签证书**：生产建议通过反向代理配置受信任 HTTPS 证书；开发机使用 Roami 默认自签证书时，需先在浏览器访问一次 `https://<roami-host>:13579` 或安装 `/cert.crt` 根证书，否则跨域 `fetch` 与 `wss://` 会被浏览器拦截。

### 2. 会话管理（持久化、会话列表、清空与新建）与多用户隔离

后端在 `<dataDir>/sdk-state.db`（SQLite WAL）中持久化全部逻辑会话、工作区与用户能力库，重启 Roami 后会话记录和渲染对话历史自动恢复。

**四种 `sessionMode`：**

| 模式 | 行为 | 适用场景 |
| --- | --- | --- |
| **`multi`（默认）** | 打开/刷新页面自动调用 `POST /api/sdk/sessions/ensure` 恢复当前用户最近活跃会话（仅 0 条时新建第 1 条）；顶栏内置「会话列表」「清空」「+ 新建」 | 绝大多数业务工作台与 AI 侧边栏 |
| **`bound`** | 配合 `scopeKey`（如 `plan:SITest3`）幂等绑定业务对象，切换业务实体自动切到专属会话 | 按方案/工单/项目隔离对话的平台 |
| **`single`** | 隐藏会话列表，每用户固定 1 条持久会话，保留「清空当前（Reset）」 | 极简助手浮窗 |
| **`controlled`** | 完全由上层传 `sessionId` 控制，SDK 绝不隐式建会话 | 上层自建左侧会话导航栏 |

**多用户与多租户隔离（由 BFF 签发的 `EmbedToken` 强制执行）：**
- 每个请求的属主由不可伪造的四元组 `(appId, tenantId, subject)` 确定；跨用户访问任何会话、工作区、文件或 Skill/MCP 库一律返回 `404`。
- 每个用户的 Agent 对话历史（`projects/`、`sessions/`）、托管工作区与上传的 Skill 库全部物理隔离在 `<dataDir>/sdk-tenants/<appId>/<tenantId>/<userId>/` 下，**绝不写入或软链宿主机 `~/.claude/projects` 与 `~/.codex/sessions`**；Claude 会话启动时显式绑定唯一 `--session-id <uuid>`（唤醒时自动 `--resume <uuid>`），杜绝同目录多会话串台。
- 单用户活跃 PTY 并发超上限（默认 4）时，服务端自动 LRU 休眠最早空闲会话（保留完整历史，下次发消息无感唤醒）。

### 3. 工作目录（`workspace`）与上下文文件夹（`folders`）

支持四种工作目录接入模式：

| 模式 | 配置示例 | 说明 |
| --- | --- | --- |
| **模式 A：托管用户沙箱（多用户推荐）** | `{ mode: 'managed', files: [...] }` | 在 `sdk-tenants/<app>/<tenant>/<user>/workspaces/<wsId>/workdir` 为当前用户创建独立持久工作目录 |
| **模式 B：服务端路径** | `{ mode: 'path', path: '/srv/workspaces/app', allowCreate: false }` | 绑定远端宿主机目录，强制校验落在 `allowedRoots` 内 |
| **模式 C：临时上传 / 虚拟文件树** | `{ mode: 'upload', files: [{ path: 'src/app.ts', content: '...' }] }` | 在当前用户隔离根下物化临时目录，支持右侧文件区增量上传文件与本地文件夹（`webkitdirectory`） |
| **模式 D：Git Worktree** | `{ mode: 'worktree', repoPath: '/srv/workspaces/repo', baseBranch: 'main', branch: 'fix/408' }` | 复用 Roami `internal/worktree` 为当前会话拉出独立分支工作区 |

附加文件夹 `folders[]` 支持 `type: 'path'`（宿主机白名单目录）与 `type: 'virtual'`（内存文件数组），默认 `access: 'ro'` 只读，可通过 `locked: true` 禁止终端用户卸载。右侧文件工作区支持在线预览文本/代码/Markdown 文件并一键 `@` 插入对话或终端。

### 4. Skill / MCP 注入与用户自上传能力库

除宿主通过 Props 注入外，SDK 还提供按 `(appId, tenantId, userId)` 隔离持久化的**用户能力库**（点击顶栏「Skills · MCP / 能力」抽屉即可管理）：
- **上传 Skill**：支持上传 `.zip` / `.tar.gz` Skill 压缩包（自动防 Zip Slip / Zip Bomb、禁止符号链接、自动解析 `SKILL.md` Frontmatter）、上传本地 Skill 目录（`webkitdirectory`）或单文件 `SKILL.md`；上传一次，默认跨该用户的所有新会话自动生效。
- **上传 / 导入 MCP**：支持上传或粘贴标准 `mcp.json`（兼容 Claude / Cursor `{"mcpServers": {...}}` 格式批量导入），逐条校验 `allowedMcpHosts` 并自动拦截未经授权的本地 `stdio` 命令，返回详细的 `imported` / `rejected` 明细。
- **合并优先级**：`宿主锁定（locked: true） > 当前会话显式传入 > 用户能力库默认启用`。

每个 SDK 会话启动前，后端在 `~/.roami/sdk-overlays/<sessionId>/` 物化独立运行视图，**绝不写入宿主机全局 `~/.claude` / `~/.codex` / `~/.agents`**，会话关闭即自动清理：

| 智能体 | Skill / MCP 隔离注入机制 | 变更生效方式 |
| --- | --- | --- |
| **Claude Code** | `CLAUDE_CONFIG_DIR`（隔离 `skills/` + 用户独立 `projects/`/`sessions/`）+ `--session-id` / `--resume` + `--mcp-config --strict-mcp-config` + `--add-dir` | 重载生效 |
| **Codex CLI** | 隔离 `CODEX_HOME`（用户独立 `sessions/` + `skills/` + `config.toml` `[mcp_servers.*]`）+ `--add-dir` | 重载生效 |
| **OpenCode** | `XDG_CONFIG_HOME` + `OPENCODE_CONFIG`（`opencode.json`） | 重载生效 |
| **Pi** | `PI_CODING_AGENT_DIR` + 独立 `skills/` 与 `mcp.json` | 重载生效 |
| **Antigravity** | `ANTIGRAVITY_SKILLS_DIR` + `ANTIGRAVITY_MCP_CONFIG` | 重载生效 |
| **MiniMax Code (`mcode`)** | 隔离 `MINIMAX_DATA_DIR`（受 `StrictScopedLauncher` 保护）+ `skills/` + `mcp.json` | 重载生效 |
| **Roami 内置助手** | `agent-runtime` 会话级 Overlay | **真热重载** |

**MCP 安全约束：**
- 浏览器前端允许传入 `streamable_http` / `sse`（命中 `allowedMcpHosts` 白名单）或 `ref`（引用服务端预登记名称）。
- 浏览器前端**禁止直接传入任意 `stdio` 命令**（返回 `403 MCP_STDIO_FORBIDDEN`）；仅允许引用服务端在 `EmbedToken.allowedStdioTemplates` 中显式授权的模板 ID。

---

## 远端 HTTP / WebSocket 接口速查（非 JS 客户端直连）

| 端点 | 鉴权 | 用途 |
| --- | --- | --- |
| `GET /api/sdk/health` | 公开 | 探测远端 Roami 可达性、版本与支持能力 |
| `GET/PUT /api/sdk/config` | 管理员 Cookie | 读取/保存并热重载 SDK 服务端配置（Web 设置页使用） |
| `POST /api/sdk/tokens` | `X-Roami-SDK-Key` 或管理员 Cookie | BFF 签发短期 `Scoped EmbedToken`（支持 `appId`/`tenantId`/`subject`） |
| `POST /api/sdk/ws-ticket` | `Bearer EmbedToken` | 签发 30 秒一次性 WebSocket Ticket |
| `GET /api/sdk/agents` | `Bearer EmbedToken` | 动态获取当前 Token 授权的可用智能体列表 |
| `POST /api/sdk/workspaces` | `Bearer EmbedToken` | 创建/校验工作区（`managed`/`path`/`upload`/`worktree`）并挂载 `folders[]` |
| `GET /api/sdk/workspaces/:id/files` | `Bearer EmbedToken` | 列出工作区内文件（自动过滤 `.git`/`.worktrees`/`.venv`/`node_modules`） |
| `PUT /api/sdk/workspaces/:id/files` | `Bearer EmbedToken` | 增量上传虚拟文件或本地文件夹 |
| `GET /api/sdk/workspaces/:id/file?path=...` | `Bearer EmbedToken` | 预览工作区内单个文件内容（带路径围栏与 512KB 预览上限） |
| `GET /api/sdk/sessions` | `Bearer EmbedToken` | 列出当前用户的持久化会话列表（按最近活跃排序） |
| `POST /api/sdk/sessions/ensure` | `Bearer EmbedToken` | 按 `scopeKey` 幂等恢复已有会话，0 条时初始化 1 条 |
| `POST /api/sdk/sessions` | `Bearer EmbedToken` | 显式新建一条智能体会话 |
| `GET /api/sdk/sessions/:id` | `Bearer EmbedToken` | 获取单个会话状态（强制属主校验） |
| `PATCH /api/sdk/sessions/:id` | `Bearer EmbedToken` | 重命名会话标题、更新 `contextEnvelope` 或归档 |
| `POST /api/sdk/sessions/:id/reset` | `Bearer EmbedToken` | 清空当前对话上下文（旋转 `providerSessionId`，保留工作区与能力） |
| `POST /api/sdk/sessions/:id/interrupt` | `Bearer EmbedToken` | 向运行中智能体发送 `Ctrl+C` 中止当前轮次 |
| `GET /api/sdk/sessions/:id/transcript` | `Bearer EmbedToken` | 增量读取该会话隔离目录的真实对话记录（休眠后仍可读） |
| `GET /api/sdk/sessions/:id/tail` | `Bearer EmbedToken` | 获取最近终端输出行（用于底部折叠「实时输出（终端）」小窗） |
| `POST /api/sdk/sessions/:id/messages` | `Bearer EmbedToken` | 发送用户指令（休眠会话自动 `--resume` 唤醒，首条自动生成标题） |
| `POST /api/sdk/sessions/:id/switch-agent` | `Bearer EmbedToken` | 同工作区切换智能体（支持 `clean` / `handoff`） |
| `PATCH /api/sdk/sessions/:id/overlay` | `Bearer EmbedToken` | 动态更新会话 Skill / MCP 配置 |
| `DELETE /api/sdk/sessions/:id` | `Bearer EmbedToken` | 结束并删除会话，清理 Overlay 目录 |
| `GET /api/sdk/skills` | `Bearer EmbedToken` | 列出当前用户的上传 Skill 库 |
| `POST /api/sdk/skills/upload` | `Bearer EmbedToken` | 上传 `.zip`/`.tar.gz`/本地目录/`SKILL.md` 到当前用户 Skill 库 |
| `PATCH / DELETE /api/sdk/skills/:id` | `Bearer EmbedToken` | 开关默认启用或删除用户上传的 Skill |
| `GET /api/sdk/mcps` | `Bearer EmbedToken` | 列出当前用户的 MCP 库（鉴权头脱敏） |
| `POST /api/sdk/mcps/import` | `Bearer EmbedToken` | 上传 `mcp.json` 或 JSON Body 批量导入 MCP（带 Host/Stdio 安全校验） |
| `PATCH / DELETE /api/sdk/mcps/:id` | `Bearer EmbedToken` | 开关默认启用或删除用户 MCP |
| `POST /api/sdk/speech/transcribe` | `Bearer EmbedToken` | 上传 16kHz 单声道 WAV 语音进行 ASR 转写 |
| `GET /api/term/native/:id?ws_ticket=...` | 一次性 `ws_ticket` | 建立远程原生终端 WebSocket 实时流 |
| `GET /embed/agent` | 公开壳 + `frame-ancestors` | Hosted Iframe 宿主页面 |

---

## 常见问题排查

| 现象 / 错误码 | 原因 | 解决方法 |
| --- | --- | --- |
| 预检请求 `OPTIONS` 返回 `403` | 前端页面 Origin 未加入服务端白名单 | 将前端完整 origin（含协议与端口）加入 `sdk.allowed_origins` 或 `ROAMI_SDK_ALLOWED_ORIGINS` |
| `403 FORBIDDEN_BY_POLICY` | 请求的 `workdir` / `folders` 超出 `allowedRoots`，或 `agent` 不在 `allowedAgents` 内 | 检查服务端 `sdk.allowed_roots` 与 BFF 签发 `EmbedToken` 时的范围声明 |
| `403 MCP_STDIO_FORBIDDEN` | 前端尝试直接声明未经授权的 `stdio` MCP | 改为远程 `streamable_http`/`sse` MCP，或在服务端配置白名单模板并通过 `allowedStdioTemplates` 授权 |
| `403 MCP_HOST_FORBIDDEN` | MCP URL 的域名不在 `allowedMcpHosts` 中 | 在 `sdk.allowed_mcp_hosts` 与 BFF Token 中放行该域名 |
| `401 UNAUTHORIZED` | `EmbedToken` 过期，或重复使用了同一个 `ws_ticket` | 在 `RoamiProvider` 的 `token` 回调中每次从 BFF 获取/刷新有效 Token；每次建连 WS 重新调用 `mintWsTicket()` |
| 浏览器提示 `Failed to fetch` / 证书错误 | 远端 Roami 使用自签 HTTPS 证书且浏览器未信任 | 生产环境使用受信任证书反代，或本地先信任远端 `/cert.crt` CA 证书 |
