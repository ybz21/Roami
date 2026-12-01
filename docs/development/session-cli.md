# 会话 CLI 开发

应用由根 Go module 构建，正式入口为 `roami session`。会话 CLI 和 Web 共用 `internal/application`、`internal/session`、`internal/tmuxruntime` 与 `internal/storage`，不再发布另一套会话业务引擎。

```bash
go build -o /tmp/roami ./cmd/roami
go build -o /tmp/roami-term ./cmd/roami-term
/tmp/roami session help
/tmp/roami session ls --json
go test ./...
```

`internal/cli` 保留参数解析和终端输出，`internal/application` 提供结构化会话用例；新增能力先实现共享业务接口，再接 CLI/HTTP 适配。普通会话、派生、互审及历史会话重开通过 `roami-term` 使用原生 PTY。原生宿主不可用时，新建命令会返回错误。

公共入口统一为 `roami session`。`ttmux` 可执行名与 `roami ttmux` 已退役；安装器把旧链接、旧 Bash 备份和旧辅助脚本移入配置备份根下的 `cli-entry-migration/`，不在 PATH 中保留第二套实现。会话 ID、数据库、旧路径读取和协议标识不随 CLI 改名而重写。

未知命令直接报错，不再转发原生 tmux。`roami session keys <会话> <按键...>` 仅接受具名方向键、回车、中断及单个字母数字，与 HTTP 按键接口复用校验。公共入口不提供全局关闭或加载原生配置命令；必要的窗格查询、按键注入由后端内部适配器调用。存量 tmux 终端与旧版 Agent 执行命令沿用 tmux 适配器。需要系统级隔离时，智能体须使用独立用户或容器并经受控服务访问；同一用户的任意 shell 不能仅靠 CLI 改名获得权限隔离。

## 隔离验证

```bash
scripts/dev/isolated-roami.sh /tmp/roami-check /tmp/roami session ls --json
scripts/dev/isolated-roami.sh /tmp/roami-check --stop
```

隔离启动器固定存储根与独立 tmux socket，覆盖继承的 `TMUX`、`TMUX_BIN` 和 `TTMUX_BIN`，记录 server PID 与实例标记。`--stop` 核对 socket、PID 和实例标记后停止记录中的 tmux server，并清理该目录登记且命令行匹配的原生终端宿主。完整 Web/Agent 验收实例使用 `scripts/dev/agent-acceptance/instance.py --stop` 核验并停止服务进程。

原生 tmux 在没有显式 socket 参数时优先使用继承的 `TMUX`，因此切换 `TMUX_TMPDIR` 后仍可能连到主 server。如果启动中途失败，仍用原测试目录执行 `--stop`。清理拒绝缺失或不匹配的记录时，先保留现场，再核对启动目录和实例记录。禁止在用户实际数据库上测试迁移。回归使用两个一次性 server，验证继承的 socket 仍可访问，以及清理只会停止记录匹配的实例。

2026-11-29 性能测试绕过隔离入口清理，误停主 tmux server。见[事故记录和复核方法](../design/20261021-会话CLI隔离/20261129-cleanup-incident.md)。

新任务 worktree 每次成功 fetch 后固定远端 OID；失败返回错误，既有任务分支不自动 reset/rebase。Go 回归在 `backend/worktree/remote-base_test.go`。

端到端验收：`ROAMI_BIN=/tmp/roami bash tests/test-session-cli.sh`，覆盖创建、派生、改名、输入提交、读取及明确目标关闭；拒绝全局停止和原生命令后，已有测试会话仍然可访问。旧入口迁移的回归为 `scripts/dev/selftest/retired-session-entries.sh`。

## 盘点和清理休眠会话台账

会话列表展示历次重启留下且仍有恢复目录的会话，包括缺少 epoch 的旧记录。项目归属与关闭
清理以台账记录的目录为准。对话记录里的目录只用于找到可以重开的会话。
已恢复的源记录保留历史，按旧 ID 再次打开时会复用仍在运行的后续会话。

```bash
roami db prune dormant --before 2026-10-01
roami db prune dormant --before 2026-10-01 --apply TOKEN_FROM_PREVIEW
```

预览按 tmux epoch、boot ID 和终端引擎汇总，并列出候选 ID、退出时间和目录。截止日期按
UTC 计算，当天的记录继续保留。只有本地 tmux 的 `dead/host-restart` 行、明确缺失且父目录
可访问的工作目录、以及早于截止日期的有效退出时间才进入候选。运行中、有关联对话或会话关系、
受管、插件持有或其他宿主的记录，以及探测失败或状态不明的记录继续保留。已有执行回执
记录的会话也继续保留，包含尚未取得 Agent 对话 ID 的会话。使用默认本地数据布局的实例
可在首次执行前预览，包括已保存模型配置的实例。执行目录离线、无法核实或回执读取失败时
清理停止。若目录可能由外部卷恢复，
请等待卷恢复再预览。

执行前会检查预览确认码并备份主数据库。回执发布与清理共用宿主锁，回执、目录和 tmux
探测在 SQLite 写事务前完成。删除事务复查台账范围，并核对候选行仍与备份一致。若恢复正在进行或仍有候选但
预览已变化，重新预览后再执行。成功输出删除数量和备份路径。清理范围是列出的台账行，
日志、对话文件和目录继续保留。

隔离回归可用 `ROAMI_BIN=/tmp/roami bash internal/cli/db/testdata/dormant-ledger.sh` 运行。
