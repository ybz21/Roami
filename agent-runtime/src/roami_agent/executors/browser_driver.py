"""Browser Use over the unified CLI with durable, task-scoped control receipts."""

import asyncio
import hashlib
import json
import math
import os
import re
import stat
import struct
import tempfile
import time
from pathlib import Path
from urllib.parse import urlsplit

from roami_agent.executors.browser_tabs import BrowserTabs
from roami_agent.executors.input_cancellation import (
    input_started,
    input_stopped,
    passive_cancel_boundary,
)
from roami_agent.protocol.browser import browser_config
from roami_agent.protocol.errors import (
    DomainError,
    ToolCancellation,
    ToolFinalizationRequired,
    ToolPreflightError,
)
from roami_agent.protocol.identity import identity
from roami_agent.protocol.serialization import encoded
from roami_agent.storage.database import event, row, rows
from roami_agent.tools.process import execute


class BrowserDriver:
    def __init__(
        self, database, settings, resources, artifacts, *, runner=execute, receipt_reader=None
    ):
        self.db, self.settings, self.resources, self.artifacts = (
            database,
            settings,
            resources,
            artifacts,
        )
        self.config, self.runner = browser_config(settings.browser), runner
        self.root = database.data_root.resolve()
        self.receipts = self.root / "agents/browser-operations"
        self.captures = self.root / "agents/browser-captures"
        from roami_agent.protocol.local_ipc import current_uid_tag

        self.socket_root = Path(tempfile.gettempdir()) / ("roami-browser-" + current_uid_tag())
        self.instance = hashlib.sha256(str(self.root).encode()).hexdigest()[:24]
        self.reconcile_cursor = ""
        self.receipt_reader = receipt_reader or self._stored_receipt
        self.tabs = BrowserTabs(self)

    def _read_receipt_file(self, operation_id):
        if not re.fullmatch(r"[a-f0-9]{32}", operation_id):
            raise DomainError("BROWSER_DRIVER_PROTOCOL_INVALID", 503)
        for directory in (self.root / "agents", self.receipts):
            info = directory.lstat()
            if not stat.S_ISDIR(info.st_mode) or info.st_uid != os.getuid() or info.st_mode & 0o077:
                raise DomainError("BROWSER_PRIVATE_DIRECTORY_INVALID", 503)
        descriptor = os.open(
            self.receipts / (operation_id + ".json"), os.O_RDONLY | os.O_NOFOLLOW | os.O_NONBLOCK
        )
        with os.fdopen(descriptor, "rb") as file:
            info = os.fstat(file.fileno())
            if not stat.S_ISREG(info.st_mode) or info.st_mode & 0o077 or info.st_size > 256_000:
                raise DomainError("BROWSER_DRIVER_PROTOCOL_INVALID", 503)
            try:
                receipt = json.load(file)
            except (ValueError, TypeError):
                raise DomainError("BROWSER_DRIVER_PROTOCOL_INVALID", 503) from None
        receipt = self._receipt(receipt, operation_id)
        if not isinstance(receipt, dict) or receipt.get("state") not in {"accepted", "running"}:
            return receipt
        try:
            descriptor = os.open(
                self.receipts / (operation_id + ".lock"),
                os.O_RDONLY | os.O_NOFOLLOW | os.O_NONBLOCK,
            )
            with os.fdopen(descriptor, "rb") as lock:
                info = os.fstat(lock.fileno())
                if (
                    not stat.S_ISREG(info.st_mode)
                    or info.st_uid != os.getuid()
                    or info.st_mode & 0o077
                    or info.st_size > 32
                ):
                    return receipt
                owner = lock.read(32)
            if not re.fullmatch(rb"[1-9][0-9]{0,9}", owner):
                return receipt
            pid = int(owner)
            if pid > 2**31 - 1:
                return receipt
            os.kill(pid, 0)
        except ProcessLookupError:
            # Process exit proves input stopped, never that a submitted action succeeded.
            return {
                **receipt,
                "state": "unknown",
                "inputStopped": True,
                "outcomeKnown": False,
                "errorCode": "CHROME_OPERATION_DRIVER_EXITED",
                "stopEvidence": {"kind": "driver_process_exited", "pid": pid},
            }
        except OSError:
            pass
        return receipt

    async def _stored_receipt(self, operation_id):
        return await asyncio.to_thread(self._read_receipt_file, operation_id)

    async def reconcile(self):
        pending = await self.db.call(
            lambda db: rows(
                db,
                "SELECT a.*,r.owner_id,r.resource_key,t.origin_conversation_id FROM resource_actions a "
                "JOIN resources r ON r.id=a.resource_id JOIN tasks t ON t.id=a.task_id "
                "WHERE r.kind='browser' AND a.state='unknown' "
                "AND COALESCE(json_extract(a.result_json,'$.inputStopped'),0)!=1 "
                "AND a.id>? ORDER BY a.id LIMIT 16",
                (self.reconcile_cursor,),
            )
        )
        self.reconcile_cursor = pending[-1]["id"] if pending else ""
        for action in pending:
            try:
                receipt = self._receipt(await self.receipt_reader(action["id"]), action["id"])
                if not receipt["inputStopped"]:
                    continue
                if (
                    receipt["state"] in {"succeeded", "failed", "cancelled"}
                    and ":target:" in action["resource_key"]
                ):
                    browser, target = (
                        action["resource_key"].removeprefix("browser:").split(":target:", 1)
                    )
                    try:
                        await self._cli(
                            "_tab-event",
                            encoded(
                                {
                                    "action": "finish",
                                    "browserId": browser,
                                    "targetId": target,
                                    "token": action["id"],
                                    "known": True,
                                }
                            ),
                            "--no-start",
                        )
                    except (DomainError, OSError, TimeoutError):
                        continue
                await self._complete({"owner": action["owner_id"]}, action, receipt)

                def record(db, action=action, receipt=receipt):
                    recorded = db.execute(
                        "SELECT id FROM events WHERE event_key=?",
                        ("resource-reconciled:" + action["id"],),
                    ).fetchone()
                    if not recorded:
                        event(
                            db,
                            action["origin_conversation_id"],
                            "task.resource_reconciled",
                            {
                                "taskId": action["task_id"],
                                "runId": action["run_id"],
                                "actionId": action["id"],
                                "inputStopped": True,
                                "outcomeKnown": receipt["outcomeKnown"],
                            },
                            task_id=action["task_id"],
                            key="resource-reconciled:" + action["id"],
                        )
                    return not db.execute(
                        "SELECT id FROM task_attempts WHERE id=? AND state IN ('starting','running')",
                        (action["run_id"],),
                    ).fetchone()

                if await self.db.call(record, write=True):
                    await self.resources.release_task(
                        action["owner_id"], action["task_id"], action["run_id"]
                    )
            except (DomainError, OSError, TimeoutError):
                continue

        await self.tabs.sweep()

    def _directories(self):
        for path in [self.socket_root, self.root / "agents", self.receipts, self.captures]:
            path.mkdir(mode=0o700, parents=True, exist_ok=True)
            info = path.lstat()
            if not stat.S_ISDIR(info.st_mode) or info.st_uid != os.getuid() or info.st_mode & 0o077:
                raise DomainError("BROWSER_PRIVATE_DIRECTORY_INVALID", 503)

    async def _cli(
        self, verb, *args, operation_id=None, browser_id=None, signature=None, readiness_wait_ms=0
    ):
        await asyncio.to_thread(self._directories)
        argv = [
            self.settings.cli_bin,
            "chrome",
            verb,
            *map(str, args),
            "--no-retry",
            "--no-focus",
            "--timeout",
            str(readiness_wait_ms),
        ]
        if self.config.get("endpoint"):
            argv += ["--cdp", self.config["endpoint"]]
        if operation_id:
            argv += ["--operation-id", operation_id, "--receipt-root", str(self.receipts)]
        if browser_id:
            argv += ["--expected-browser", browser_id]
        if signature:
            argv += ["--expected-scene", signature]
        env = {
            key: value
            for key, value in os.environ.items()
            if key not in self.settings.provider_key_environments()
        }
        env.update(
            ROAMI_DATA=str(self.root),
            ROAMI_HOME=os.environ.get("ROAMI_HOME", str(self.root)),
            TTMUX_CHROME_SOCK=str(self.socket_root / (self.instance + ".sock")),
            TTMUX_CHROME_DAEMON_LOG=str(self.socket_root / (self.instance + ".log")),
        )
        answer = await self.runner(argv, env=env, timeout=None)
        if answer["exitCode"]:
            match = re.search(r"\b(CHROME_[A-Z_]{1,80})\b", answer.get("stderr", ""))
            raise DomainError(match[1] if match else "BROWSER_DRIVER_UNAVAILABLE", 503)
        try:
            return json.loads(answer["stdout"])
        except (ValueError, TypeError) as exc:
            raise DomainError("BROWSER_DRIVER_PROTOCOL_INVALID", 503) from exc

    async def _claim(self, scope, resource_key, *, created=False, binding=None):
        started = time.monotonic()
        while True:
            try:
                if binding:
                    await self.resources.scope(binding, input_action=True)
                return await self.resources.claim(
                    scope["owner"],
                    scope["taskId"],
                    scope["runId"],
                    "browser",
                    resource_key,
                    created=created,
                )
            except DomainError as exc:
                if exc.code not in {"RESOURCE_BUSY", "RESOURCE_ACTION_PENDING"}:
                    raise
                if binding and binding.get("progress"):
                    await binding["progress"](time.monotonic() - started)
                await asyncio.sleep(0.2)

    @staticmethod
    def _read_capture(path, max_bytes):
        descriptor = os.open(path, os.O_RDONLY | os.O_NOFOLLOW | os.O_NONBLOCK)
        with os.fdopen(descriptor, "rb") as file:
            info = os.fstat(file.fileno())
            if (
                not stat.S_ISREG(info.st_mode)
                or info.st_size < 24
                or (max_bytes and info.st_size > max_bytes)
            ):
                raise DomainError("BROWSER_SCREENSHOT_INVALID", 503)
            body = file.read(max_bytes + 1 if max_bytes else -1)
            if max_bytes and len(body) > max_bytes:
                raise DomainError("BROWSER_SCREENSHOT_INVALID", 503)
            return body

    @staticmethod
    def _observation(body, path):
        if not isinstance(body, dict):
            raise DomainError("BROWSER_DRIVER_PROTOCOL_INVALID", 503)
        screenshot = body.get("screenshot")
        viewport = body.get("viewportSize")
        if (
            not isinstance(body.get("signature"), str)
            or not re.fullmatch(r"[a-f0-9]{64}", body["signature"])
            or (
                "navigationSignature" in body
                and (
                    not isinstance(body["navigationSignature"], str)
                    or not re.fullmatch(r"[a-f0-9]{64}", body["navigationSignature"])
                )
            )
            or not all(isinstance(body.get(key), str) for key in ("url", "title", "domText"))
            or not isinstance(body.get("controls"), list)
            or len(body["controls"]) > 64
            or not all(isinstance(item, dict) for item in body["controls"])
            or not isinstance(viewport, dict)
        ):
            raise DomainError("BROWSER_DRIVER_PROTOCOL_INVALID", 503)
        if any(
            type(viewport.get(key)) is not int or not 1 <= viewport[key] <= 32768
            for key in ("width", "height")
        ):
            raise DomainError("BROWSER_SCREENSHOT_INVALID", 503)
        if len(encoded(body).encode()) > 64_000:
            raise DomainError("BROWSER_OBSERVATION_LIMIT", 503)
        if path is None:
            if screenshot is not None:
                raise DomainError("BROWSER_DRIVER_PROTOCOL_INVALID", 503)
            return dict(body), None
        if not isinstance(screenshot, dict) or screenshot.get("path") != str(path):
            raise DomainError("BROWSER_DRIVER_PROTOCOL_INVALID", 503)
        for key in ("width", "height"):
            if type(screenshot.get(key)) is not int or not 1 <= screenshot[key] <= 32768:
                raise DomainError("BROWSER_SCREENSHOT_INVALID", 503)
        for key, dimension in (("scaleX", "width"), ("scaleY", "height")):
            value = screenshot.get(key)
            if (
                type(value) not in (int, float)
                or not math.isfinite(value)
                or not math.isclose(value, screenshot[dimension] / viewport[dimension])
            ):
                raise DomainError("BROWSER_SCREENSHOT_INVALID", 503)
        return dict(body), {key: screenshot[key] for key in ("width", "height", "scaleX", "scaleY")}

    @staticmethod
    def _view(observation):
        view = dict(observation)
        view["controlsTruncated"] = view.get("controlsTruncated", False)
        return view

    async def capabilities(self, *, no_start=False):
        try:
            result = await self._cli("capabilities", *(["--no-start"] if no_start else []))
        except (DomainError, OSError, TimeoutError) as exc:
            code = exc.code if isinstance(exc, DomainError) else "BROWSER_DRIVER_UNAVAILABLE"
            raise ToolPreflightError(code, 503) from exc
        features = result.get("features") if isinstance(result, dict) else None
        if (
            not isinstance(features, list)
            or not all(isinstance(value, str) for value in features)
            or not {
                "target_id",
                "operation_receipts",
                "scene_observation",
                "expected_scene",
            }.issubset(features)
            or not isinstance(result.get("browserId"), str)
            or not re.fullmatch(r"[A-Za-z0-9_-]{1,128}", result["browserId"])
        ):
            raise ToolPreflightError("BROWSER_DRIVER_UNAVAILABLE", 503)
        return result

    @staticmethod
    def _target(resource):
        match = re.fullmatch(
            r"browser:([A-Za-z0-9_-]{1,128}):target:([A-Za-z0-9_-]{1,128})",
            resource["resource_key"],
        )
        if resource["kind"] != "browser" or not match:
            raise DomainError("BROWSER_RESOURCE_SCOPE_INVALID", 409)
        return match[1], match[2]

    @staticmethod
    def _receipt(value, operation_id):
        invalid = not isinstance(value, dict)
        if not invalid:
            state, stopped, known = (
                value.get("state"),
                value.get("inputStopped"),
                value.get("outcomeKnown"),
            )
            invalid = (
                value.get("id") != operation_id
                or type(value.get("version")) is not int
                or value["version"] != 1
                or state
                not in {"accepted", "running", "succeeded", "failed", "cancelled", "unknown"}
                or not isinstance(stopped, bool)
                or not isinstance(known, bool)
                or state in {"succeeded", "failed", "cancelled"}
                and (not stopped or not known)
                or state in {"accepted", "running"}
                and (stopped or known)
                or state == "unknown"
                and known
            )
            if value.get("receiptExists") is False:
                invalid = (
                    invalid
                    or value.get("cancelRequested") is not True
                    or state not in {"cancelled", "unknown"}
                )
            else:
                invalid = (
                    invalid
                    or not isinstance(value.get("payloadHash"), str)
                    or not re.fullmatch(r"[a-f0-9]{64}", value.get("payloadHash", ""))
                )
            output = value.get("result", {})
            invalid = (
                invalid
                or not isinstance(output, dict)
                or not isinstance(output.get("stdout", ""), str)
            )
            if not invalid:
                invalid = len(output.get("stdout", "").encode()) > 128_000
        if invalid:
            raise DomainError("BROWSER_DRIVER_PROTOCOL_INVALID", 503)
        return value

    @staticmethod
    def _result(receipt):
        return {
            "inputStopped": receipt["inputStopped"],
            "outcomeKnown": receipt["outcomeKnown"],
            "operationId": receipt["id"],
            "driverState": receipt["state"],
            "error": receipt.get("errorCode"),
            "output": receipt.get("result", {}).get("stdout", ""),
            **({"stopEvidence": receipt["stopEvidence"]} if receipt.get("stopEvidence") else {}),
        }

    async def _complete(self, scope, action, receipt):
        if receipt["inputStopped"]:
            input_stopped()
        state = (
            "succeeded"
            if receipt["state"] == "succeeded"
            else "failed"
            if receipt["state"] in {"failed", "cancelled"}
            else "unknown"
        )
        result = self._result(receipt)
        await self.resources.finish(scope["owner"], action["id"], state, result)
        return state, result

    @staticmethod
    def _stopped_research_navigation(binding, verb, receipt):
        return (
            binding.get("role") == "research"
            and verb == "goto"
            and receipt is not None
            and receipt["state"] == "unknown"
            and receipt["inputStopped"] is True
        )

    async def _perform(
        self,
        scope,
        resource,
        observed,
        binding,
        verb,
        args,
        *,
        browser_id,
        signature=None,
        phase="act",
    ):
        action = await self.resources.begin(
            scope["owner"],
            resource["id"],
            scope["taskId"],
            scope["runId"],
            observed.get("lease_epoch", resource["lease_epoch"]),
            observed["id"],
            observed["sceneEpoch"],
            {"verb": verb, "args": args, "browserId": browser_id, "signature": signature},
            binding["turnId"] + ":" + binding["toolCallId"] + ":" + phase,
        )
        if not action["dispatch"]:
            if action["state"] != "succeeded":
                raise DomainError("TOOL_OUTCOME_UNKNOWN")
            return json.loads(action["result_json"])
        receipt = None
        try:
            input_started()
            receipt = self._receipt(
                await self._cli(
                    verb,
                    *args,
                    operation_id=action["id"],
                    browser_id=browser_id,
                    signature=signature,
                    readiness_wait_ms=15_000
                    if binding.get("role") == "research" and verb == "goto"
                    else 0,
                ),
                action["id"],
            )
        except (DomainError, OSError, TimeoutError, asyncio.CancelledError) as exc:
            try:
                async with asyncio.timeout(3):
                    receipt = self._receipt(
                        await self._cli("operation-cancel", operation_id=action["id"]), action["id"]
                    )
            except (DomainError, OSError, TimeoutError, asyncio.CancelledError):
                receipt = None
            if receipt and not receipt["inputStopped"]:
                try:
                    current = self._receipt(await self.receipt_reader(action["id"]), action["id"])
                    if current["inputStopped"]:
                        receipt = current
                except (DomainError, OSError, TimeoutError):
                    pass
            if receipt:
                await self._complete(scope, action, receipt)
            else:
                await self.resources.finish(
                    scope["owner"],
                    action["id"],
                    "unknown",
                    {
                        "inputStopped": False,
                        "outcomeKnown": False,
                        "error": "BROWSER_OPERATION_INTERRUPTED",
                    },
                )
            if isinstance(exc, asyncio.CancelledError):
                raise ToolCancellation(
                    input_stopped=bool(receipt and receipt["inputStopped"])
                ) from None
            if (
                not receipt or receipt["state"] not in {"succeeded", "failed", "cancelled"}
            ) and not self._stopped_research_navigation(binding, verb, receipt):
                raise DomainError("TOOL_OUTCOME_UNKNOWN") from None
        state, result = await self._complete(scope, action, receipt)
        if state == "unknown":
            if self._stopped_research_navigation(binding, verb, receipt):
                return result
            raise DomainError("TOOL_OUTCOME_UNKNOWN")
        if state != "succeeded":
            raise DomainError(receipt.get("errorCode") or "BROWSER_ACTION_FAILED", 409)
        return result

    async def _unavailable_source(self, scope, binding, key, details):
        if await self.db.call(
            lambda db: row(db, "SELECT id FROM events WHERE event_key=?", (key,))
        ):
            raise ToolFinalizationRequired("BROWSER_SOURCE_UNAVAILABLE", 409)
        await self.db.call(
            lambda db: event(
                db,
                binding["conversation"],
                "resource.observation_retry_blocked",
                details,
                key=key,
                task_id=scope["taskId"],
                turn_id=binding.get("turnId"),
            ),
            write=True,
        )
        raise DomainError("BROWSER_SOURCE_UNAVAILABLE", 409)

    async def _tab_budget_exhausted(self, scope, binding, browser_id, capabilities):
        limit = self.tabs.capacity(capabilities)
        tabs = await self.db.call(
            lambda db: rows(
                db,
                "SELECT resource_id FROM browser_tabs WHERE browser_id=? AND origin='agent' AND state!='closed' "
                "ORDER BY resource_id",
                (browser_id,),
            )
        )
        ids = [tab["resource_id"] for tab in tabs]
        key = (
            "browser-tab-budget:"
            + hashlib.sha256(
                encoded([scope["taskId"], scope["runId"], browser_id, limit, ids]).encode()
            ).hexdigest()
        )
        if await self.db.call(
            lambda db: row(db, "SELECT id FROM events WHERE event_key=?", (key,))
        ):
            raise ToolFinalizationRequired("BROWSER_TAB_BUDGET_EXCEEDED", 409)
        await self.db.call(
            lambda db: event(
                db,
                binding["conversation"],
                "resource.browser_budget_exhausted",
                {"maxTabs": limit, "pooledResourceIds": ids},
                key=key,
                task_id=scope["taskId"],
                turn_id=binding.get("turnId"),
            ),
            write=True,
        )
        raise DomainError("BROWSER_TAB_BUDGET_EXCEEDED", 409)

    @passive_cancel_boundary
    async def open(self, args, binding):
        scope = await self.resources.scope(binding, input_action=True)
        if binding.get("role") == "research" and args.get("url"):
            stopped = await self.db.call(
                lambda db: rows(
                    db,
                    "SELECT action_json FROM resource_actions WHERE task_id=? AND run_id=? "
                    "AND state='unknown' AND json_extract(result_json,'$.inputStopped')=1 "
                    "AND json_extract(action_json,'$.verb')='goto'",
                    (scope["taskId"], scope["runId"]),
                )
            )
            if any(
                args["url"] in json.loads(action["action_json"]).get("args", [])
                for action in stopped
            ):
                await self._unavailable_source(
                    scope,
                    binding,
                    "browser-source-retry:"
                    + hashlib.sha256(
                        encoded([scope["taskId"], scope["runId"], args["url"]]).encode()
                    ).hexdigest(),
                    {"stoppedNavigation": True},
                )
        async with self.tabs.lock:
            capabilities = await self.capabilities()
            browser_id = capabilities["browserId"]
            target_id = args.get("targetId")
            if target_id:
                if not self.config.get("existing_tabs", False):
                    raise DomainError("BROWSER_TARGET_SCOPE_REQUIRED", 409)
                if args.get("url"):
                    raise DomainError("BROWSER_TARGET_OPTIONS_CONFLICT")
            else:
                url = args.get("url", "about:blank")
                parsed = urlsplit(url)
                if url != "about:blank" and (
                    parsed.scheme not in {"http", "https"}
                    or not parsed.hostname
                    or parsed.username
                    or parsed.password
                ):
                    raise DomainError("BROWSER_URL_INVALID")
                lease = await self._claim(
                    scope, "browser:" + browser_id + ":context", binding=binding
                )
                observed = await self.resources.observe(
                    scope["owner"],
                    lease["id"],
                    scope["taskId"],
                    scope["runId"],
                    lease["lease_epoch"],
                    hashlib.sha256(browser_id.encode()).hexdigest(),
                    {"browserId": browser_id},
                )
                try:
                    try:
                        await self.tabs.make_room(capabilities)
                    except DomainError as exc:
                        if exc.code != "BROWSER_TAB_BUDGET_EXCEEDED":
                            raise
                        await self._tab_budget_exhausted(scope, binding, browser_id, capabilities)
                    result = await self._perform(
                        scope,
                        lease,
                        observed,
                        binding,
                        "new",
                        [],
                        browser_id=browser_id,
                        phase="create",
                    )
                    target_id = json.loads(result["output"])["targetId"]
                    await self.tabs.track(scope["owner"], browser_id, target_id)
                finally:
                    try:
                        await self.resources.release(
                            scope["owner"],
                            lease["id"],
                            scope["taskId"],
                            scope["runId"],
                            lease["lease_epoch"],
                        )
                    except DomainError:
                        pass
            if not isinstance(target_id, str) or not re.fullmatch(
                r"[A-Za-z0-9_-]{1,128}", target_id
            ):
                raise DomainError("BROWSER_DRIVER_PROTOCOL_INVALID", 503)
            lease = await self._claim(
                scope,
                "browser:" + browser_id + ":target:" + target_id,
                created=not args.get("targetId"),
                binding=binding,
            )
        try:
            opened = await self.observe({"resourceId": lease["id"]}, binding)
        except (DomainError, OSError):
            return {
                "resourceId": lease["id"],
                "opened": True,
                "navigationPending": not args.get("targetId") and url != "about:blank",
                "error": "BROWSER_OBSERVATION_UNAVAILABLE",
            }
        if not args.get("targetId") and url != "about:blank":
            try:
                return await self.act(
                    {"observationId": opened["observation"]["id"], "kind": "goto", "url": url},
                    binding,
                    phase="navigate",
                )
            except DomainError as exc:
                if not exc.code.startswith("CHROME_NAVIGATION_"):
                    raise
                # Keep the newly owned tab addressable after failed initial navigation.
                return {
                    "resourceId": lease["id"],
                    "opened": True,
                    "navigationFailed": True,
                    "error": exc.code,
                }
        return opened

    @passive_cancel_boundary
    async def observe(self, args, binding):
        scope = await self.resources.scope(binding)
        resource = await self.resources.resource(scope, args["resourceId"])
        browser_id, target_id = self._target(resource)
        resource = await self._claim(scope, resource["resource_key"], binding=binding)
        failure_key = (
            "browser-observation-failed:"
            + hashlib.sha256(
                encoded(
                    [scope["taskId"], scope["runId"], resource["id"], resource["scene_epoch"]]
                ).encode()
            ).hexdigest()
        )
        if binding.get("role") == "research" and await self.db.call(
            lambda db: row(db, "SELECT id FROM events WHERE event_key=?", (failure_key,))
        ):
            retry_key = failure_key + ":retry"
            await self._unavailable_source(
                scope,
                binding,
                retry_key,
                {"resourceId": resource["id"], "sceneEpoch": resource["scene_epoch"]},
            )
        path = self.captures / (identity() + ".png")
        try:
            try:
                body = await self._cli(
                    "observe",
                    "--target",
                    target_id,
                    "--screenshot",
                    str(path),
                    browser_id=browser_id,
                    # Optional frames must release the observer queue so DOM evidence can continue.
                    readiness_wait_ms=5000,
                )
            except DomainError as exc:
                if exc.code not in {"CHROME_OBSERVATION_TIMEOUT", "CHROME_SCENE_CHANGED"}:
                    raise
                body = await self._cli(
                    "observe", "--target", target_id, browser_id=browser_id, readiness_wait_ms=5000
                )
                body, _ = self._observation(body, None)
                body["screenshotError"] = exc.code
                observed = await self.resources.observe(
                    scope["owner"],
                    resource["id"],
                    scope["taskId"],
                    scope["runId"],
                    resource["lease_epoch"],
                    body["signature"],
                    body,
                )
                return {"observation": self._view(observed), "artifactRefs": []}
            body, screenshot = self._observation(body, path)
            image = await asyncio.to_thread(self._read_capture, path, self.artifacts.max_bytes)
            if (
                image[:8] != b"\x89PNG\r\n\x1a\n"
                or len(image) < 24
                or struct.unpack(">II", image[16:24]) != (screenshot["width"], screenshot["height"])
            ):
                raise DomainError("BROWSER_SCREENSHOT_INVALID", 503)
            artifact = await self.artifacts.put(
                scope["owner"],
                image,
                mime_type="image/png",
                name="browser-observation.png",
                task_id=scope["taskId"],
                message_id=binding.get("assistantMessageId"),
                metadata={
                    "source": "browser",
                    "resourceId": resource["id"],
                    "signature": body["signature"],
                    **screenshot,
                },
            )
            body.update(screenshotRef=artifact["id"], screenshot=screenshot)
            observed = await self.resources.observe(
                scope["owner"],
                resource["id"],
                scope["taskId"],
                scope["runId"],
                resource["lease_epoch"],
                body["signature"],
                body,
            )
            return {"observation": self._view(observed), "artifactRefs": [artifact]}
        except DomainError as exc:
            if binding.get("role") == "research" and exc.code in {
                "BROWSER_DRIVER_UNAVAILABLE",
                "CHROME_OBSERVATION_TIMEOUT",
                "CHROME_TARGET_NOT_FOUND",
            }:
                await self.db.call(
                    lambda db, code=exc.code: event(
                        db,
                        binding["conversation"],
                        "resource.observation_failed",
                        {
                            "resourceId": resource["id"],
                            "sceneEpoch": resource["scene_epoch"],
                            "error": code,
                        },
                        key=failure_key,
                        task_id=scope["taskId"],
                        turn_id=binding.get("turnId"),
                    ),
                    write=True,
                )
            raise
        finally:
            await asyncio.to_thread(path.unlink, missing_ok=True)

    @passive_cancel_boundary
    async def act(self, args, binding, *, phase="act"):
        scope = await self.resources.scope(binding, input_action=True)
        observed = await self.resources.observation(scope, args["observationId"])
        resource = await self.resources.resource(scope, observed["resource_id"])
        browser_id, target_id = self._target(resource)
        body = json.loads(observed["body_json"])
        choice = args["kind"]
        arguments = ["--target", target_id]
        if choice in {"click", "fill", "type", "upload"}:
            arguments += [args["selector"]]
        if choice in {"fill", "type"}:
            arguments += [args["text"]]
        if choice == "upload":
            workspace = binding.get("workspace") or {}
            directory = workspace.get("directory")
            if not isinstance(directory, str) or not Path(directory).is_absolute():
                raise DomainError("TASK_WORKSPACE_REQUIRED")
            path = args.get("path")
            if not isinstance(path, str) or not Path(path).is_absolute() or "\0" in path:
                raise DomainError("INVALID_FILE_PATH")
            root = Path(directory).resolve()
            requested = Path(os.path.normpath(path))
            if root not in requested.parents:
                raise DomainError("WORKSPACE_OUTSIDE_CONFIGURED_ROOTS")
            arguments += [str(requested), "--file-root", str(root)]
            if args.get("sha256"):
                arguments += ["--expected-file-sha256", args["sha256"]]
            if self.artifacts.max_bytes:
                arguments += ["--max-file-bytes", str(self.artifacts.max_bytes)]
        if choice == "press":
            arguments += [args["key"]]
        if choice == "goto":
            parsed = urlsplit(args["url"])
            if (
                parsed.scheme not in {"http", "https"}
                or not parsed.hostname
                or parsed.username
                or parsed.password
            ):
                raise DomainError("BROWSER_URL_INVALID")
            arguments += [args["url"], "--wait-until", "domcontentloaded"]
        result = await self._perform(
            scope,
            resource,
            {
                "id": observed["id"],
                "sceneEpoch": observed["scene_epoch"],
                "lease_epoch": observed["lease_epoch"],
            },
            binding,
            choice,
            arguments,
            browser_id=browser_id,
            signature=body.get("navigationSignature", body["signature"])
            if choice == "goto"
            else body["signature"],
            phase=phase,
        )
        action = {"operationId": result["operationId"], "state": "succeeded"}
        if choice == "upload":
            try:
                selection = json.loads(result["output"])
                if selection.get("selected") is not True or not isinstance(
                    selection.get("file"), dict
                ):
                    raise ValueError
            except (ValueError, KeyError, TypeError, AttributeError):
                raise DomainError("BROWSER_DRIVER_PROTOCOL_INVALID", 503) from None
            action.update(selected=True, file=selection["file"])
        recovery = {}
        if result["driverState"] == "unknown":
            action.update(state="unknown", inputStopped=True, outcomeKnown=False)
            recovery = {
                "navigationRecoveryAvailable": True,
                "recovery": "Navigation input has stopped, but its original outcome remains unknown. "
                "Read the current observation before choosing an accessible source in the same tab. "
                "Do not replay form submissions or assert facts without fresh retrieval evidence.",
            }
        try:
            after = await self.observe({"resourceId": resource["id"]}, binding)
            return {
                **after,
                **recovery,
                "action": action,
                "needsVerification": True,
            }
        except (DomainError, OSError, KeyError):
            if recovery:
                recovery["recovery"] = (
                    "Navigation input has stopped, but its original outcome remains unknown and this page "
                    "cannot currently be observed. Do not reopen the same URL or repeat failed observation calls. "
                    "For this read-only lookup, another relevant public source may be opened in a new task-owned tab; "
                    "keep this failure and verify facts from the new source. Human takeover and unknown writes still stop input."
                )
            return {
                "resourceId": resource["id"],
                **recovery,
                "action": action,
                "needsVerification": True,
                "error": "BROWSER_OBSERVATION_UNAVAILABLE",
            }
