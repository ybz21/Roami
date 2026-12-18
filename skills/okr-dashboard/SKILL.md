---
name: okr-dashboard
description: Inspect, validate, and safely read/write OKR metrics and dashboard definitions via the `roami okr` CLI. Use whenever an agent reads dashboard state, adds or modifies metrics/widgets/HTML allowlists, records single or batch metric observations with provenance, or validates `.roami/okr/` integrity.
---

# OKR Dashboard Operations (`roami okr`)

Use the `roami okr` CLI (backed by Roami's revision-checked HTTP API) for every OKR metric and dashboard read/write.

## Hard Rules

1. **Never edit storage directly**: Do NOT run SQL against `project-okr.db`, and do NOT hand-edit `state/current.json`, `state/confirmed-revisions/*`, `data/observations.jsonl`, or `evidence/*`. All writes go through `roami okr` so revisions, digests, and exports stay atomic.
2. **Anti-fabrication rule**: Never record guessed, interpolated, estimated, or placeholder values as real observations. Missing or failed collection remains unknown (omit it) — record `0` ONLY when verified source evidence explicitly proves `0`.
3. **Always attach real provenance**: Save raw platform/API output under the project (for example `materials/YYYY-MM-DD/<channel>/<topic>/...`) and pass its project-relative path to `--evidence`. The host verifies the file and records its SHA-256 hash.
4. **Check before writing structure**: Before adding or modifying metrics/widgets, run `roami okr dashboard show` and `roami okr validate` so you match existing metric IDs, units, sources, and dashboard mode (`widgets` schema1 vs `html` schema2).

## Inspect Current Dashboard & Metrics

```bash
# Project O / KR / metrics summary (reads ROAMI_PROJECT_ID if --project is omitted)
roami okr show --project <PROJECT_ID>

# Full dashboard mode (widgets vs html), widget/allowlist layout, and metric point counts
roami okr dashboard show --project <PROJECT_ID> --json

# List all metric definitions, targets, and latest confirmed observations
roami okr metric list --project <PROJECT_ID>

# Read confirmed daily history for one metric or all metrics over the last N days
roami okr metric read --project <PROJECT_ID> --metric <METRIC_ID> --days 14 --json
```

## Record Metric Observations (Single & Batch)

Observations take effect immediately in the confirmed snapshot and frontend Data Dashboard without overwriting local `okr.json`/`dashboard.json` drafts.

```bash
# Single observation (defaults to Asia/Shanghai today if --date is omitted)
roami okr metric record \
  --project <PROJECT_ID> \
  --metric <METRIC_ID> \
  --value 420 \
  --date 2026-12-17 \
  --evidence materials/2026-12-17/data/platform-stats.json \
  --note "Verified from platform analytics export"

# Atomic batch write from JSON file (1..100 items, single revision bump, idempotent retries)
roami okr metric record \
  --project <PROJECT_ID> \
  --batch materials/2026-12-17/data/daily-batch.json \
  --json

# Atomic batch write from stdin
cat <<'EOF' | roami okr metric record --project <PROJECT_ID> --batch - --json
[
  {
    "metricId": "daily-views",
    "date": "2026-12-17",
    "value": 420,
    "evidence": "materials/2026-12-17/data/platform-stats.json",
    "note": "Verified daily views"
  }
]
EOF
```

- Re-submitting identical `(metricId, date, value, evidence, note)` is idempotently deduplicated with no revision bump.
- Submitting a corrected value for the same `(metricId, date)` appends a new confirmed version; the dashboard displays the latest confirmed value for that date while preserving audit history.

## Add, Update, or Remove Metrics & Dashboard Items

```bash
# Define a new metric (automatically added to dashboard by default)
roami okr metric add \
  --project <PROJECT_ID> \
  --id daily-views \
  --name "Daily Views" \
  --unit views \
  --source manual \
  --target 500 \
  --direction up \
  --description "Verified daily views" \
  --chart bar

# Update an existing metric's metadata (preserves historical observations and sourceKey)
roami okr metric update \
  --project <PROJECT_ID> \
  --id daily-views \
  --target 1000 \
  --description "Updated verified daily views"

# Remove an unreferenced metric (preserves historical observations; rejects KR/connector-bound metrics)
roami okr metric remove --project <PROJECT_ID> --id temp-metric
```

### Schema 1 (`widgets`) Dashboard Operations

```bash
# Add or update a widget (type: metricTrend | keyResults | nextAction; chart: line | bar)
roami okr dashboard add \
  --project <PROJECT_ID> \
  --id reach-bar \
  --type metricTrend \
  --title "Daily Views" \
  --metrics daily-views \
  --chart bar \
  --group engagement \
  --order 1 \
  --description "Verified daily views"

# Remove a widget
roami okr dashboard remove --project <PROJECT_ID> --id reach-bar
```

### Schema 2 (`html`) Dashboard Operations

For HTML dashboards, `dashboard.html.metricIds` controls which datasets `window.okr.data` can read:

```bash
# Add or remove metrics in dashboard.html.metricIds (re-captures confirmed HTML bundle digest)
roami okr dashboard update --project <PROJECT_ID> --add-metrics daily-views
roami okr dashboard remove --project <PROJECT_ID> --metrics temp-metric
```

If you also edit `.roami/okr/dashboard/index.html`, `page.js`, or `style.css` to render a newly added metric, confirm the edited files with `roami okr sync`.

## Validate & Sync

```bash
# Read-only integrity check (snapshot, working files, connectors, dashboard assets, metric coverage)
roami okr validate --project <PROJECT_ID>

# CI / strict gate (exits non-zero if invalid or if uncommitted pending changes exist)
roami okr validate --project <PROJECT_ID> --strict --json

# Confirm valid local edits in .roami/okr/ (okr.json, dashboard.json, dashboard/*, connectors/*)
roami okr sync --project <PROJECT_ID>
```
