#!/usr/bin/env bash
set -euo pipefail

root="$(cd "$(dirname "${BASH_SOURCE[0]}")/../../.." && pwd)"
runtime="$root/agent-runtime"
workspace="$(mktemp -d "${TMPDIR:-/tmp}/roami-agent-wheels.XXXXXX")"
trap 'rm -rf "$workspace"' EXIT
unset PYTHONPATH
export PYTHONNOUSERSITE=1 PYTHONDONTWRITEBYTECODE=1
uv export --project "$runtime" --frozen --no-emit-project --no-hashes --output-file "$workspace/requirements.txt" --quiet

for bundle in standard product; do
    folder="$workspace/$bundle"
    bundled=0
    application=()
    tests=(test_context_rollover.py test_swarm_goal_pulse.py test_swarm_member_health.py test_independent_team.py test_scoped_coordination_upgrade.py test_tool_receipts.py)
    if [[ "$bundle" == product ]]; then
        bundled=1
        application=(--application roami_okr.runtime)
        tests=(test_context_rollover.py test_swarm_context_rollover.py test_swarm_goal_pulse.py test_swarm_member_health.py test_swarm_daily_http.py test_okr_development_skill.py)
    fi
    tests+=(test_external_action_reconciliation.py test_preflight_gate.py test_local_go_gateway.py test_executor_eligibility.py)
    ROAMI_AGENT_PRODUCT_BUNDLE="$bundled" uv build --wheel "$runtime" --out-dir "$folder"
    uv venv --python 3.12 "$folder/venv" --quiet
    uv pip sync --python "$folder/venv/bin/python" "$workspace/requirements.txt" --quiet
    uv pip install --python "$folder/venv/bin/python" --no-deps "$folder"/roami_agent*.whl --quiet
    (
        cd "$folder"
        "$folder/venv/bin/python" -I - "$bundle" <<'PY'
from importlib.util import find_spec
from pathlib import Path
import sys

import roami_agent

assert Path(roami_agent.__file__).is_relative_to(Path(sys.prefix))
product = sys.argv[1] == "product"
assert (find_spec("roami_okr") is not None) == product, "roami_okr"
print(f"{sys.argv[1]} wheel: package boundary verified")
if product:
    import roami_okr
    from roami_okr.authoring_skill import authoring_skill

    entry = Path(roami_okr.__file__).with_name("skills") / "okr-development" / "SKILL.md"
    assert authoring_skill() == (entry,)
    print("product wheel: roami_okr/skills/okr-development/SKILL.md verified")
PY
        "$folder/venv/bin/python" -I - "$folder/data" <<'PYTHON'
import json
from pathlib import Path
import sys

root = Path(sys.argv[1])
database = root / "database"
database.mkdir(parents=True)
(root / "storage-layout.json").write_text(json.dumps({
    "instanceId": "wheel-check", "paths": {"databaseRoot": str(database)},
}))
(database / "catalog.json").write_text(json.dumps({
    "instanceId": "wheel-check",
    "databases": [{
        "id": "agent-runtime", "kind": "agent", "owner": "python-agent",
        "path": "agents/runtime.db", "state": "pending",
    }],
}))
PYTHON
        "$folder/venv/bin/roami-agent" --initialize --data-root "$folder/data" \
            --database "$folder/data/database/agents/runtime.db" --config "$folder/agent.toml" "${application[@]}"
        "$folder/venv/bin/python" -I - "$folder/data/database/agents/runtime.db" <<'PY'
import sqlite3
import sys

from roami_agent.storage.migrations import SCHEMA_VERSION

with sqlite3.connect(sys.argv[1]) as db:
    assert SCHEMA_VERSION == 53
    assert db.execute("SELECT version FROM schema_meta ORDER BY version").fetchall() == [
        (version,) for version in range(1, SCHEMA_VERSION + 1)
    ]
    provider_ddl = db.execute(
        "SELECT sql FROM sqlite_master WHERE type='table' AND name='coordinator_providers'"
    ).fetchone()[0]
    assert "IN ('claude','codex')" not in provider_ddl
    assert "NOT IN ('auto','unknown','none','shell','terminal','roami','native')" in provider_ddl
    assert db.execute("PRAGMA table_info(tool_call_reconciliations)").fetchall()
    assert db.execute("PRAGMA table_info(context_rollover_checkpoints)").fetchall()
    assert db.execute("PRAGMA table_info(swarm_recovery_attempts)").fetchall()
    assert db.execute("PRAGMA table_info(workspace_reservations)").fetchall()
    for table in ("approval_gate_decisions", "approval_gate_claims", "approval_gate_events"):
        assert db.execute("PRAGMA table_info(" + table + ")").fetchall()
    assert {"private_member_id", "private_work_id", "private_task_revision"} <= {
        column[1] for column in db.execute("PRAGMA table_info(swarm_posts)")
    }
    assert "intake_paused" in {column[1] for column in db.execute("PRAGMA table_info(swarm_members)")}
    assert db.execute("PRAGMA table_info(swarm_goal_schedules)").fetchall()
    assert db.execute("PRAGMA table_info(swarm_schedule_occurrences)").fetchall()
    assert {"coordinator_mcode_provider_id_insert", "coordinator_mcode_provider_id_update"} <= {
        name for (name,) in db.execute("SELECT name FROM sqlite_schema WHERE type='trigger'")
    }
    assert db.execute("PRAGMA quick_check").fetchall() == [("ok",)]
    assert db.execute("PRAGMA foreign_key_check").fetchall() == []
print(f"roami-agent --initialize: schema v{SCHEMA_VERSION}")
PY
        "$folder/venv/bin/python" -m pytest -q "${tests[@]/#/$runtime/tests/}"
    )
done
