# 原生终端可靠性回归

```bash
bash tests/reliability_e2e.sh         # 全跑
bash tests/reliability_e2e.sh guard   # Linux 内存控制和进程统计
bash tests/reliability_e2e.sh revive  # 休眠会话与台账
bash tests/reliability_e2e.sh ui      # 终端和会话组件回归
```

| 入口 | 验证 |
| --- | --- |
| `guard` | 在不同实例中验证实际窗格的内存控制、创建和关闭时的进程清理、每次调用独立的内存上限，以及后台窗口参与进程树和资源统计。内存控制回归需要 Linux 的委派内存控制器。 |
| `revive` | 验证原生休眠会话关闭、历史台账恢复、重复恢复复用、工作区保护，以及台账清理的互斥和备份。台账脚本使用 `sqlite3`。 |
| `ui` | 在 Vitest 中验证原生终端列表、内存控制和进程面板。真机交互按[网页验收清单](../docs/development/web-ui-checklist.md)检查。 |

每个终端回归经 `scripts/dev/isolated-roami.sh` 启动并用同一入口的 `--stop` 清理。旧版验收背景见[内存护栏](../docs/design/reliability/memory-guard.html)和[会话恢复](../docs/design/reliability/session-restore.html)设计记录。
