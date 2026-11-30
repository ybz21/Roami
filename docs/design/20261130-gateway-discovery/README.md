# 模型网关发现与调度

[设计首页](index.html) · [调用与调度示例](product.html) · [技术契约](tech.html) · [验收记录](acceptance.md)

接入方通过带鉴权的 `GET /v1/models` 读取 OpenRouter 格式的模型目录。网关身份位于模型 ID 内。节点上的智能体通过 `roami model list --enabled --json` 读取同一批路由及能力证据。
