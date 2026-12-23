<!-- design-summary: 智能体会话透传会话 ID 绑定浏览器与手机，并在会话详情页嵌入实时屏与活跃时间 -->
# 智能体会话浏览器与手机实时屏设计

本方案解决多智能体会话并行操作浏览器（`roami chrome`）与手机（`roami adb`）时的归属识别与实时监控问题：通过自动读取 `$ROAMI_SESSION` 及支持显式 `--session` 参数，建立会话与标签页/手机设备的双向绑定和活跃时间追踪，并在每个会话详情页的右侧检查器内按需嵌入实时屏。

## 文档入口

- [交互原型（prototype.html）](./prototype.html)：支持深浅色切换、会话切换、实时活跃时间更新、模拟 Agent 点击操作与光圈反馈、浏览器/手机/双屏切换、观察/接管模式切换、全局反查视角及移动端 `MobileSubPage` 预览。
- [技术方案（tech.html）](./tech.html)：涵盖系统架构图、4 级身份透传优先级、`browsertabs` 扩展、`roami adb` 零侵入埋点、`internal/deviceactivity` 账本与冲突检测、多手机 `?serial=` 定向推流、SSE 刷新预算与分期落地清单。
