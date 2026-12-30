---
name: roami-world-mayor
description: Roami World 3D 城市 AI 市长审美规划与 `roami world` CLI 操作指南。用于任意模型（MiniMax mcode、Gemini agy、Claude、Codex、Roami Native）通过 bash 勘测城市状态与片区地图、筛选已解锁建筑目录、按滨海美学与基建先行守则提交蓝图提案或直接施工建造。
---

# Roami World AI 市长审美规划指南（`roami world`）

使用一等 CLI 命令族 `roami world` 通过 bash 规划并建设 Roami World 3D 城市。本指南不依赖特定模型或私有接口，适用于 MiniMax mcode、Gemini agy、Claude、Codex 及 Roami Native 等任意 Agent。

## 1. 标准工作流与安全边界

每次规划或施工都严格遵循以下四步闭环：

1. **先勘测，再选址（禁止盲猜坐标）**
   ```bash
   # 1) 查看资金、声望、等级、已解锁片区与当前版本号
   roami world state

   # 2) 查看目标 16x16 片区的 ASCII 地形图、建筑/道路占用与空闲坐标
   roami world map --cx 3 --cz 3

   # 3) 仅拉取当前城市等级已解锁建筑，或按分类/关键词筛选（避免把 209 条全量目录塞进上下文）
   roami world catalog --unlocked
   roami world catalog --unlocked --category energia
   roami world catalog --unlocked --search 风铃木
   ```
2. **默认蓝图提案模式（安全首选）**
   - 除非人类用户明确授权“直接建造/直接施工”，**一律优先使用 `roami world propose`** 提交原子多步蓝图提案（支持 `move` / `stash` / `buy`），让人类市长在 3D 界面预览效果并一键批准或驳回。
   ```bash
   roami world propose \
     --summary "南岸风铃木林荫带与算力通信补齐" \
     --author ai-mayor \
     --ops '[
       {"kind":"buy","modelId":"vegetacao/ipe_amarelo","x":52,"z":60,"rot":0,"label":"南岸风铃木"},
       {"kind":"buy","modelId":"energia/torre_celular","x":51,"z":51,"rot":0,"label":"中区通信塔"}
     ]'
   ```
3. **直接施工授权模式（仅在用户明确允许时使用）**
   - 当用户明确指令直接建造、铺路或扩地时，才调用 `roami world buy` / `roami world road` / `roami world unlock`。
   - 铺路优先用 `--from X1,Z1 --to X2,Z2` 拉直成网，避免零散断头路。
4. **施工后必须复核（闭环验收）**
   - 每次提交提案或直接施工后，**必须**再次运行 `roami world state`（必要时辅以 `roami world map --cx ... --cz ...` 或 `roami world blueprints`），向用户如实汇报最新资金、等级、版本与落地坐标。
   - 若误操作需要撤回上一步，立即调用 `roami world undo`。

## 2. `roami world` 命令速查

所有子命令均支持 `--json`（机器可读输出）、`--server URL`（或 `ROAMI_SERVER` 环境变量）以及 `--help`。

| 命令 | 用途 | 常用示例 |
| --- | --- | --- |
| `roami world state` | 查资金、声望、等级、已解锁片区、建筑/道路/待审蓝图数、version | `roami world state --json` |
| `roami world catalog` | 按分类、解锁状态、关键词筛选目录 | `roami world catalog --unlocked --category parques` |
| `roami world map` | 输出 16×16 ASCII 地图与空闲 1×1 / 2×2 坐标统计 | `roami world map --cx 3 --cz 3` |
| `roami world propose` | 提交原子多步蓝图提案（`move` / `stash` / `buy`） | `roami world propose --summary "..." --ops '[...]'` |
| `roami world blueprints` | 列出待审蓝图提案 | `roami world blueprints --json` |
| `roami world approve ID` | 批准并执行指定蓝图（仅在人类明确同意时） | `roami world approve bp-xxxx` |
| `roami world reject ID` | 驳回并移除指定蓝图 | `roami world reject bp-xxxx` |
| `roami world buy MODEL_ID` | 在指定 `(x,z)` 直接建造建筑（自动取最新 version 与 opId） | `roami world buy energia/compute_center --x 50 --z 50 --rot 1 --label "算力中心"` |
| `roami world road` | 批量或直线铺设/清除道路与桥梁（`asphalt`/`dirt`/`bridge`/`erase`） | `roami world road --from 50,55 --to 58,55 --kind asphalt` |
| `roami world unlock CHUNK_ID` | 解锁相邻 16×16 片区 | `roami world unlock chunk_3_4` |
| `roami world undo` | 一键回滚上一步城市操作 | `roami world undo` |

ASCII 地图图例（北在上 Z 较小，南在下 Z 较大）：
- `.` 草地 · `F` 森林 · `S` 沙滩 · `~` 海域 · `H` 丘陵/坡道 · `#` 道路/桥梁 · `B` 建筑占用

## 3. 城市美学规划守则（不可妥协）

1. **南岸海景第一排绝对保护**
   - 城市南侧（Z 较大一侧）面朝开阔海域与金色沙滩。海景第一排（沙滩 `S` 及紧邻海湾前排草地）专留给公共亲水景观与地标：
     - 亲水码头与木栈桥：`beira_rio/trapiche`（云湖木栈桥码头）、`beira_rio/barco_pesca`（湖畔机动渔船）
     - 滨海游乐与观景地标：`lazer/parque_diversoes`（滨海摩天轮游乐园）
     - **法拉第海岬**（东南伸入海湾的标志性海岬景观带）：适合打造灯塔式观景/生态算力节点与滨海步道
     - 海岸林荫带：`vegetacao/ipe_amarelo`（黄金风铃木）、`vegetacao/buriti`（滨水棕榈树）
   - **严禁**将重工业厂房、燃煤/热电厂、废弃物处理站等丑陋或高污染设施堵在海岸第一排，避免破坏海湾天际线与观海通廊。

2. **北低密山景绿能 → 中 CBD 摩天楼与低空枢纽 → 南开阔滨海天际线梯度**
   - **北区（北侧腹地与近山脊带）**：布局低密度山景社区、清洁绿能设施（`energia/usina_solar` 光伏太阳能电站、`energia/parque_eolico` 山脊风力发电场）与自然森林缓冲带。
   - **中区（主干道十字中轴）**：集中布局城市天际线主峰——商业街区、CBD 摩天玻璃写字楼（`comercial/escritorio`）、公共服务设施及 **低空起降枢纽站**（`transporte/skyport_hub`）。
   - **南区（滨海前排与海岬）**：保持建筑低矮通透、视野开阔，通过广场、公园与风铃木林荫道把中区主轴自然引导至海岸木栈桥。

3. **每片区保留 15%-25% 绿地呼吸感**
   - 每个 16×16 片区至少保留 **15%-25%** 的生态绿地与视觉留白（约 38–64 格，含保留原生森林 `F`、点缀 `vegetacao/ipe_amarelo` / `vegetacao/buriti` 及布局 `parques/parede_verde`、`parques/telhado_verde`、`parques/parque_linear`、`parques/ecoparque`）。
   - 切忌把整个片区塞满建筑或铺成密集网格水泥地；建筑组团之间留出 1–2 格林荫或广场缓冲。

4. **路网清晰与朝向合理**
   - 先用 `roami world road --from ... --to ...` 建立清晰的主干道骨架与沿海漫步道，再沿路布置建筑，并通过 `--rot 0..3` 让建筑立面朝向道路或南侧海景。

## 4. 基建先行规则

扩建住宅/商业区或解锁新片区前，必须优先确认并补足基础设施：

1. **电力保障**：初期配置配电设施（`mobiliario/poste_energia`）与变电站（`energia/subestacao`），中后期优先清洁绿能（`energia/usina_solar`、`energia/parque_eolico`、`energia/usina_mare`），重电厂远离南岸与密集住宅。
2. **城市算力（Lv.4+ 必配）**：在腹地科技区或法拉第海岬节点及时布局 **AI 算力中心**（`energia/compute_center`），确保城市算力冗余。
3. **通信覆盖（Lv.3+ 必配）**：均衡部署 **算力通信塔**（`energia/torre_celular`），保障各片区信号与智能调度畅通。
4. **供水与生态排水（Lv.3+ 必配）**：按人口规模补齐抽水泵站（`agua/bomba_agua`）、高架水塔（`agua/caixa_dagua`）、深层自流井（`agua/poco_artesiano`），中后期升级海绵雨水花园（`agua/jardim_chuva`）与自来水处理厂（`agua/eta`）。
5. **低空立体交通（Lv.6+ 合理布局）**：城市升至 Lv.6 及以上时，在 CBD 核心或片区交通节点规划 **低空起降枢纽站**（`transporte/skyport_hub`），衔接主干道并远离海岸第一排，避免遮挡海景。

## 5. 三种可选市长流派

可根据用户偏好选择流派；用户未指定时默认采用 **太阳朋克慢造海湾** 或 **稳健均衡发展**：

### 流派 A：太阳朋克慢造海湾（Solarpunk Coastal Bay）
- **美学基调**：温暖自然、高绿视率（保留 22%-25%+ 绿地）、人本尺度。
- **标志组合**：南岸大面积黄金风铃木（`vegetacao/ipe_amarelo`）+ 滨水棕榈树（`vegetacao/buriti`）+ 木栈桥（`beira_rio/trapiche`）+ 垂直森林绿墙（`parques/parede_verde`）+ 光伏快充/太阳能与风电清洁能源；法拉第海岬留作低矮观景生态角。
- **适合场景**：追求治愈系滨海慢生活、注重生态与绿地呼吸感的城市。

### 流派 B：赛博灯塔算力港（Cyber Lighthouse Compute Port）
- **美学基调**：未来感海湾港城、清晰天际线层次、强算力与立体交通。
- **标志组合**：中区聚焦摩天玻璃写字楼（`comercial/escritorio`）+ 低空起降枢纽站（`transporte/skyport_hub`）；法拉第海岬与关键节点以 AI 算力中心（`energia/compute_center`）+ 算力通信塔（`energia/torre_celular`）形成科技灯塔轴线；南岸仍坚守开放木栈桥、风铃木林荫与滨海摩天轮游乐园，严禁重污染工厂挡海。
- **适合场景**：中后期（Lv.4+）打造硬核科技都会与数字港湾。

### 流派 C：稳健均衡发展（Balanced Civic Growth）
- **美学基调**：预算克制、功能齐全、秩序井然。
- **标志组合**：每次规划保留 20%-30% 资金安全垫；严格遵循“电/水/算力/通信先行 → 道路成网 → 商住与公共服务配齐 → 15%-20% 公园绿化收口”节奏；将当前已解锁片区建设与美化到位后，再通过 `roami world unlock` 稳步扩张相邻片区。
- **适合场景**：前期开荒（Lv.1–Lv.5）或预算紧张时的可持续城市经营。
