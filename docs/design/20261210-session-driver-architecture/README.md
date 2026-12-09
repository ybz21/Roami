# 三层会话驱动架构与单向边界门禁

<!-- design-summary: #1366 Phase 4 三层目录显性化（driver/{term,api} 分叉、session/recovery、terminal 底座、6 类独立 CLI agents）、catalog 暴露 driverMode 与单向静态边界门禁 -->

该专题记录 Issue #1366 Phase 4 的最终三层目录结构落地、唯一驱动分叉（`term` / `api`）、机械化架构边界门禁以及遗留死代码清理。

## 目录形态（唯一真实源）

```text
internal/
├── session/                 # Layer 1: roami-session / roami 统一会话控制与契约层
│   ├── recovery/            # 统一恢复、关闭封口、host/dir proof、分级状态收敛原语
│   └── driver/              # 唯一分叉点：统一 SessionDriver 契约与 Registry
│       ├── contract.go      # Mode ("term" | "api") / Capabilities / DriverDescriptor / Registry
│       ├── term/            # Driver A: roami-term 常驻 TUI 驱动（接入 6 类 CLI 适配器）
│       └── api/             # Driver B: 内置 roami (native) 模型 API 循环驱动（零 PTY 耦合）
├── terminal/                # Layer 2 (term 底座): roami-term 宿主 / PTY / 进程 / transcript
└── agents/                  # Layer 3 (term 适配器): 6 类 CLI 智能体独立子包
    ├── antigravity/
    ├── claude/
    ├── codex/
    ├── mcode/
    ├── opencode/
    └── pi/
```

## 关键架构不变量与门禁

`scripts/dev/quality/arch-boundary-audit.py` 强制执行以下五条单向依赖边界，并由 `arch-boundary-audit-test.py` 覆盖正向与负向注入测试：

1. `internal/session/driver` 顶层契约包不得反向 `import` `internal/session/driver/term`、`internal/session/driver/api` 或 `internal/agents/...`。
2. `internal/session/driver/api` 不得 `import` `internal/terminal/...`、`internal/session/host`、`internal/session/ipc`、`internal/session/driver/term` 或 `internal/agents/...`，保障内置 `roami` (`native`) API 循环与终端/PTY 零耦合。
3. `internal/agents/<kind>` 任意具体智能体子包之间严格隔离互不 `import`，且不得反向 `import` `internal/server`、`internal/api/...` 或 `internal/session/driver/api`。
4. `internal/terminal/...` 不得 `import` `internal/agents/...` 或 `internal/session/driver/...`。
5. `internal/session/recovery` 不得 `import` `internal/server` 或 `internal/api/...`。

## 契约与清理

- `roami agent execution catalog --json` 为全部候选执行器暴露 `driverMode`（6 类 CLI 执行器为 `"term"`，内置 `native` 为 `"api"`），并输出统一的 `drivers` 驱动能力描述，保持所有既有字段 100% 向后兼容。
- `internal/agent/execution/structured` 收敛为纯非交互 one-shot 结构化执行路径，移除已下线的多轮 continuation `provider` 参数与回传死代码。
- 历史 `Structured: true` 记录保持只读解码兼容，禁止恢复或续写。
