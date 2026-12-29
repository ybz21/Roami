<!-- design-summary: 基于 Three.js 与 kayquer/kit-cidade-lowpoly（207 个免费 CC0 3D GLB 模型）的「Roami City 热力城建」完整产品与技术设计方案及可交互 3D 原型 -->
# 「Roami City · 热力 3D 城建」设计方案

基于 **Three.js** 与开源公共领域资产库 **[kayquer/kit-cidade-lowpoly](https://github.com/kayquer/kit-cidade-lowpoly)**（CC0 1.0，207 个免费低多边形 `.glb` 3D 城市模型），为 Roami 打造一套独立懒加载的 **3D 热力城市建造玩法**：把日常 GitHub PR、Git Commit、智能体会话、每日待办清零以及**闲置 Token 额度**转化为「热力值」与三类城建资源，在商店中购买真实 3D 建筑、道路、公园与地标，一步步把空地建成繁荣的专属城市。

## 文档导航

- [设计总览（index.html）](./index.html)：整体定位、与首页日历的联动闭环、视觉效果与分期路线图。
- [产品与数值设计（product.html）](./product.html)：热力值与三资源经济模型、闲置 Token 城建玩法、207 款 CC0 模型的 5 级商店解锁体系、道路自动拼接与零焦虑护栏。
- [技术架构方案（tech.html）](./tech.html)：CC0 资产分发与懒加载策略、Three.js 渲染与 `InstancedMesh` 性能优化、多格建筑占用与 `pas_N` 旋转动画、Go 幂等账本与 HTTP API 契约、手机端适配。
- [高保真 3D 交互原型（prototype.html）](./prototype.html)：直接加载 `kit-cidade-lowpoly` 真实 `.glb` 模型的 Three.js 城建原型，支持 360° 旋转缩放、热力商店购买落子、`R` 键旋转、拆除退款与三档光影切换。

## 为什么选 `kit-cidade-lowpoly`？

1. **零版权风险**：CC0 1.0 公共领域，个人与商业均可自由使用、修改与再分发。
2. **天生为 Web 3D 城建而生**：全部 207 个模型统一 `2×2` 网格标准、单文件 ≤ 150 KB、≤ 1,500 三角面、纯平色无大贴图，手机端与桌面端都能流畅跑满帧。
3. **品类极全、自带成长线**：覆盖住宅、商铺、写字楼、酒店、银行、电站、垂直森林、公园、火车站、游乐园、机场、道路、车辆、植被共 18 大类，且自带 `pas_N`（风车/摩天轮转子）动画节点。
