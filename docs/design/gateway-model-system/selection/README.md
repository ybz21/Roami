# 网关与 Agent 模型选择

网关模型以稳定、可读的来源命名对 Agent 暴露；Agent 配置、会话选模和 `/model` 使用同一目录契约。选择器呈现模型来源、能力和证据，不把内部 UUID 当作用户主要识别信息。

- [设计总览](index.html)
- [产品与交互](product.html)
- [技术方案](tech.html)
- [选择器原型](prototype.html)

当前实现范围：网关已配置列表、专业 Agent 绑定、Roami Main/Worker 和会话/任务选模共用模型身份与能力目录。CLI 原生动态发现与网关命名兼容仍按技术方案分阶段落地；本稿不表示这些适配器均已完成。
