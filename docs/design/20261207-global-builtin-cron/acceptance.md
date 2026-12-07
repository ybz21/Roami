# 验收记录

## 调度与兼容

- 隔离实例预置旧 `kv.json`。启动迁移保存任务和历史，旧文件逐字节保持一致。重启沿用同一迁移标记。
- 隔离插件运行目录故意不可用。常驻调度器仍在启动及后续分钟触发 Exec 任务并写入运行账本。
- CLI 实测 status、ls、add、preview、run、runs、disable、enable、rm 和限定范围的 tick。旧插件 list、add、disable 和 tick 读写同一数据库。
- 本地 Agent 测试替身经过原生会话启动，退出码 7 回填到运行记录。产物路径、大小、文件末段和收件箱通知可核对。
- 并发与时区测试覆盖多进程认领、停机合并、手动运行保留排期、启用时快进、夏令时跳跃及回拨和闰日。

## 桌面和手机

- 桌面 Firefox 在 1280、1920、2560、3440 CSS px 下完成新建、预览、启停、立即运行、展开记录和编辑。每档内容区可用高度 706 CSS px，页面及任务列表均无横向溢出。运行记录可打开关联 Agent 会话，切回定时任务后四档布局继续可用。
- Redmi Note 8 的 Android Chrome 以 392 CSS px 和 coarse 指针运行。通过 USB 反向转发访问隔离 HTTPS，验证工具页入口、次级页返回、编辑输入、时区预览、启停、立即运行、运行详情和删除确认。触摸滚动使列表内部位置移动约 430 CSS px，页面本身无横向溢出。
- 桌面和 Android 均检查英文深色与简体中文浅色。
- 截图与执行日志保存在 `/tmp/roami-global-cron-qa/`。桌面文件为 `list-<宽度>.png`、`history-<宽度>.png`，另有 `editor-1280.png`。Android 文件为 `list-android.png`、`editor-android.png` 和 `history-android.png`。

## 自动化检查

- Go 用例覆盖 Step 16、旧数据迁移、多进程认领、REST 鉴权和增删改查、原生命令、插件兼容及原生会话退出订阅。定时任务相关包通过 Go race 检查。
- 前端回归覆盖原生接口、移动端草稿与预览、历史会话导航、删除、旧插件入口及收件箱通知。
- 三组 Python 兼容用例共 65 项通过，覆盖 systemd 巡检、共享巡检及 OKR 目标排期。
- 前端全量 Vitest 通过 293 个文件、2242 个用例。前端门禁覆盖 TypeScript、双语、触控悬停检查和生产构建。仓库门禁按变更范围运行。
- 隔离实例通过 `--stop` 清理。停止后 CLI 观测到 `running=false` 和 `heartbeatAt=0`。
