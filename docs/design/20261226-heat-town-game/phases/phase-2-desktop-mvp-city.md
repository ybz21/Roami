# Phase 2：桌面端 3D 城建 MVP（云湖起步 16×16 片区）

> **前置依赖**：Phase 1（后端 `/api/town/*` 与本地基础 GLB 就绪）· **平台**：仅桌面端 · **预计工期**：4–6 天
> **交付目标**：上线立即可玩的桌面端 `#/town` 独立 3D 城建页，接通真实 Commit 与待办入账，稳跑 60 FPS 且零首屏包体增长。

## 1. 核心交付范围

### 1.1 路由接入与桌面端门禁
- 在现有 hash 路由接入 `#/town`，组件经 `React.lazy()` 独立分包（不污染主入口 chunk）。
- 入口读取 `useLayout().phone`：手机端返回简洁桌面端提示页，**不加载 Three.js 与 WebGL**。
- 首页「日历」入口：默认关闭（opt-in，在设置中开启后在日历顶栏显示一枚静态「3D 城市」入口按钮，零主动通知/弹窗）。

### 1.2 Three.js 场景与顶点色 InstancedMesh 渲染（`frontend/src/components/town/town-scene.ts`）
- 拉取起步片区 `chunk_3_3`（`16×16`）Go 权威地形，按烘焙后的单材质模型使用 `THREE.InstancedMesh` 批处理地形与道路（主通道 + 阴影通道总 Draw Call ≤ 60）。
- `OrbitControls` 平滑阻尼、俯仰角限位、`controls.target` 边界钳制；支持 `R` 键旋转朝向（输入框/IME 聚焦时自动忽略快捷键）。
- 双向射线拾取：同时支持「点击建筑 Mesh = 选楼」与「点击地面 = 选格」，解决高楼遮挡问题。
- 健壮性：`webglcontextlost/restored` 恢复、`document.visibilityState` 隐藏暂停 rAF、路由卸载完整 `dispose()` 所有几何体/材质/Renderer。

### 1.3 桌面端 UI 与 16 款精选商店（严格遵守 Roami UI 规范）
- 全部样式引用 `frontend/src/styles/tokens.css`（支持深浅主题），货币与状态图标全部使用 `frontend/src/icons.tsx` SVG 图标（不使用 emoji 符号），遵守 `prefers-reduced-motion` 与 `:where(html[data-pointer="fine"])` 悬停门禁。
- 上架 `product.html §6.1` 中的 16 款精选 1×1 模型（含 4 栋生产大楼），支持购买落子、旋转 90°、拆除退 50%、一步撤销（Undo）。
- **生产大楼真实事件回放**：进入 `#/town` 调用 `POST /api/town/settle`，把本次真实新增的 Commit/待办信用点在对应生产大楼上方以飘字回放（不二次加钱）；提供「高亮生产楼」开关（使用预创建统一半透明材质，绝不改共享原材质）。

## 2. 验收清单
- [ ] 桌面端 `1280×720` 与 `1920×1080` 深浅主题实开核验：无 HUD 重叠、无文档滚动条、商店与底部控制条布局清爽。
- [ ] 真实走通「在本地提交 1 次 Commit / 勾完今日待办 → 打开 `#/town` → 信用点真实入账 + 生产楼飘字 → 买楼 → 旋转 → 拆除 → 撤销」全流程。
- [ ] 性能实测：首次可交互 `< 2s`、稳态 `60 FPS`、离开 `#/town` 后 `renderer.info.memory` 归零；手机视口优雅显示桌面端提示。
- [ ] `npm run build`（含 `i18n:check`、`hover:check`、`tsc --noEmit`）与前端单测全绿。
