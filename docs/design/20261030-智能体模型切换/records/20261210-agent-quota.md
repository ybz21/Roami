# 智能体额度接入

额度跟随节点当前生效的模型连接。智能体卡片显示可用额度和重置时间，管理页展示完整窗口及观测来源。以下查询都在 Go 中执行。

| Agent | 可查询的额度 | 凭据来源 |
| --- | --- | --- |
| Roami | 网关共享日限额、已结算后的余额和账期重置时间 | 本机网关台账 |
| Antigravity CLI | 当前 Google 账号的模型组窗口 | 已登录的 CLI，使用 `agy usage --json` |
| Codex | 当前 ChatGPT 账号的限额窗口 | 已登录的 Codex App Server，使用 `account/rateLimits/read` |
| Claude Code | Claude 订阅的时段和模型窗口 | Claude Code 本机 OAuth |
| MiniMax Code | MiniMax Token Plan 额度 | 已启用的官方 MiniMax 模型预设密钥，或节点进程的 `MINIMAX_API_KEY` |
| OpenCode | OpenCode Go 的五小时、每周和每月额度 | 当前模型连接、OpenCode 2 的活动账号、旧版 `auth.json` 或已配置的 API 密钥 |
| Pi | 所选服务的 Claude 订阅、OpenCode Go 或 MiniMax Token Plan 额度 | 当前模型连接及对应的 Pi 凭据 |

使用本机 Roami Gateway 预设的 Agent 显示同一份共享日限额，并从卡片进入网关用量页调整限额。厂商套餐变更在对应服务商完成。无实时额度接口的连接显示可用性状态。MiniMax Code 的原生登录和 Token Plan API 密钥是独立入口，查询套餐需要后者。

已通过隔离实例的目录 API 读取 Antigravity 和 Codex 的实时回包，并通过网关设置及额度 API 验证日限额和账期。Claude、MiniMax 和 OpenCode Go 使用实现契约的测试回包验收，覆盖零余额、过期窗口、缺字段和响应错误。OpenCode 2 使用隔离凭据迁移验证了活动账号导出格式。

参考 [Antigravity CLI](https://antigravity.google/docs/cli/commands/usage/)、[Codex App Server](https://learn.chatgpt.com/docs/app-server)、[MiniMax Token Plan](https://platform.minimax.io/subscribe/token-plan)、[OpenCode Go](https://opencode.ai/docs/console/go/#usage) 和 [OpenCode CLI 凭据](https://opencode.ai/docs/cli/providers/)。
