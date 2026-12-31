# IM 消息与跨源连接器

## 跨源数据连接器（`roami connector`）

所有 `category="connector"` 插件（飞书、钉钉、邮箱、Slack、GitHub 等）遵循统一的 5 命令契约（`accounts / sync / query / digest / act`）与标准数据信封 `ConnectorItem`（含 `itemUid`、`source{pluginId,connectorKind,platform,accountId,accountName}`、`threadId`、`kind`、`direction`、`author`、`title`、`bodyText`、`createdAtMs`、`readState`、`unread`、`rawExt`）。

```bash
# 发现已注册与已启用的连接器插件及平台
roami connector ls --enabled --json

# 跨源汇总账号、触发增量同步、检索与生成今日摘要包
roami connector accounts --json
roami connector sync [--plugin ID] [--platform P] --json
roami connector query [--q 关键词] [--hours 24] [--unread] [--platform P] [--limit 50] --json
roami connector digest [--hours 24] [--unread] [--platform P] --json

# 写/发信动作透传目标插件的 act 处理器（完整保留策略门禁与 confirm_token；支持文字、图片、文件、语音）
roami connector act --plugin roam.im-bridge --account_id ACCOUNT_ID --chat_id CHAT_OR_OU_ID --chat_name NAME --text "..." --json
roami connector act --plugin roam.im-bridge --account_id ACCOUNT_ID --chat_id CHAT_OR_OU_ID --chat_name NAME --image /path/to/photo.png --json
roami connector act --plugin roam.im-bridge --account_id ACCOUNT_ID --chat_id CHAT_OR_OU_ID --chat_name NAME --file /path/to/report.pdf --text "请查收附件" --json
roami connector act --plugin roam.im-bridge --account_id ACCOUNT_ID --chat_id CHAT_OR_OU_ID --chat_name NAME --audio /path/to/voice.mp3 --json
```

- 跨源查询/汇总并发扇出到所有已启用连接器插件，单个源出错会写入 `partialErrors` 而不会阻断其他健康源；`readState="unknown"` 不得推断为未读。
- 发信或外部写操作受插件策略门禁与宿主来源鉴权保护，需要用户确认时原样呈交待确认状态，不绕过门禁。

## IM 收发消息标准操作流程（SOP）

面向飞书、钉钉、邮箱等个人 IM / 消息连接器（插件 ID：`roam.im-bridge`），按以下四步操作：

1. **查账号与同步**：先确认已绑定账号与平台，必要时拉取最近增量消息。
   ```bash
   roami connector accounts --json
   roami im-bridge sync --hours 24 --json
   ```
2. **读群聊与私聊消息**：按人名/群名搜目标，或列会话、读指定会话消息、做跨源检索与摘要。
   ```bash
   roami im-bridge contact-search --name 关键词 --json
   roami im-bridge chat-list --json
   roami im-bridge message-list --account_id ID --chat_id CHAT_ID --limit 50 --json
   roami connector query --hours 24 --json
   roami connector digest --hours 24 --json
   ```
3. **发消息与安全门禁**：
   - 发送前**必须**先执行 `roami im-bridge contact-search` 确认唯一的 `account_id` 与 `chat_id`（禁止凭记忆编造 ID）。
   - 若返回 `ambiguous=true`（存在多名同名联系人或跨平台/多账号重名），**必须先向用户列出候选目标并确认**，不得擅自择一发送。
   - 目标明确后再调用 `roami connector act --plugin roam.im-bridge --account_id ACCOUNT_ID --chat_id CHAT_OR_OU_ID --chat_name NAME --text "..." --json` 或 `roami im-bridge send-as-user --account_id ACCOUNT_ID --chat_id CHAT_OR_OU_ID --chat_name NAME --text "..." --json`。
   - **发送图片、文件、语音**：支持可选参数 `--image` / `--file` / `--audio`（接受本机绝对/相对路径、URL 或飞书 `img_xxx` / `file_xxx` key，与 `--text` 至少提供一项；可与 `--text` 同传，插件会先发媒体再发文字；非 `.opus`/`.ogg` 音频自动经本机 `ffmpeg` 转码为 `.opus` 后发送）。
     ```bash
     # 发图片（单发或附带说明文字）
     roami im-bridge send-as-user --account_id ACCOUNT_ID --chat_id CHAT_OR_OU_ID --chat_name NAME --image /abs/path/chart.png --json
     # 发文件（附带说明文字）
     roami im-bridge send-as-user --account_id ACCOUNT_ID --chat_id CHAT_OR_OU_ID --chat_name NAME --file /abs/path/spec.pdf --text "方案文档已更新" --json
     # 发语音（mp3/wav/m4a/webm 自动转码为 .opus）
     roami im-bridge send-as-user --account_id ACCOUNT_ID --chat_id CHAT_OR_OU_ID --chat_name NAME --audio /abs/path/note.wav --json
     ```
   - 若返回 `status=pending_confirmation`，**严禁重复发送、改参数重试或试图绕过门禁**，直接告知用户在「能力 -> 插件 -> IM 工作区」的待审批页中核对文字与待发附件后点击「确认发送」。
4. **动态规则与每日总结**：查看、草拟、沙箱预览并发布入站消息过滤/触发规则，以及配置每日总结计划。
   ```bash
   roami im-bridge rule-get --json
   roami im-bridge rule-draft --code "PYTHON_RULE_CODE" --summary "说明" --json
   roami im-bridge rule-preview --hours 24 --json
   roami im-bridge rule-publish --json
   roami im-bridge digest-config --enabled true --daily_at 18:00 --scope all --json
   ```
