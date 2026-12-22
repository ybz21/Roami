<!-- design-summary: 插件前后端分离架构设计：消除宿主前端硬编码面板，建立独立插件 UI 包 + Sandboxed Webview + Bridge SDK 机制 -->
# 插件前后端分离架构设计（Plugin UI Decoupling）

## 一、现状与核心问题

目前 Roami 插件系统已经实现了**后端解耦**（`plugins/<name>/` 自注册、`pkg/plugin/manifest` 声明式贡献、`roami plugin install` 独立安装与子进程生命周期管理），但**前端仍然强耦合在宿主 Web 项目中**。

### 1.1 现状代码事实

- 宿主前端 [`frontend/src/components/plugins/PluginsPanel.tsx`](../../../frontend/src/components/plugins/PluginsPanel.tsx#L22-L23) 通过硬编码插件 ID 挂载专用面板：
  - `HOST_MONITOR_ID = 'roam.host-monitor'` → 硬编码渲染 [`HostMonitorPanel.tsx`](../../../frontend/src/components/plugins/HostMonitorPanel.tsx)
  - `KEEPALIVE_ID = 'roam.keepalive'` → 硬编码渲染 [`KeepalivePanel.tsx`](../../../frontend/src/components/plugins/KeepalivePanel.tsx)
- 集群中心 [`HubPage.tsx`](../../../frontend/src/components/cluster/HubPage.tsx#L19) 为复用监控面板，直接 `import HostMonitorPanel` 并手写 `fetchSnapshot` 适配。
- 插件清单 [`pkg/plugin/manifest/manifest.go`](../../../pkg/plugin/manifest/manifest.go#L72-L79) 的 `Contribs` 仅有 `Commands`、`NotificationSinks`、`ConfigGroups`、`ConfigFields`、`StatusItems`，**缺少前端视图（`Views`）贡献点**。

### 1.2 这种机制带来的五个结构性问题

1. **第三方 / 外部插件无法自带 UI**：通过 `roami plugin install` 安装的外部插件只能使用宿主提供的通用配置表单和命令按钮，无法交付仪表盘、可视化分析、交互式控制台等富界面。
2. **宿主前端无限膨胀、违背插件化初衷**：每增加一个带 UI 的内置插件，都要修改宿主 `frontend/src/`、重新编译整个主前端包（含 Monaco/ECharts/AntD 全量 bundle）并重新发布 `roami` 主二进制。
3. **版本漂移与契约脆弱**：外部插件或热更插件升级后，若后端命令返回结构变化，硬编码在宿主里的前端组件无法同步升级，极易白屏或报错。
4. **安全与故障隔离缺失**：插件前端代码与宿主共享同一 JS 运行时、DOM 和认证上下文，一个插件页面的未捕获异常、内存泄漏或样式污染会直接拖垮主应用。
5. **跨节点（Cluster Hub）复用成本高**：中心节点查看远端节点插件界面时，必须要求中心前端提前内置该插件的 TSX 代码，远端新装插件在中心侧根本无法渲染。

---

## 二、方案选型对比

| 方案 | 原理 | 优点 | 缺点 | 适用场景 |
| :--- | :--- | :--- | :--- | :--- |
| **A. 声明式 Schema UI（SDUI）** | 插件仅返回 JSON 布局/卡片/表格描述，宿主统一渲染 | 零安全风险、风格 100% 统一、体积极小 | 表达力受限，复杂图表/自定义交互/实时画布很难表达 | 简单状态卡、配置页、底部 `StatusItems`（已有） |
| **B. 动态加载 ES Module（Module Federation / Import Map）** | 宿主运行时 `import()` 插件 JS 挂载到主 React 树 | 共享主题与组件库、无 iframe 边框感 | **无安全隔离**（插件可直接读宿主 Cookie/LocalStorage/DOM）、React/AntD 版本强锁死、第三方插件崩溃会带崩宿主 | 仅适合完全受控的同仓微前端，不适合第三方插件生态 |
| **C. 独立静态资源 + Sandboxed `iframe` + Bridge SDK（推荐）** | 每个插件产出独立静态目录 `ui/dist/`，宿主通过受限路由提供资源并用 `sandbox` iframe 挂载，通过 `postMessage` 协议通信 | **真正的前后端分离**、框架无关（React/Vue/原生 HTML 均可）、强安全与故障隔离、支持独立发版与跨节点代理、与 VS Code Webview / Grafana / Home Assistant 业界实践一致 | 需定义一套简洁的 Bridge 协议与主题 Token 同步机制 | **所有自定义插件面板（builtin 与外部插件统一）** |

**结论：采用「双轨分层」——轻量指标/配置继续走现有声明式 `StatusItems` / `ConfigFields`，所有自定义交互面板统一采用方案 C（插件自带静态 UI + Sandboxed `iframe` + 宿主 Bridge SDK）。**

---

## 三、目标架构设计

### 3.1 目录与打包形态统一（Builtin 与外部插件完全同构）

每个带前端的插件把前后端收拢在**同一个插件目录**内，彻底从宿主 `frontend/src/` 剥离：

```text
plugins/hostmonitor/
  register.go          # manifest 声明 contributes.views
  hostmonitor.go       # Go 后端命令实现
  ui_embed.go          # //go:embed ui/dist/* （仅 builtin 插件用于随二进制分发）
  ui/                  # 独立前端子项目（可独立 dev/build/test）
    index.html
    src/
    dist/              # 构建产物（纯静态 HTML/JS/CSS）
```

- **外部插件包（`node` / `exec`）**：安装到 `$ROAMI_HOME/plugins/installed/<id>/<version>/ui/`，与 `roam-plugin.json` 同目录打包分发，宿主零重新编译即可渲染新插件界面。
- **Builtin Go 插件**：开发期与打包结构与外部插件完全一致，仅多一层 `embed.FS` 注册静态文件，宿主前端 `frontend/src/components/plugins/` **不再包含任何特定插件的业务组件**（彻底删除 `HostMonitorPanel.tsx`、`KeepalivePanel.tsx` 及 `PluginsPanel.tsx` 里的插件 ID 硬编码）。

### 3.2 Manifest 新增 `contributes.views` 贡献点

在 `pkg/plugin/manifest/manifest.go` 的 `Contribs` 中新增 `Views []ViewContrib`：

```json
{
  "contributes": {
    "views": [
      {
        "id": "dashboard",
        "title": { "zh-CN": "监控", "en-US": "Monitor" },
        "entry": "ui/dist/index.html",
        "slot": "pluginDetailTab",
        "order": 10,
        "supportsMobile": true
      }
    ]
  }
}
```

- `slot` 支持扩展挂载点：
  - `subpage`（**富交互插件推荐**，如主机监控、会话守护）：独立 URL 二级页面 `#/plugins/:id/:viewId`，桌面端左上角放 `BackLink` + 标题，下方 100% 铺满可用工作区（不再挤在插件列表弹窗里）；手机端自动以全屏二级页呈现（单返回栏 + 单滚动容器，不叠加 overlay 历史栈，符合 `Mobile Material UI` 规范）；配置/命令/权限/审计收进右上角次级入口。
  - `pluginDetailTab`（轻量插件）：内嵌在插件详情页 Tab 中。
  - `nodeInspector`（集群 Hub 远端节点检查页）：透明代理远端节点自带的插件 UI。
- `PluginsPanel.tsx` 与二级页路由组件只需通用遍历 `manifest.contributes.views`，渲染统一的 `<PluginWebview pluginId={m.id} view={v} />` 容器，**零插件特判**；插件内部二级视图可通过 Bridge `plugin:setSubRoute` 同步子路由，支持浏览器与手机返回键逐层回退。

### 3.3 静态资源托管与安全隔离边界

1. **统一路由**：宿主提供只读静态接口：
   - 本机：`GET /api/plugins/:id/ui/*filepath`
   - 集群远端节点：`GET /n/:nodeId/api/plugins/:id/ui/*filepath`（Cluster Hub 天然透传远端节点自带的插件 UI，中心无需预装！）
2. **路径与内容安全**：
   - 严格 `filepath.Clean` + `embed.FS` / `os.DirFS` 根限定，杜绝路径穿越；
   - 响应头强制设置严格 CSP（`default-src 'self'; connect-src 'none'; object-src 'none'; frame-ancestors 'self'`）——**插件前端不允许直接发任意网络请求**，所有数据与操作必须走宿主 Bridge！
3. **iframe 沙箱属性**：
   - 使用 `<iframe sandbox="allow-scripts allow-forms" />`（**不给 `allow-same-origin`**）：
     - 插件 UI 处于 opaque origin，**无法读取宿主 Cookie / localStorage / DOM**；
     - 即使插件 UI 存在 XSS 或 JS 崩溃，也被完全隔离在 iframe 内，不影响主应用。

### 3.4 宿主 ↔ 插件 UI 通信协议（Bridge SDK）

提供极轻量的零依赖前端 SDK（如 `pkg/plugin/ui-sdk` / `@roami/plugin-ui`，< 3 KB），基于 `window.postMessage` 实现双向 RPC：

1. **宿主 → 插件（上下文同步）**：
   - `host:init` / `host:context`：推送 `theme`（`dark` | `light`）、`tokens`（宿主全套 CSS 变量 `--bg-base` / `--bg-container` / `--accent` / `--ok` / `--warn` / `--danger` / `--fs-*` / `--sp-*` / `--r-*`，保证视觉与宿主 100% 一致）、`locale`（`zh-CN` | `en-US`）、`layout`（`size` / `pointer` 粗细指针）、`visible`（页面/Tab 是否可见，不可见时插件必须暂停轮询，从协议层落实 `Refresh Budgets`）。
2. **插件 → 宿主（受控能力调用）**：
   - `plugin:runCommand(command, args)`：宿主代为执行该插件自己声明的命令（`POST /api/plugins/:id/run`），复用宿主鉴权、manifest 权限白名单与审计日志；
   - `plugin:confirm(title, message)` / `plugin:toast(level, text)`：复用宿主原生弹窗与通知，保证桌面与手机端交互一致；
   - `plugin:navigate(target)`：请求宿主跳转（如从监控面板跳转到某个会话），仅允许宿主白名单路由；
   - `plugin:resize(height)`：向宿主报告内容高度或声明 `fillViewport` 铺满模式，避免双滚动条。

---

## 四、性能与体验约束

1. **首屏与内存控制**：
   - 插件 UI 仅在用户切到对应 Tab 时懒加载 iframe，离开页面（非保留态）或关闭弹窗时销毁 iframe，**不常驻后台消耗浏览器内存**；
   - 复用宿主推送的 `visible: false` 事件暂停内部轮询。
2. **设计一致性**：
   - 宿主通过 `host:context` 把当前主题的 CSS Custom Properties 注入 iframe `:root`，插件 UI 直接消费 `--bg-base` / `--text-primary` / `--accent` 等变量，暗/亮色切换零闪烁。
3. **移动端兼容**：
   - 宿主同步 `data-size` 与 `data-pointer` 到 iframe，插件 UI 按同一断点适配触控热区（≥44px）和单栏排版。

---

## 五、分阶段迁移路线

| 阶段 | 内容 | 验收标准 |
| :--- | :--- | :--- |
| **Phase 1：建立底座** | 在 `pkg/plugin/manifest` 增加 `Views`；后端新增 `/api/plugins/:id/ui/*`（含 CSP 与 `fs.FS` 注册）；前端实现通用 `<PluginWebview />` 与轻量 Bridge SDK | 示例插件 `plugins/examples/hello-ui` 不改宿主前端即可在插件页渲染并调用自身命令 |
| **Phase 2：标杆迁移（`roam.host-monitor`）** | 将 `HostMonitorPanel` 迁入 `plugins/hostmonitor/ui/` 并用 `embed.FS` 内嵌；`HubPage` 改用 `<PluginWebview />` 代理远端节点 UI | 主机监控功能与测试 100% 回归通过，删除宿主内 `HostMonitorPanel.tsx` |
| **Phase 3：彻底去硬编码** | 将 `KeepalivePanel` 迁入 `plugins/keepalive/ui/`；清除 `PluginsPanel.tsx` 中的 `HOST_MONITOR_ID` / `KEEPALIVE_ID` 特判 | 宿主 `frontend/src/components/plugins/` 零特定插件业务代码 |
| **Phase 4：开放生态与脚手架** | 更新 `roami plugin dev init` 生成带 `ui/` 模板与热重载代理的插件脚手架；更新 `docs/design/plugin/05-manifest.md` 与 `09-plugin-development.md` | 外部开发者可用 `roami plugin install` 交付完整带 UI 的插件 |
