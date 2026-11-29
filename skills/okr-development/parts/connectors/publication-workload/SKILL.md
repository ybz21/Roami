---
name: publication-workload
description: 按项目时区为已审核登记的公开稿件生成日发布量 Connector 候选。
---

# 项目日发布量

按账号配置一个 Connector。X、B 站和其他渠道分别绑定各自的计数指标。每个值只覆盖该项目已登记、经过 Main 独立核验的公开对象。曝光、评论等平台数据有各自的采集口径。

确认配置时使用 `service=publication-registry`、`window=day` 和项目 IANA 时区。`identity` 格式为 `<平台>:<确认账号ID>:project:<项目ID>`。`files` 声明 `SKILL.md`、`scripts/prepare_daily.py`。绑定一个 `field=published-count` 到带单位的 explicit/manual 指标。已有手动统计的项目可先用独立指标并排核验，再切换看板，历史来源继续可查。Main 通过当前修订确认 Connector 和返回的包摘要。

发布成员交接一方公开回执后，Main 核对本次公开事实、实际账号、平台对象 ID 和回执哈希。由原数据成员按 `collection-store` Skill 登记同一个业务键，回读包含该对象后生成候选。在本轮任务分配的日期目录中使用新文件名，保存一个 32 位小写十六进制批次键、导出时间和原始证据。

```bash
set -o noclobber
python3 "$PROJECT_ROOT/.roami/okr/skills/collection-store/scripts/collection_store.py" \
  --project "$PROJECT_ROOT" --project-id "$PROJECT_ID" list-publications \
  --platform "$PLATFORM" --account-id "$ACCOUNT_ID" \
  --published-on "$PROJECT_DATE" --timezone "$PROJECT_TIMEZONE" \
  > "$PROJECT_ROOT/$COVERAGE_PATH"
CAPTURED_AT=$(python3 -c 'from datetime import datetime, timezone; print(datetime.now(timezone.utc).isoformat())')
python3 "$CONNECTOR_DIR/scripts/prepare_daily.py" --project "$PROJECT_ROOT" \
  --workspace "$CONFIRMED_WORKSPACE" --connector "$CONNECTOR_ID" --batch-id "$BATCH_KEY" \
  --captured-at "$CAPTURED_AT" --coverage "$COVERAGE_PATH" \
  > "$PROJECT_ROOT/$BATCH_PATH"
```

`COVERAGE_PATH` 与 `BATCH_PATH` 相对于项目根。候选保留自然日窗口、原始覆盖清单及 SHA256。当天只统计到实际导出时间，跨天复核使用当天结束作为窗口上界。未登记任何对象时保留未知，等待真实回执补齐。

Main 独立读取本轮覆盖清单和实际公开证据，核对平台、账号、任务和唯一对象，再通过现有 `project_okr_update` 的 `record` 发布 Connector 批次。回读同一批次键、当前来源指标和真实看板。提交结果未知时按原键对账。把本 Skill 加入原项目的结果复盘流程，通过原定时唤醒与原成员执行回执确认日更。
