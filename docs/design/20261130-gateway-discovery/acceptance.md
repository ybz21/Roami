# 网关目录验收

| 场景 | 回归入口 | 核对结果 |
| --- | --- | --- |
| LAN 发现与推理 | `TestGatewayDiscoveryLANUsesOpenRouterContract` | 验证 OpenRouter 响应键、能力字段、美元单价字符串及动态价格占位。同一访问密钥使用返回 ID 与旧别名调用测试上游。未授权发现返回 401，外网关 ID 返回 400。 |
| 源与路由迁移 | `TestGatewayPublishesAndRoutesSourceQualifiedModelIDs` | 旧源键可调用，直连和聚合池拥有各自的 ID。重排重复路由保留原发布归属。 |
| 智能体选模 | `TestContextRouteRefreshLoadsNestedCandidateWindowsFromColdGateway`、`TestSelectedNativeModelUsesFreeRoutesWithoutChangingDefaults` | 精确刷新只查询所选池的有效成员。选用完整 ID 可提交单次任务，免费准入仍由 Go 网关判定。 |
| 现有客户端 | `TestNativeAgentDefaultsAndCompleteModelCatalogs` | Pi、OpenCode、Codex 继续发现模型并调用动态默认路由。 |
| 独立审阅路由 | `test_review_model_lookup_accepts_qualified_gateway_id` | Python 使用完整 ID 精确查找。上游声明零价仍无法通过已确认免费的检查。 |

隔离实例另启了实际 LAN 监听和 Unix 管理 socket。用 `curl` 读取身份及模型字段，再用发现的 ID 和两个历史 ID 调用推理。用任务分支构建的 `roami model list` 分别执行能力筛选和精确查找，两次都返回同一路由。

现网目录用于只读基线采样。以上验收使用隔离配置和测试上游。
