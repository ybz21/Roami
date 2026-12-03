# 前端设计原型

这里的 React 入口用于独立的 HTML 设计原型，复用 `src/` 中的部分组件、主题与国际化。生产 SPA 从 [frontend/index.html](../index.html) 进入 `src/main.tsx`，原型入口、样式和演示数据不加入生产依赖图或 `dist/`。前端类型检查仍覆盖本目录，RSI 的历史数据也由 [Vitest 用例](../src/components/agent/rsi/rsi-prototype-history.test.ts)验证。

| 原型 | 入口 | Vite 构建脚本 | 归档设计 | 独立原型产物 |
| --- | --- | --- | --- | --- |
| 能力中心 | [capabilities.tsx](./capabilities.tsx) | [build-capability-design.mjs](../scripts/build-capability-design.mjs) | [能力中心设计](../../docs/design/20261021-能力中心/records/2026-10-21/capabilities-hub-design.html) | `capabilities-prototype.html` |
| 记忆浏览 | [memory-browser.tsx](./memory-browser.tsx) | [build-memory-design.mjs](../scripts/build-memory-design.mjs) | [记忆浏览设计](../../docs/design/20261019-记忆管理展示/records/2026-10-22/memory-browsing-design.html) | `memory-browsing-prototype.html` |
| RSI | [rsi.tsx](./rsi.tsx) | [build-rsi-design.mjs](../scripts/build-rsi-design.mjs) | [RSI 设计](../../docs/design/20261022-roami-agent-rsi/records/2026-10-27/rsi-simple-design-20261027.html) · [已归档的可运行原型](../../docs/design/20261022-roami-agent-rsi/prototypes/roami-rsi-prototype.html) | `roami-rsi-prototype.html` |

## 按需构建

在仓库根目录运行以下命令。前端依赖需已安装，可用 `npm ci --prefix frontend` 安装。保留对应的 `build_design` 调用即可只构建一个原型。

旧构建脚本从根 `AGENTS.md` 取设计章节。章节现已归档，直接调用时能力中心和记忆浏览的设计页缺少正文，RSI 写出独立原型后会报 `RSI design section missing`。下面的命令在临时目录中用已归档的设计提供原脚本所需的输入。

```bash
repo=$(git rev-parse --show-toplevel)
preview=$(mktemp -d)
mkdir -p "$preview/frontend/scripts"
ln -s "$repo/docs" "$repo/agent-runtime" "$preview/"
ln -s "$repo/frontend/src" "$repo/frontend/prototypes" "$repo/frontend/node_modules" "$preview/frontend/"
cp "$repo"/frontend/scripts/build-*-design.mjs "$preview/frontend/scripts/"

build_design() {
  local prototype=$1
  local archive=$2
  mkdir -p "$preview/$prototype"
  cp "$repo/docs/design/$archive" "$preview/AGENTS.md"
  node "$preview/frontend/scripts/build-$prototype-design.mjs" "$preview/$prototype/design.html"
}

build_design capability '20261021-能力中心/records/2026-10-21/capabilities-hub-design.html'
build_design memory '20261019-记忆管理展示/records/2026-10-22/memory-browsing-design.html'
build_design rsi '20261022-roami-agent-rsi/records/2026-10-27/rsi-simple-design-20261027.html'
```

在浏览器打开 `$preview/<原型>/design.html` 查看设计和嵌入演示，或直接打开同目录的独立原型。脚本把 JavaScript 和 CSS 嵌入 HTML，可直接预览，无需启动 Roami 服务。
