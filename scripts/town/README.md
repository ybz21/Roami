# Roami City 资产与目录管线（`scripts/town/`）

本目录仅包含 Roami City Phase 1 的离线资产同步、目录校验与标准目录生成脚本，完全独立于宿主核心代码，使用 Node.js 22+ 原生模块，无第三方 npm 依赖。

## 文件说明

| 文件 | 用途 |
| --- | --- |
| `upstream.json` | 锁定上游仓库精确 commit SHA、CC0 1.0 许可证及排除边界 |
| `sync-assets.mjs` | 将上游 207 款基础 GLB（约 11.3 MB）安全同步到本地目录并做完整性校验 |
| `gen-catalog.mjs` | 校验 18 大类 207 款目录完整性（支持离线 `--check` 与上游交叉核对）并生成标准 `town-catalog.json` |
| `catalog.test.mjs` | 离线 Node 单元测试（模型完整性、Lv.1–Lv.20 无空档、价格/占地合法性、路径防穿越等） |
| `NOTICE` | 第三方 CC0 1.0 资产归属与合规边界声明 |

## 常用命令

```bash
# 1. CI 离线校验目录（无需联网）
node scripts/town/gen-catalog.mjs --check

# 2. 结合本地缓存的上游 models/catalogo.json 交叉校验并输出标准 town-catalog.json
node scripts/town/gen-catalog.mjs \
  --upstream-catalog /path/to/catalogo.json \
  --out /tmp/town-catalog.json

# 3. 同步全部 207 个 base GLB 到默认数据目录 (<dataDir>/town/assets/models/)
node scripts/town/sync-assets.mjs

# 4. 指定输出目录（支持断点续传，自动跳过已存在且 GLB 头校验通过的文件）
node scripts/town/sync-assets.mjs --out /path/to/models

# 5. 仅校验本地目录是否齐备全部 207 个非空 GLB
node scripts/town/sync-assets.mjs --out /path/to/models --verify-only

# 6. 运行离线单元测试
node --test scripts/town/catalog.test.mjs
```

## CC0 1.0 署名与合规红线

- **主模型包**：[`kayquer/kit-cidade-lowpoly`](https://github.com/kayquer/kit-cidade-lowpoly)（作者：Kayque Rotondo `@kayquer`），采用 **CC0 1.0 Universal**，精确锁定提交见 `upstream.json`（`7936e2e069c0dee5804eff67b023a3f982af415d`）。
- **SVG 图标来源**：[`kayquer/guardiao_da_agua_js`](https://github.com/kayquer/guardiao_da_agua_js) 仅允许复用 `assets/icons/svg/` 等 CC0 1.0 内容（精确锁定提交 `724df0bbdc56d85715827564e5b03a107845ef08`）。
- **合规红线（严禁触碰）**：**严禁引入、同步、拷贝或分发 `guardiao_da_agua_js/Sounds/SFX/`**（该目录为 ElevenLabs 版权音效，保留所有权利，不属于 CC0）。
