# 持久目标外围框架北极星总验收

2026-12-07（CST），基线 `de21525f`，SQLite Schema v48。集成测试使用核心运行时、真实 SQLite、协调调度和 HTTP 门禁。目标、成员、交付物和外部动作均为独立团队夹具，应用插件为空。测试以边界夹具提供模型返回、原生会话观察和外部回执，并用推进时钟覆盖多日窗口。隔离全栈实测使用 Go 模型网关和该实例保存的模型路由，上游为本机确定性响应服务。

## S1–S6

| 场景 | 通过证据 |
| --- | --- |
| S1 按拍运转 | Preflight 通过后脉搏为原 Main 派工。关闭运行时并重开同一数据库后，恢复原窗口的同一个 job，三次并发唤醒仍只保留一笔。已入队的拍次在撤销委托或目标完成后跳过，后续窗口停止派工。 |
| S2 卡死与队列饥饿 | Main 卡死由看门狗判定 `TURN_NO_PROGRESS` 并中断。两名同目录成员排队，尝试数均为零，脉搏历史标为降级。预约到期前拒绝第二持有者，到期后换发围栏，旧围栏无法释放新预约。 |
| S3 会话恢复 | `unknown` 只查状态并熔断。会话证据变为 `missing` 后，Preflight 复用已确认的启动占位，成员代次只递增一次。两路并发请求 `POST /recovery/run` 共用同一恢复回执。 |
| S4 审批接力 | 待批工作项的后续指令保持排队，另一名成员真实进入调度、执行和验证。同 owner 的成员凭证与伪造宿主 header 均返回 403，拒止进入审计。宿主批准后经历 `prepared → submitted → settled`，重复批准沿用原结果，外部适配器只执行一次。驳回理由进入收件箱，无执行回执。 |
| S5 未知外部结果 | 外部适配器已提交时取消，原动作进入 `needs_human` 且未重放。恢复停在证据步骤，脉搏显示未决数 1。在同一动作绑定上补入已核验的回执后，对账转为 `confirmed_done`，恢复越过首步并保留真实剩余状态。 |
| S6 执行器自述与长期卫生 | 模型的成功自述出现在流事件中，审批、执行领取、对账和成员健康仍以宿主证据为准。连续失败、闲置均产生非破坏性的退休建议。退休成员可恢复。两次 compact 失败后保留可用检查点，热账本归档保护未决审批、`needs_human` 和在用检查点。 |

测试入口为 [test_persistent_goal_north_star.py](../../../agent-runtime/tests/test_persistent_goal_north_star.py)。S5 在测试数据库的宿主证据边界注入人工核验后的回执，使用原动作与租约绑定验证放行。运行时仍以有效回执为依据，人工处置记录本身只记审计。

## 隔离全栈与真机

| 入口 | 实测结果 |
| --- | --- |
| 隔离 HTTPS 实例 | 使用 `scripts/dev/isolated-roami.sh /tmp/roami-north-star/instance` 启动构建后的 Go 服务、原生 `roami-term` 和核心 Python 运行时，加载前端生产产物。使用 `roami session new` 和 `roami session capture` 核验该实例的原生终端。 |
| CLI 脉搏 | `roami swarm pulse` 文本和 `--json` 对齐。熔断团队同时显示待审批 1、已降级 2 和未决对账 1。用活跃、归档团队和恢复后的同队快照覆盖 `healthy`、`degraded`、`paused`、`stalled`、`waiting_approval`。 |
| CLI 恢复 | 首次 `roami swarm recover` 只返回 `evidence blocked SWARM_RECOVERY_EVIDENCE_PENDING`。隔离运行时停机后补入绑定回执，再启动并执行同一命令。真实 Go 网关返回 `route_admission ok`，恢复到 `complete ok`。熔断清除，团队因另一项待批保留 `waiting_approval`。 |
| 桌面 Chrome | 1280、1920、2560、3440 CSS px 均核对右栏开关、可用宽高、文档边界及真实点击。可访问区能读到未决阻断、审批、成员脉搏和退休卡。确认退休和恢复成员均经真实宿主接口落盘。归档筛选可达，17 秒内只读取一次归档脉搏。 |
| Redmi Note 8 | Android Chrome 通过 USB 反向转发连接隔离 HTTPS。392 CSS px、DPR 2.75、粗指针，检查了 44 px 返回键、底栏边界、详情滚动、标题栏返回与系统返回。触验审批卡与退休卡，提交必填驳回理由并在收件箱读回，底栏导航可达。归档看板同样在 17 秒内只读取一次脉搏。 |

## 联调加固

- 审批 SLA 已写入后，审批健康投影失败会记录日志。S4 让一个目标的授权来源失效，验证同一 Reconciler 事务中的 SLA 事件和另一团队的到期脉搏都提交。
- 脉搏主面板提供具名 `region`。归档团队读取最终快照后停止定时轮询及错误重试，历史详情继续可读。
- 架构审计识别 `\040`、`\011` 等八进制 SQL 分隔符。新增用例先复现旧规则漏报，再验证隐私引用与越权写入两条诊断。账本检查的测试例外限制在明确列出的隔离用例文件。
- 独立团队的审批工具已注册，协调白名单和作用域仍依赖项目集成。审批现在使用已绑定委托的作用域，独立团队按团队 ID 隔离审批和历史查询。S6 使用两个独立团队的相同业务键验证隔离。

## 验证命令与证据

```bash
(cd agent-runtime && uv run --frozen pytest -v tests/test_persistent_goal_north_star.py tests/test_persistent_goal_redlines.py tests/test_approval_gate.py tests/test_swarm_pulse_view.py tests/test_preflight_gate.py tests/test_context_rollover.py)
python3 scripts/dev/quality/arch-boundary-audit.py
python3 scripts/dev/quality/arch-boundary-audit-test.py
go test ./internal/cli/swarm/... ./internal/server/... ./internal/storage/...
(cd frontend && npm run typecheck && npm run i18n:check && npm run hover:check && npx vitest run && npm run build)
bash scripts/dev/quality/agent-wheel-check.sh
bash scripts/dev/quality/check.sh quick
scripts/dev/isolated-roami.sh /tmp/roami-north-star/instance --stop
```

定向 pytest 64 项通过，含 S1–S6。架构审计 18 项单测与定向 Go 测试通过。前端五项门禁通过，Vitest 共 2192 项。双 wheel 在独立虚拟环境初始化 v48，标准包 96 项通过，产品包 104 项通过。

`quick` 覆盖全量 Go 与 Python 运行时套件。Python 使用 8 个并行 worker，5197 项和 6 项子测试通过，48 项按套件条件跳过。

已验证隔离 Go 服务、Python 运行时、模型夹具和注册的终端宿主退出，关闭测试标签页并移除本次 ADB 转发。浏览器请求记录、CLI 原始回执、测试日志和三张截图保存在 `/tmp/roami-north-star/`。

- `validation-north-star.png` 为终端验收总览。
- `desktop-north-star.png` 为桌面 1920 CSS px 的阻断态看板。
- `android-north-star.png` 为 Redmi Note 8 的同队阻断态看板。
