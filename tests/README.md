# 测试目录约定

| 测试范围 | 放置位置 |
| --- | --- |
| Go 模块单测 | 与受测 Go 包同目录，命名为 `*_test.go` |
| Python Agent runtime 单测 | [agent-runtime/tests/](../agent-runtime/tests/) |
| 前端模块单测 | 与受测前端模块同目录，命名为 `*.test.ts` 或 `*.test.tsx` |
| 跨模块系统级 E2E | 根目录 `tests/`，例如[会话 CLI](test-session-cli.sh)、[实例可靠性](reliability_e2e.sh)和 [Agent](verify_agent_e2e.sh) |
| 质量门禁与安装脚本自测 | [scripts/dev/selftest/](../scripts/dev/selftest/)，由 [check.sh](../scripts/dev/quality/check.sh) 或对应的发布工作流调用 |

需要启动 Roami 实例的测试使用 [isolated-roami.sh](../scripts/dev/isolated-roami.sh) 隔离运行，并用同一入口的 `--stop` 清理测试实例。
