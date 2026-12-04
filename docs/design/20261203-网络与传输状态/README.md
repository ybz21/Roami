# 网络与传输：当前链路、STUN 来源与实时速率

设置 › 网络与传输（P2P）页目前只有「开关 + STUN 列表 + 三个参数」。用户看不出这次连接到底走的是直连还是中转、实际命中的是哪台 STUN，也看不到当前跑多快。本主题把这三件事做成页面顶部的一块「当前链路」状态，并明确区分**实时吞吐**与**链路带宽**。

- [设计总览（index.html）](index.html) — 问题、结论、已核实的浏览器事实与分期
- [产品设计（product.html）](product.html) — 信息架构、状态矩阵、文案与手机档
- [交互原型（prototype.html）](prototype.html) — 可切换直连/局域网/中转/连接中/关闭、桌面/手机与深浅主题
- [技术设计（tech.html）](tech.html) — `getStats()` 取 STUN 来源、`LinkStatus` 字段、后端改动边界与测试

状态：当前链路面板为设计稿；设置页底部的「打洞原理」折叠块已实现（原生 HTML/CSS）。关联既有设计：
[STUN 列表怎么挑的](../p2p/stun-servers.md)、
[通用传输与左边栏状态](../p2p/general-transport-plan.md)、
[P2P 直连技术拆解](../p2p/p2p-direct-transfer-tech.md)、
[底部状态条](../web/20-status-bar/index.html)。