# 终端日志保留

标准节点从 `config.yaml` 的 `storage` 段读取策略。

```yaml
storage:
  terminal_log_retention_days: 3
  terminal_log_max_file_mib: 10
```

- `terminal_log_retention_days` 按 24 小时计。服务启动时扫描一次，之后每小时扫描。设为 `0` 暂停过期清理，修改后重启服务生效。
- `terminal_log_max_file_mib` 在打开日志 writer 时生效。同一原生会话的多个 pane 共用一份日志。满额时轮转，保留当前段 `.log` 和最近一段 `.log.1`，新写入的段均受单文件限制。已存在的超限日志会留到过期清理，若新 writer 重新打开同一文件，则在首次轮转时保留旧段的最近部分。升级前已接上的 tmux 管道和原生宿主继续使用原有写入规则。CLI 的历史 capture 和 HTTP `GET /api/sessions/:name/logs` 跨两段读取最新行，单次最多返回 16 MiB 原始日志内容。
- 过期清理检查数据目录下按会话 ID 命名的普通 `.log` 及 `.log.1` 文件。台账须有明确的结束状态及身份，文件的修改时间须落在该次会话生命周期内，并且结束时间和修改时间均达到保留期。正在使用的文件在后续扫描重试。无法核实旧 writer 时保留文件。

## 与休眠台账的契约

清理使用 `sessionstore.TerminalLogLifetime` 直接读取完整台账。所有 `host-restart` 记录都受保护，包括来自更早 epoch、缺少 epoch、未进入显示窗口或存在恢复关联的记录。台账缺行、终态不明或文件无法与该次会话对应时也保留。调整休眠列表、恢复窗口或台账留存时继续通过台账提供确定终态。参见 [#1167](https://github.com/ybz21/Roami/issues/1167)。
