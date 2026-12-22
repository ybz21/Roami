from importlib.resources import files
from pathlib import Path

SCHEMA_VERSION = 56
UPGRADES = {
    2: "0002_artifact_metadata.sql",
    3: "0003_resource_controls.sql",
    4: "0004_reminder_policy.sql",
    5: "0005_notification_delivery.sql",
    6: "0006_artifact_retention.sql",
    7: "0007_main_conversation.sql",
    8: "0008_session_dispatches.sql",
    9: "0009_browser_tabs.sql",
    10: "0010_browser_groups.sql",
    11: "0011_task_session_closures.sql",
    12: "0012_native_sessions.sql",
    13: "0013_model_proxy.sql",
    14: "0014_upstream_model_cost.sql",
    15: "0015_swarm_collaboration.sql",
    16: "0016_swarm_memory.sql",
    17: "0017_project_conversations.sql",
    18: "0018_swarm_dependency_lineage.sql",
    19: "0019_project_mains.sql",
    20: "0020_swarm_members.sql",
    21: "0021_member_instances.sql",
    22: "0022_native_session_labels.sql",
    23: "0023_swarm_project_scopes.sql",
    24: "0024_swarm_inbox.sql",
    25: "0025_swarm_coordination.sql",
    26: "0026_swarm_result_observations.sql",
    27: "0027_swarm_publications.sql",
    28: "0028_conversation_activity_index.sql",
    29: "0029_context_lifecycle.sql",
    30: "0030_swarm_execution_models.sql",
    31: "0031_swarm_provider_generations.sql",
    32: "0032_project_main_providers.sql",
    33: "0033_swarm_member_retirement.sql",
    34: "0034_project_main_provider_recovery.sql",
    35: "0035_project_review_model.sql",
    36: "0036_swarm_team_logo.sql",
    37: "0037_swarm_recovery.sql",
    38: "0038_project_bindings.sql",
    39: "0039_background_health.sql",
    40: "0040_swarm_longevity.sql",
    41: "0041_scoped_coordination.sql",
    42: "0042_swarm_ledger_recovery.sql",
    43: "0043_swarm_goal_pulse.sql",
    44: "0044_swarm_member_health.sql",
    45: "0045_tool_call_reconciliations.sql",
    46: "0046_context_rollover.sql",
    47: "0047_preflight_gate_and_reservations.sql",
    48: "0048_approval_gate.sql",
    49: "0049_swarm_member_messages.sql",
    50: "0050_swarm_member_intake.sql",
    51: "0051_swarm_goal_schedules.sql",
    52: "0052_coordinator_provider_executors.sql",
    53: "0053_mcode_executor.sql",
    54: "0054_swarm_group_reply_turns.sql",
    55: "0055_align_rebuilt_work_generations.sql",
    56: "0056_exclude_daily_from_memory_fts.sql",
}


def initial_schema():
    return schema_file("0001_initial.sql")


def schema_file(name):
    source = Path(__file__).resolve().parents[3] / "migrations" / name
    if source.is_file():
        return source.read_text()
    return files("roami_agent").joinpath("migrations/" + name).read_text()


def upgrade_schema(connection, version):
    for target in range(version + 1, SCHEMA_VERSION + 1):
        if target in {23, 41}:
            rebuild_swarm_scopes(connection, target)
            continue
        try:
            connection.executescript(
                "BEGIN IMMEDIATE;\n"
                + schema_file(UPGRADES[target])
                + "\n"
                + f"INSERT INTO schema_meta(version,applied_ms) VALUES({target},CAST(strftime('%s','now') AS INTEGER)*1000); COMMIT;"
            )
        except BaseException:
            if connection.in_transaction:
                connection.execute("ROLLBACK")
            raise


def rebuild_swarm_scopes(connection, version):
    if connection.in_transaction:
        raise RuntimeError("AGENT_SCHEMA_TRANSACTION_ACTIVE")
    foreign_keys = connection.execute("PRAGMA foreign_keys").fetchone()[0]
    objects = connection.execute(
        "SELECT type,name,tbl_name,sql FROM sqlite_master WHERE sql IS NOT NULL AND "
        "(type IN ('trigger','view') OR (type='index' AND tbl_name IN ('swarm_groups','swarm_commands'))) "
        "ORDER BY rowid"
    ).fetchall()
    replaced = (
        {
            "swarm_groups_scope_name",
            "swarm_project_scope_insert",
            "swarm_project_scope_update",
            "swarm_goal_delegation_source",
            "swarm_provider_scope",
            "project_main_provider_owner_insert",
            "project_main_provider_owner_update",
        }
        if version == 41
        else set()
    )
    drops = "\n".join(
        f'DROP {kind.upper()} "{name.replace(chr(34), chr(34) * 2)}";'
        for kind, name, _, _ in objects
    )
    restores = "\n".join(
        sql + ";"
        for _, name, table, sql in objects
        if name not in replaced and not (version == 41 and table.startswith("swarm_publication_"))
    )
    try:
        connection.execute("PRAGMA foreign_keys=OFF")
        connection.executescript(
            "BEGIN IMMEDIATE;\n"
            + drops
            + "\n"
            + schema_file(UPGRADES[version])
            + "\n"
            + restores
            + f"\nINSERT INTO schema_meta(version,applied_ms) VALUES({version},CAST(strftime('%s','now') AS INTEGER)*1000);"
        )
        if connection.execute("PRAGMA foreign_key_check").fetchone():
            raise RuntimeError("AGENT_SCHEMA_FOREIGN_KEY_CONFLICT")
        connection.execute("COMMIT")
    except BaseException:
        if connection.in_transaction:
            connection.execute("ROLLBACK")
        raise
    finally:
        connection.execute("PRAGMA foreign_keys=" + str(foreign_keys))
