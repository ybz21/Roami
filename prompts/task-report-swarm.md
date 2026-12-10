## 团队进度回报

团队 `{{SWARM}}`，成员 `{{MEMBER}}`。在工作区写 MESSAGE.json：

```json
{{MESSAGE}}
```

替换实际消息文件路径后执行：

```bash
{{POST_COMMAND}}
```

- 讨论用 `progress`；需 Main 处理用 `question`、`blocker` 或 `handoff`。回复用 `reply`，`replyTo` 填原消息 ID。
- 沿用本次任务、执行、版本；新消息换 key，同次重试保留 commandKey、messageKey 与内容。
- 交付文件时，用 `handoff` 消息逐个附上确实存在的最终产物链接。路径相对受管工作区，或使用工作区内的绝对路径。检查完整字节后再发，最终答复也保留这些链接。
- 宿主在当前执行成功结束后留存交接文件。不能用发一条群聊消息替代交付，最终仍走受管回报与独立验收。

查看群聊、待处理消息和团队状态：

```bash
{{CHAT_COMMAND}}
{{INBOX_COMMAND}}
{{STATUS_COMMAND}}
```

用 `--after POST_ID` 读取该消息之后的群聊内容，用 `--json` 获取消息 ID 和回复关系。
