# MiniMax Code 自定义模型与网关绑定

MiniMax Code 在「能力 → 智能体 → 模型」复用模型网关与高级预设。覆盖保存、编辑、获取模型、应用、恢复、原厂模式和删除。「启动命令」接受 `mcode` 或可执行文件的绝对路径，可附加 `--model`。

Roami 在 MiniMax Code 的全局配置目录（`$MINIMAX_DATA_DIR/config.yaml`，未设置时默认为 `~/.minimax/config.yaml`）写入 `defaultModel` 和对应的 `custom_provider` 项，与 Claude、Codex、OpenCode、Pi 保持一致。预设、网关目录刷新和密钥轮换共用现有的修订检查和原子写入。恢复原始模型和切回原厂模式只调整 `defaultModel`，保留日志、记忆、数据贡献设置和已配置的提供方。

## 验收记录

- 在临时 `MINIMAX_DATA_DIR` 中使用已安装的 mcode 0.8.7 执行 `mcode exec --input -`。配置由 Roami 的预设存储生成。模拟上游收到带斜杠的模型 ID 和正确凭据，三个协议分别用字面密钥和环境变量取得流式结果。
- 真实 CLI 通过隔离的 Roami Gateway 使用 `roami-default` 和已发布模型。Chat Completions 流中的 `get_goal` 调用和工具结果完成往返，账本分别归属到轮换前后的密钥版本。
- 清除 `defaultModel` 后，隔离实例回到 MiniMax 登录提示。Go 回归测试覆盖 YAML 校验、预设恢复、文件权限、目录同步和本机来源导入；前端回归测试覆盖入口、命令保存和目录同步状态。
