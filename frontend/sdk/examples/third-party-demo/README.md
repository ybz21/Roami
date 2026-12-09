# Roami Agent UI SDK 第三方接入 Demo

可运行的第三方平台示例，完整演示 `@roami/agent-sdk` 的远程连接与多形态嵌入能力。

## 快速启动

```bash
cd frontend/sdk
npm install
npm run demo
```

浏览器打开终端输出的地址（默认 `http://127.0.0.1:5188`）：

- **内置模拟远端（默认）**：无需启动后端，直接体验智能体切换（Claude Code / Codex / OpenCode / Pi / Antigravity / Roami 助手）、工作目录设置与 `/etc` 越界策略拦截、本地文件夹上传（`webkitdirectory`）、挂载文件夹 `@` 引用、动态注入 Skill/MCP 与实时 Overlay 预览。
- **直连真实 Roami**：点击顶部「直连真实 Roami」，填写远端 Roami 的 `serverUrl`（如 `https://roami.example.com:13579`）、可选 Hub `nodeId` 与 BFF 签发的 `EmbedToken`，点击「应用远程配置」即可直连真实后端。
- **三种形态切换**：支持在顶栏一键切换 `React Studio`（`<RoamiAgentStudio />`）、`React Chat`（`<RoamiAgentChat />`）与 `Web Component`（Shadow DOM `<roami-agent-studio>`），以及「全宽工作台 / 右侧抽屉」与「暗色 / 亮色」主题。

## 构建静态产物

```bash
cd frontend/sdk
npm run build:demo
```
