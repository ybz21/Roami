import os
import subprocess
from pathlib import Path

import pytest

ROOT = Path(__file__).resolve().parents[2]
AUDIT = ROOT / "scripts/dev/quality/arch-boundary-audit.py"
AGENT = "agent-runtime/src/roami_agent"
LOCALES = "frontend/src/i18n/locales"


def run_audit(repo, env=None):
    return subprocess.run(
        ["python3", AUDIT], cwd=repo, env=env, capture_output=True, text=True, check=False
    )


@pytest.fixture
def audit_fixture(tmp_path):
    git_vars = subprocess.check_output(["git", "rev-parse", "--local-env-vars"], text=True)
    env = {key: value for key, value in os.environ.items() if key not in git_vars.splitlines()}
    subprocess.run(["git", "init", "-q"], cwd=tmp_path, env=env, check=True)

    def audit(sources):
        for name, content in sources.items():
            file = tmp_path / name
            file.parent.mkdir(parents=True, exist_ok=True)
            file.write_text(content, encoding="utf-8")
        result = run_audit(tmp_path, env)
        if result.stderr:
            print(result.stderr, end="")
        return result

    return audit


def test_red_private_ledger_names_in_product_skills_and_runtime(audit_fixture):
    fixtures = {
        "agent-runtime/src/roami_okr/service.py": ("#", "swarm_goal_pulse swarm_pulse_events"),
        "internal/okr/ledger.go": ("//", "swarm_pulse_admissions tool_call_reconciliations"),
        "skills/team/SKILL.md": ("#", "workspace_reservations approval_gate_decisions"),
        "internal/cli/swarm/ledger.go": ("//", "approval_gate_claims approval_gate_events"),
        f"{AGENT}/dispatch/view.py": ("#", "swarm_member_health context_rollover_checkpoints"),
        "frontend/src/components/files/ledger.ts": ("//", "swarm_recovery_attempts"),
    }
    sources = {}
    expected = set()
    for name, (comment, tables) in fixtures.items():
        prefix = "package example\n" if name.endswith(".go") else "\n"
        sources[name] = f"{prefix}\n{comment} {tables}\n"
        expected.update(
            f"{name}:3: persistent goal ledger table {table} is private to storage"
            for table in tables.split()
        )

    result = audit_fixture(sources)
    assert result.returncode == 1
    assert set(result.stderr.splitlines()) == expected


def test_red_ledger_mutations_report_sql_verb_line(audit_fixture):
    go = "internal/agent/execution/ledger.go"
    python = f"{AGENT}/dispatch/ledger.py"
    product = "internal/okr/mutation.sql"
    frontend = "frontend/src/components/swarm/mutation.ts"
    wheel = "scripts/dev/quality/agent-wheel-check.sh"
    result = audit_fixture(
        {
            go: """package execution
var query = "INSERT OR IGNORE " +
    "INTO main.\\"swarm_pulse_" +
    "admissions\\" VALUES (?)"
var ddl = `ALTER TABLE
    [context_rollover_checkpoints] ADD COLUMN test TEXT`
""",
            python: '''def mutate(db):
    db.execute(
        "UP" + "DATE OR FAIL "
        f"swarm_goal_pulse SET state='paused'"
    )
    db.execute("""WITH targets AS (SELECT 1)
        DELETE /* prune */ FROM
        main.approval_gate_claims""")
    db.execute("UPDATE unrelated SET state=(SELECT state FROM swarm_member_health)")
''',
            product: '-- migration draft\nDROP TABLE IF EXISTS "SWARM_RECOVERY_ATTEMPTS";\n',
            frontend: r"const q = 'REPLACE\nINTO ' + 'approval_gate_events VALUES (?)'" + "\n",
            wheel: 'db.execute("CREATE INDEX recovery ON tool_call_reconciliations (id)")\n',
        }
    )
    assert result.returncode == 1
    assert {line for line in result.stderr.splitlines() if "ledger write" in line} == {
        f"{go}:2: persistent goal ledger write to swarm_pulse_admissions requires a storage or migration owner",
        f"{go}:5: persistent goal ledger write to context_rollover_checkpoints requires a storage or migration owner",
        f"{python}:3: persistent goal ledger write to swarm_goal_pulse requires a storage or migration owner",
        f"{python}:7: persistent goal ledger write to approval_gate_claims requires a storage or migration owner",
        f"{product}:2: persistent goal ledger write to SWARM_RECOVERY_ATTEMPTS requires a storage or migration owner",
        f"{frontend}:1: persistent goal ledger write to approval_gate_events requires a storage or migration owner",
        f"{wheel}:1: persistent goal ledger write to tool_call_reconciliations requires a storage or migration owner",
    }
    assert (
        f"{go}:3: persistent goal ledger table swarm_pulse_admissions is private to storage"
        in result.stderr.splitlines()
    )


def test_red_l1_business_symbol(audit_fixture):
    path = f"{AGENT}/context/project.py"
    result = audit_fixture({path: '\nkey = "daily-operations"\n'})
    assert result.returncode == 1
    assert result.stderr.splitlines() == [
        f"{path}:2: framework contains prohibited term daily-operations"
    ]


def test_red_escaped_ledger_references_and_writes(audit_fixture):
    python = f"{AGENT}/dispatch/escaped_ledger.py"
    go = "internal/agent/execution/escaped_ledger.go"
    result = audit_fixture(
        {
            python: r"""update = "UPDATE\nswarm_goal_pulse SET state='paused'"
insert = "INSERT INTO\tswarm_pulse_events VALUES (?)"
delete = "DELETE FROM\x20approval_gate_claims"
table = "\nswarm_goal_pulse"
unicode_space = "UPDATE\u0020swarm_member_health SET idle_rounds=0"
joined = ("DELETE " +
    "FROM\U00000020context_rollover_" +
    "checkpoints"
)
""",
            go: r"""package execution
const insert = "INSERT INTO\nswarm_goal_pulse VALUES (?)"
const remove = "DELETE FROM\tswarm_pulse_events"
""",
        }
    )
    assert result.returncode == 1, result.stdout
    writes = [
        (python, 1, "swarm_goal_pulse"),
        (python, 2, "swarm_pulse_events"),
        (python, 3, "approval_gate_claims"),
        (python, 5, "swarm_member_health"),
        (go, 2, "swarm_goal_pulse"),
        (go, 3, "swarm_pulse_events"),
    ]
    references = [
        *writes,
        (python, 4, "swarm_goal_pulse"),
        (python, 7, "context_rollover_checkpoints"),
    ]
    writes.append((python, 6, "context_rollover_checkpoints"))
    assert set(result.stderr.splitlines()) == {
        *(
            f"{path}:{line}: persistent goal ledger write to {table} requires a storage or migration owner"
            for path, line, table in writes
        ),
        *(
            f"{path}:{line}: persistent goal ledger table {table} is private to storage"
            for path, line, table in references
        ),
    }


def test_red_storage_import_exception_does_not_hide_other_references(audit_fixture):
    path = f"{AGENT}/dispatch/driver.py"
    result = audit_fixture(
        {
            path: '''"""Example:
from roami_agent.storage import approval_gate_events as events
"""
from roami_agent.storage import swarm_goal_pulse  # workspace_reservations
from roami_agent.storage import (  # approval_gate_claims
    swarm_member_health as health,
); query = "UPDATE swarm_member_health SET idle_rounds=0"
团队 = 1; from roami_agent.storage.swarm_goal_pulse import recover; table = "swarm_goal_pulse"
from roami_agent.storage import approval_gate as approval_gate_events
''',
        }
    )
    assert result.returncode == 1
    assert result.stderr.splitlines() == [
        f"{path}:2: persistent goal ledger table approval_gate_events is private to storage",
        f"{path}:4: persistent goal ledger table workspace_reservations is private to storage",
        f"{path}:5: persistent goal ledger table approval_gate_claims is private to storage",
        f"{path}:7: persistent goal ledger table swarm_member_health is private to storage",
        f"{path}:8: persistent goal ledger table swarm_goal_pulse is private to storage",
        f"{path}:9: persistent goal ledger table approval_gate_events is private to storage",
        f"{path}:7: persistent goal ledger write to swarm_member_health requires a storage or migration owner",
    ]


def test_red_frontend_okr_and_retired_copy_in_all_scopes(audit_fixture):
    ui = (
        "frontend/src/components/swarm/panel.tsx",
        "frontend/src/components/agent/state.ts",
        f"{LOCALES}/zh-CN/swarm.ts",
    )
    result = audit_fixture(
        {
            **{name: '\n// OkR\nconst status = "蜂群"\n' for name in ui},
            f"{LOCALES}/zh-CN/okr.ts": '\nconst status = "蜂群"\n',
            f"{AGENT}/replies/notice.md": "\n蜂群\n",
            "internal/cli/swarm/notice.go": 'package swarm\nconst status = "蜂群"\n',
        }
    )
    assert result.returncode == 1
    assert set(result.stderr.splitlines()) == {
        *(
            f"{name}:2: shared swarm/agent UI must not reference OKR identifiers, routes, error codes, classes or i18n keys"
            for name in ui
        ),
        *(f"{name}:3: use 团队 in place of 蜂群" for name in ui),
        f"{LOCALES}/zh-CN/okr.ts:2: use 团队 in place of 蜂群",
        f"{AGENT}/replies/notice.md:2: use 团队 in place of 蜂群",
        "internal/cli/swarm/notice.go:2: use 团队 in place of 蜂群",
    }


def test_green_allows_storage_contract_and_isolated_schema_checks(audit_fixture):
    result = audit_fixture(
        {
            "agent-runtime/migrations/0001_ledger.sql": "CREATE TABLE swarm_goal_pulse (id TEXT);",
            f"{AGENT}/storage/ledger.py": 'QUERY = "INSERT INTO swarm_goal_pulse VALUES(?)"\n',
            f"{AGENT}/dispatch/driver.py": """from roami_agent.storage import swarm_goal_pulse
from roami_agent.storage import (
    swarm_member_health as health,
    workspace_reservations,
)
团队 = 1; from roami_agent.storage.swarm_goal_pulse import recover
""",
            "scripts/dev/quality/agent-wheel-check.sh": 'db.execute("PRAGMA table_info(swarm_goal_pulse)")\n',
            "agent-runtime/tests/test_swarm_goal_pulse.py": 'db.execute("UPDATE swarm_goal_pulse SET id=1")\n',
            f"{LOCALES}/zh-CN/okr.ts": "const key = 'okr.status'\n",
            f"{LOCALES}/zh-CN.ts": "import okr from './zh-CN/okr'\nexport default {\n  ...okr,\n}\n",
        }
    )
    assert result.returncode == 0, result.stderr
    assert result.stdout.strip() == "Architecture boundary audit passed"


def test_green_audits_real_repository():
    result = run_audit(ROOT)
    assert result.returncode == 0, result.stderr
    assert result.stdout.strip() == "Architecture boundary audit passed"
