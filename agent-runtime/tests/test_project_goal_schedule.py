"""An installed schedule must resolve to the original goal and a live scoped runner."""

import hashlib
import json
import shlex
import sys
from datetime import datetime, timedelta
from pathlib import Path
from types import SimpleNamespace
from zoneinfo import ZoneInfo

import pytest

from roami_agent.dispatch.swarm_goal_schedule import same_schedule
from roami_agent.protocol.errors import DomainError
from roami_agent.storage.workspace_files import WorkspaceFiles
from roami_okr.goal_schedule import DRIVER, ProjectGoalSchedule


@pytest.fixture
async def scheduled_project(tmp_path):
    root = tmp_path / "project space"
    plan = root / ".roami/okr/schedules/daily.json"
    plan.parent.mkdir(parents=True)
    scope = {
        "projectId": "project-a",
        "mainConversationId": "main-a",
        "swarmId": "swarm-a",
        "delegationId": "goal-a",
    }
    config = {
        "schemaVersion": 1,
        "enabled": True,
        **scope,
        "timezone": "Asia/Shanghai",
        "dailyAt": "09:00",
        "slots": ["morning"],
        "cron": "0 9 * * *",
        "schedulerPlugin": "cron",
        "schedulerJob": "project-a-morning",
        "runnerUnit": "project-a.timer",
    }
    plan.write_text(json.dumps(config))
    driver = root / DRIVER.removeprefix("assets/")
    driver.parent.mkdir(parents=True)
    driver.write_bytes(
        (
            Path(__file__).resolve().parents[2] / "internal/okr/skills/okr-development" / DRIVER
        ).read_bytes()
    )
    cli = tmp_path / "bin/roami"
    cli.parent.mkdir()
    cli.write_text("fixture, never executed")
    cli.chmod(0o700)
    settings = SimpleNamespace(cli_bin=str(cli), provider_key_environments=list)
    files = WorkspaceFiles(settings)
    registry = SimpleNamespace(
        skills={
            "okr-development": {
                "source": "builtin",
                "references": {
                    DRIVER: {"version": hashlib.sha256(driver.read_bytes()).hexdigest()}
                },
            }
        }
    )

    async def workspace(project):
        assert project == "project-a"
        return {"projectId": project, "directory": str(root)}

    source = ProjectGoalSchedule(
        settings, SimpleNamespace(project_workspace=workspace), files, registry
    )
    now = datetime.now(ZoneInfo(config["timezone"]))
    due = now.replace(hour=9, minute=0, second=0, microsecond=0)
    if due <= now:
        due += timedelta(days=1)
    command = (
        f"PATH={cli.parent} {shlex.quote(sys.executable)} {shlex.quote(str(driver))} "
        + " ".join(
            shlex.quote(x)
            for x in [
                "--project",
                "project-a",
                "--conversation",
                "main-a",
                "--swarm",
                "swarm-a",
                "--delegation",
                "goal-a",
                "--timezone",
                "Asia/Shanghai",
                "--slot",
                "morning",
            ]
        )
    )
    job = {
        "name": config["schedulerJob"],
        "enabled": True,
        "action": "exec",
        "cron": config["cron"],
        "timezone": config["timezone"],
        "nextRunAt": due.strftime("%Y-%m-%d %H:%M:%S"),
        "command": command,
    }
    plugins = [{"manifest": {"id": "roam.cron", "name": "cron"}, "enabled": True}]
    calls = []
    jobs = [job]

    async def query(*argv):
        calls.append(argv)
        if argv == ("plugin", "ls", "--json"):
            return plugins
        assert argv == ("plugin", "run", "roam.cron:list")
        return {"scopedScheduler": True, "jobs": jobs}

    async def runner(unit, name, **kwargs):
        assert unit == config["runnerUnit"] and name == job["name"]
        return {
            "unit": unit,
            "service": "project-a.service",
            "nextTickMs": int(now.timestamp() * 1000) + 60000,
            "execSha256": "a" * 64,
        }

    source.query, source.runner.probe = query, runner
    try:
        yield SimpleNamespace(
            source=source,
            scope=scope,
            config=config,
            plan=plan,
            driver=driver,
            job=job,
            jobs=jobs,
            plugins=plugins,
            calls=calls,
            root=root,
        )
    finally:
        await files.close()


async def test_existing_daily_job_is_read_only_and_returns_no_commands(scheduled_project):
    f = scheduled_project
    before = f.plan.read_bytes(), f.driver.read_bytes()
    proof = await f.source.read(f.scope)
    assert proof["projectId"] == "project-a" and proof["mainConversationId"] == "main-a"
    assert proof["jobName"] == "project-a-morning" and proof["slot"] == "morning"
    assert proof["nextDueMs"] > proof["observedAtMs"]
    assert int(datetime.fromisoformat(proof["nextRunAt"]).timestamp() * 1000) == proof["nextDueMs"]
    assert "command" not in proof and "directory" not in proof
    assert (f.plan.read_bytes(), f.driver.read_bytes()) == before
    assert f.calls == [("plugin", "ls", "--json"), ("plugin", "run", "roam.cron:list")]


async def test_wakeup_resolves_python_from_the_scheduled_path(scheduled_project, tmp_path):
    f = scheduled_project
    bin_dir = tmp_path / "venv/bin"
    bin_dir.mkdir(parents=True)
    interpreter = bin_dir / "python3"
    interpreter.symlink_to(sys.executable)
    path, _, *arguments = shlex.split(f.job["command"])
    f.job["command"] = f"{path}:{bin_dir} " + shlex.join(["python3", *arguments])
    assert (await f.source.read(f.scope))["slot"] == "morning"
    interpreter.unlink()
    interpreter.write_text("untrusted interpreter")
    interpreter.chmod(0o700)
    with pytest.raises(DomainError, match="GOAL_SCHEDULE_CONFIGURATION_CONFLICT"):
        await f.source.read(f.scope)


@pytest.mark.parametrize(
    "fault",
    [
        "project",
        "main",
        "swarm",
        "goal",
        "timezone",
        "slot",
        "disabled",
        "past",
        "hour",
        "shell",
        "date",
        "shadow_cli",
        "no_path",
        "driver",
        "plugin_collision",
    ],
)
async def test_local_claims_and_wrong_or_changed_wakeup_do_not_authorize_wait(
    scheduled_project, fault, tmp_path
):
    f = scheduled_project
    swaps = {
        "project": ("project-a", "project-b"),
        "main": ("main-a", "main-b"),
        "swarm": ("swarm-a", "swarm-b"),
        "goal": ("goal-a", "goal-b"),
        "timezone": ("Asia/Shanghai", "UTC"),
        "slot": ("morning", "evening"),
    }
    if fault in swaps:
        f.job["command"] = f.job["command"].replace(*swaps[fault])
    elif fault == "disabled":
        f.job["enabled"] = False
    elif fault == "past":
        f.job["nextRunAt"] = "2000-01-01 09:00:00"
    elif fault == "hour":
        f.job["nextRunAt"] = f.job["nextRunAt"].replace("09:00:00", "08:00:00")
    elif fault == "shell":
        f.job["command"] += " ; touch " + shlex.quote(str(f.root / "never-run-this"))
    elif fault == "date":
        f.job["command"] += " --date 2099-01-01"
    elif fault == "no_path":
        f.job["command"] = f.job["command"].split(" ", 1)[1]
    elif fault == "shadow_cli":
        other = tmp_path / "shadow"
        other.mkdir()
        (other / "roami").write_text("not the trusted CLI")
        (other / "roami").chmod(0o700)
        f.job["command"] = f.job["command"].replace("PATH=", "PATH=" + str(other) + ":", 1)
    elif fault == "driver":
        f.driver.write_text("changed driver")
    elif fault == "plugin_collision":
        f.plugins.append({"manifest": {"name": "cron", "id": "other.cron"}, "enabled": False})
    with pytest.raises(DomainError, match="GOAL_SCHEDULE_"):
        await f.source.read(f.scope)
    assert not (f.root / "never-run-this").exists()


async def test_script_and_configuration_are_checked_again_after_live_probe(scheduled_project):
    f = scheduled_project

    async def changed(*args, **kwargs):
        f.plan.write_text(json.dumps({**f.config, "enabled": False}))
        return {
            "unit": "project-a.timer",
            "service": "project-a.service",
            "nextTickMs": 1,
            "execSha256": "a" * 64,
        }

    f.source.runner.probe = changed
    with pytest.raises(DomainError, match="GOAL_SCHEDULE_CHANGED"):
        await f.source.read(f.scope)


async def test_explicit_shared_runner_stays_bound_to_the_original_project_job(scheduled_project):
    f = scheduled_project
    f.config["runnerScope"] = "shared"
    f.plan.write_text(json.dumps(f.config))
    original = f.source.runner.probe
    seen = []

    async def probe(unit, job, **options):
        seen.append(options)
        return {**await original(unit, job, **options), "runnerScope": "shared"}

    f.source.runner.probe = probe
    proof = await f.source.read(f.scope)
    assert seen == [{"allow_short_command": True, "shared": True}]
    assert proof["runnerScope"] == "shared" and proof["jobName"] == f.config["schedulerJob"]
    assert proof["scheduleSha256"] == hashlib.sha256(f.plan.read_bytes()).hexdigest()
    assert f.calls == [("plugin", "ls", "--json"), ("plugin", "run", "roam.cron:list")]


@pytest.mark.parametrize("scope", ["global", None, [], {}])
async def test_invalid_runner_scope_cannot_fall_back_to_shared(scheduled_project, scope):
    f = scheduled_project
    f.config["runnerScope"] = scope
    f.plan.write_text(json.dumps(f.config))
    with pytest.raises(DomainError, match="GOAL_SCHEDULE_CONFIGURATION_CONFLICT"):
        await f.source.read(f.scope)


@pytest.fixture
def project_with_two_slots(scheduled_project):
    f = scheduled_project
    f.config["schemaVersion"] = 2
    for key in ("dailyAt", "cron", "schedulerJob"):
        del f.config[key]
    next_slot = datetime.now(ZoneInfo(f.config["timezone"])).replace(second=0, microsecond=0)
    slots = []
    for minutes, slot in ((40, "morning"), (20, "production-review")):
        due = next_slot + timedelta(minutes=minutes)
        entry = {
            "slot": slot,
            "schedulerJob": "project-a-" + slot,
            "dailyAt": due.strftime("%H:%M"),
        }
        slots.append(entry)
        f.jobs.append(
            {
                **f.job,
                "name": entry["schedulerJob"],
                "cron": f"{due.minute} {due.hour} * * *",
                "nextRunAt": due.strftime("%Y-%m-%d %H:%M:%S"),
                "command": f.job["command"].replace("--slot morning", "--slot " + slot),
            }
        )
    del f.jobs[0]
    f.config["slots"] = slots
    f.plan.write_text(json.dumps(f.config))
    return f


async def test_next_of_multiple_project_slots_is_verified(project_with_two_slots):
    f = project_with_two_slots
    expected_names = ("project-a-morning", "project-a-production-review")
    seen = []

    async def probe(unit, jobs, **options):
        seen.append((unit, jobs, options))
        return {"unit": unit, "service": "project-a.service", "nextTickMs": 1}

    f.source.runner.probe = probe
    proof = await f.source.read(f.scope)
    assert seen == [("project-a.timer", expected_names, {"allow_short_command": True})]
    assert proof["slot"] == "production-review" and proof["jobName"] == expected_names[1]
    assert proof["nextRunAt"] == f.jobs[1]["nextRunAt"].replace(" ", "T") + "+08:00"
    assert proof["scheduleSha256"] == hashlib.sha256(f.plan.read_bytes()).hexdigest()


@pytest.mark.parametrize("fault", ["duplicate_slot", "duplicate_job", "missing_job", "foreign_job"])
async def test_all_declared_slots_must_match_verified_jobs(project_with_two_slots, fault):
    f = project_with_two_slots
    if fault in {"duplicate_slot", "duplicate_job"}:
        field = "slot" if fault == "duplicate_slot" else "schedulerJob"
        f.config["slots"][0][field] = f.config["slots"][1][field]
        f.plan.write_text(json.dumps(f.config))
    elif fault == "missing_job":
        del f.jobs[0]
    else:
        f.jobs[0]["command"] = f.jobs[0]["command"].replace("--project project-a", "--project b")
    with pytest.raises(DomainError, match="GOAL_SCHEDULE_CONFIGURATION_CONFLICT"):
        await f.source.read(f.scope)


async def test_preflight_marks_only_matching_scheduled_cron_receipt(scheduled_project, store):
    from roami_okr.readiness import ProjectReadiness

    f = scheduled_project
    f.config["verifiedScheduledTrigger"] = False
    f.plan.write_text(json.dumps(f.config))
    now = datetime.now(ZoneInfo(f.config["timezone"]))
    receipt = {
        "projectId": f.scope["projectId"],
        "conversationId": f.scope["mainConversationId"],
        "swarmId": f.scope["swarmId"],
        "jobId": "wake-id",
        "state": "accepted",
        "delivered": True,
        "dailySlot": {
            "delegationId": f.scope["delegationId"],
            "timezone": f.config["timezone"],
            "date": now.date().isoformat(),
            "slot": "morning",
        },
    }
    run = {
        "name": f.job["name"],
        "at": int(now.timestamp()),
        "trigger": "manual",
        "action": "exec",
        "ok": True,
        "exit": 0,
        "commandSha256": hashlib.sha256(f.job["command"].encode()).hexdigest(),
        "output": json.dumps(receipt),
    }
    query = f.source.query

    async def with_runs(*args):
        if args[:3] == ("plugin", "run", "roam.cron:runs"):
            return {"runs": [dict(run)]}
        return await query(*args)

    f.source.query = with_runs
    check = ProjectReadiness(SimpleNamespace(db=store), f.source)

    def match_wake(db, owner, scope, job, marker, at):
        return owner == "alice" and scope == f.scope and job == "wake-id" and at == run["at"]

    check.match_wake = match_wake
    proof = await check.schedule_state("alice", f.scope)
    assert proof["verifiedScheduledTrigger"] is False
    assert json.loads(f.plan.read_text())["verifiedScheduledTrigger"] is False

    prior_registration = await f.source.read(f.scope)
    run["trigger"] = "schedule"
    proof = await check.schedule_state("bob", f.scope)
    assert proof["verifiedScheduledTrigger"] is False
    proof = await check.schedule_state("alice", f.scope)
    assert proof["verifiedScheduledTrigger"] is True
    assert proof["scheduledTriggerJobId"] == "wake-id"
    assert json.loads(f.plan.read_text())["verifiedScheduledTrigger"] is True
    assert proof["scheduleSha256"] == hashlib.sha256(f.plan.read_bytes()).hexdigest()
    assert same_schedule(prior_registration, await f.source.read(f.scope))
