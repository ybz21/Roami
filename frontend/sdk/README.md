# `@roami/agent-sdk`

把部署在远端的 Roami 多智能体工作台以 UI SDK 的形式嵌入第三方平台：支持配置**远程 Roami 地址（`serverUrl` + 可选 Hub `nodeId`）**、统一切换智能体（Claude Code / Codex / OpenCode / Pi / Antigravity / Roami 内置助手）、传入 Skill / MCP / 文件夹与设置工作目录。

## 1. 远程 Roami 服务端开启 SDK 接入

在远程 Roami 主机的 `~/.roami/config.yaml` 中配置 `sdk:`（或使用 `ROAMI_SDK_*` 环境变量）：

```yaml
sdk:
  enabled: true
  api_key: "" # 建议通过环境变量 ROAMI_SDK_API_KEY 注入
  allowed_origins:
    - https://your-platform.example.com
  frame_ancestors:
    - https://your-platform.example.com
  allowed_roots:
    - /srv/workspaces
  allowed_mcp_hosts:
    - mcp.example.com
```

## 2. 第三方服务端 BFF 签发受限 EmbedToken

```ts
import { RoamiClient } from '@roami/agent-sdk/client'

const bffClient = new RoamiClient({
  serverUrl: 'https://roami-remote.example.com:13579',
  apiKey: process.env.ROAMI_SDK_API_KEY!,
})

const { token, expiresAt } = await bffClient.mintEmbedToken({
  subject: 'tenant-1:alice',
  allowedAgents: ['claude', 'codex', 'opencode', 'roami'],
  defaultAgent: 'claude',
  allowedRoots: ['/srv/workspaces/team-a'],
  allowedMcpHosts: ['mcp.example.com'],
})
```

## 3. 前端 React 嵌入（配置远程地址）

```tsx
import { RoamiProvider, RoamiAgentStudio } from '@roami/agent-sdk'
import '@roami/agent-sdk/style.css'

export function EmbeddedAgent() {
  return (
    <RoamiProvider
      serverUrl="https://roami-remote.example.com:13579"
      nodeId="devbox-sh-01" // 可选：连接 Roami Hub 时路由到指定开发机
      token={async () => (await fetch('/bff/roami-token').then((r) => r.json())).token}
      theme="dark"
      locale="zh-CN"
    >
      <div style={{ height: 680, display: 'flex', flexDirection: 'column', minHeight: 0 }}>
        <RoamiAgentStudio
          defaultAgent="claude"
          allowedAgents={['claude', 'codex', 'opencode', 'pi', 'antigravity', 'roami']}
          workspace={{ mode: 'path', path: '/srv/workspaces/team-a/billing-api' }}
          folders={[
            { alias: 'prd-docs', type: 'path', path: '/srv/workspaces/team-a/prd', access: 'ro', locked: true },
          ]}
          skills={[
            { source: 'inline', name: 'corp-review', skillMd: '---\nname: corp-review\n---\nRun tests before finishing.', locked: true },
          ]}
          mcps={[
            { name: 'jira', transport: 'streamable_http', url: 'https://mcp.example.com/jira' },
          ]}
        />
      </div>
    </RoamiProvider>
  )
}
```

## 4. 非 React 平台嵌入（Web Component / Iframe）

```html
<roami-agent-studio
  server-url="https://roami-remote.example.com:13579"
  node-id="devbox-sh-01"
  agent="codex"
  workdir="/srv/workspaces/team-a/billing-api"
  theme="dark"
  style="height: 680px"
></roami-agent-studio>
<script type="module">
  import { registerRoamiElements } from '@roami/agent-sdk/element'
  registerRoamiElements()
</script>
```

## 5. 构建与测试

```bash
cd frontend/sdk
npm install
npm run typecheck
npm run test
npm run build
```
