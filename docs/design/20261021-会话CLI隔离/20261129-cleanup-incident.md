# 2026-11-29 tmux 会话中断复核

关联 [#1163](https://github.com/ybz21/Roami/issues/1163)。以下时间均为 UTC+8。

## 证据

| 时间 | 记录 |
| --- | --- |
| 21:11:26 | systemd 记录旧 tmux server PID `2944393` 启动 pane scope。 |
| 21:15:18 | 会话台账最后一次看到旧 server 的 26 条会话。性能测试的工具记录同时发起清理，先向两个测试 PID 发 TERM，等待 2 秒，然后仅设置 `TMUX_TMPDIR` 调用原生 tmux 全局停止。工具在 21:15:21 返回退出码 137，未记录实际连接的 socket。 |
| 21:15:21–26 | 同一用户 systemd 在 6 秒内记录 26 个 tmux pane scope 结束，其中 20 个在 21:15:21。 |
| 21:15:33 | 新 tmux server PID `2901658` 创建 pane scope。 |
| 21:55:11 | Roami Web 服务重启。systemd 当时记录已有 `roami-term` PID `135910` 和新 tmux server PID `2901658` 仍在运行。 |

证据指向性能测试的清理命令误停了主 tmux server。发起该工具调用的会话在台账中也属于 epoch `2944393`，同时失去连接。tmux 在没有显式 socket 参数时优先采用继承的 `TMUX`，即使调用时指定了另一个 `TMUX_TMPDIR`。工具记录缺少命令执行时的环境和 socket，无法逐条还原两次调用。参见 [tmux 3.4 的 socket 选择代码](https://github.com/tmux/tmux/blob/3.4/tmux.c#L467-L489)。

宿主在同一 boot 中运行，Roami Web 在 20:20:03 到 21:55:11 间没有重启，事故后仍看到事故前启动的 `roami-term`。21:00–21:30 的内核和 `systemd-oomd` 日志未记录 OOM 击杀。sysstat 在 21:10:09 记录 swap 使用率 99.82%，可用内存约 12.6 GiB。这是间隔采样，无法确定事故瞬间的内存压力。系统级 `roami-zram.service` 管理已启用的 `/dev/zram0`，用户级没有同名服务。

台账中这 26 行属于同一个 tmux epoch，`oom_kills` 都为 0，`died_reason` 都为 `host-restart`。这个历史字段也用于 tmux server 消失或换代，供休眠恢复使用。scope 消失后也无法再读取它的 `memory.events`，所以台账的 0 不能单独排除 OOM。现有 `memguard` 管理单个 pane scope 的限额，`memthrottle` 对会话施加软限，`mempause` 暂停会话，无法拦截同用户 shell 直连 tmux socket 发出的全局停止请求。

## 隔离回归

复用 [隔离启动器](../../development/session-cli.md#隔离验证) 启停两个一次性 server。仅覆盖 `TMUX_TMPDIR`，用只读查询证明原生客户端仍访问继承的哨兵 socket。然后通过 `isolated-roami.sh <测试目录> --stop` 验证缺失或篡改的记录被拒绝，正确的记录只停止测试 server，重复清理后哨兵仍存活。真实服务仅用于读取日志和台账。

```bash
go test ./cmd/roami -run '^TestIsolatedCleanupKeepsOtherServerAlive$' -count=1 -v
```
