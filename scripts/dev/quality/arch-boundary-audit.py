import ast
import json
import re
import subprocess
import sys
from bisect import bisect_right
from collections import Counter, deque
from importlib.util import resolve_name
from os import fsdecode
from pathlib import Path

GO_MODULE = "github.com/ybz21/Roami/"
GO_MODULE_ROOT = GO_MODULE.rstrip("/")
GO_SKIP_DIRS = {"vendor", "dist", "node_modules", "backend"}
PYTHON_ROOT = Path("agent-runtime/src")
AGENT_SOURCE = PYTHON_ROOT / "roami_agent"
SHARED_UI_ROOTS = (
    Path("frontend/src/components/swarm"),
    Path("frontend/src/components/agent"),
)
LOCALE_ROOT = Path("frontend/src/i18n/locales")
OKR_LOCALES = {LOCALE_ROOT / locale / "okr.ts" for locale in ("en-US", "zh-CN")}
OKR_LOCALE_IMPORTS = {
    LOCALE_ROOT / f"{locale}.ts": {f"import okr from './{locale}/okr'", "...okr,"}
    for locale in ("en-US", "zh-CN")
}
TEAM_COPY_ROOTS = (
    *SHARED_UI_ROOTS,
    LOCALE_ROOT,
    AGENT_SOURCE / "replies",
    Path("internal/cli/swarm"),
)
OKR_TOKEN = re.compile(r"okr", re.IGNORECASE)
PRODUCT_SOURCES = {PYTHON_ROOT / name for name in ("roami_okr",)}
PRIVATE_AGENT_LAYERS = {"storage", "dispatch", "server"}
FRAMEWORK_ROOTS = (
    AGENT_SOURCE,
    Path("internal/cli/swarm"),
    Path("internal/agent/execution"),
    Path("internal/agents"),
    Path("internal/session/driver"),
    Path("internal/session/recovery"),
)
FRAMEWORK_PROXY = Path("internal/server/agent-runtime.go")
PROMOTION_TERMS = re.compile(r"roami_publication|bilibili|x_channel", re.IGNORECASE)
PROMOTION_ROOTS = (
    Path("agent-runtime"),
    Path("internal/okr/skills/okr-development"),
    Path("scripts/build"),
)
PROMOTION_FILES = {
    Path("install.sh"),
    Path("scripts/dev/quality/agent-wheel-check.sh"),
}
SQL_STATEMENT = re.compile(
    r"^\s*(?:SELECT|WITH|INSERT|UPDATE|DELETE|PRAGMA|ALTER|CREATE|DROP|REPLACE)\b",
    re.IGNORECASE,
)
BUSINESS_TERMS = re.compile(
    r"okr|bilibili|x_channel|reviewedPublications|daily-operations", re.IGNORECASE
)
LEDGER_OWNERS = (Path("agent-runtime/migrations"), AGENT_SOURCE / "storage")
LEDGER_TABLES = (
    "swarm_goal_pulse",
    "swarm_goal_schedules",
    "swarm_schedule_occurrences",
    "swarm_pulse_events",
    "swarm_pulse_admissions",
    "tool_call_reconciliations",
    "workspace_reservations",
    "approval_gate_decisions",
    "approval_gate_claims",
    "approval_gate_events",
    "swarm_member_health",
    "context_rollover_checkpoints",
    "swarm_recovery_attempts",
)
LEDGER_NAME = r"\b(?:" + "|".join(LEDGER_TABLES) + r")\b"
LEDGER_REFERENCE = re.compile(LEDGER_NAME, re.IGNORECASE)
LEDGER_STORAGE_MODULES = {
    "swarm_goal_pulse",
    "swarm_goal_schedules",
    "swarm_member_health",
    "swarm_recovery_attempts",
    "workspace_reservations",
}
# These suites inspect or seed isolated databases to exercise persistence and recovery.
LEDGER_TESTS = {
    Path("agent-runtime/tests") / f"test_{name}.py"
    for name in (
        "approval_gate",
        "context_rollover",
        "external_action_reconciliation",
        "persistent_goal_north_star",
        "persistent_goal_redlines",
        "preflight_gate",
        "swarm_context_rollover",
        "swarm_goal_pulse",
        "swarm_goal_schedules",
        "swarm_member_health",
        "swarm_pulse_view",
    )
}
WHEEL_SCHEMA_PROBE = Path("scripts/dev/quality/agent-wheel-check.sh")
AUDIT_SOURCES = {
    Path("scripts/dev/quality") / name
    for name in ("arch-boundary-audit.py", "arch-boundary-audit-test.py")
}
LEDGER_DESIGN_DOCS = {
    Path("docs/design/20261206-persistent-goal-runtime") / name
    for name in ("README.md", "roadmap.md", "tech.html")
}
SQL_LITERAL_JOIN = re.compile(
    r"""(?P<quote>'''|\"\"\"|['"\x60])(?:[ \t]*(?:\+|\\)[ \t\r\n]*"""
    r"""(?:[fFrRuUbB]{0,2})(?:'''|\"\"\"|['"\x60])|[ \t\r\n]+[fFrRuUbB]{0,2}(?P=quote))"""
)
SOURCE_ESCAPE = re.compile(
    r"\\(?:[nrtbfv]|[0-7]{1,3}|x[0-9a-fA-F]{2}|u[0-9a-fA-F]{4}|U[0-9a-fA-F]{8})"
)
SQL_GAP = r"(?:\s|/\*.*?\*/|--[^\n]*\n)+"
SQL_CONFLICT = rf"(?:OR{SQL_GAP}(?:ABORT|FAIL|IGNORE|REPLACE|ROLLBACK){SQL_GAP})?"
SQL_EXISTS = rf"(?:IF{SQL_GAP}(?:NOT{SQL_GAP})?EXISTS{SQL_GAP})?"
SQL_IDENT = r"""(?:\\?["']|\x60|\[)?\w+(?:\\?["']|\x60|\])?"""
SQL_TARGET = rf"""(?:{SQL_IDENT}\s*\.\s*)?(?:\\?["']|\x60|\[)?(?P<table>{LEDGER_NAME})"""
LEDGER_WRITE = re.compile(
    rf"\b(?:INSERT{SQL_GAP}{SQL_CONFLICT}INTO|UPDATE{SQL_GAP}{SQL_CONFLICT}"
    rf"|DELETE{SQL_GAP}FROM|REPLACE{SQL_GAP}INTO|MERGE{SQL_GAP}INTO"
    rf"|(?:ALTER|DROP){SQL_GAP}TABLE{SQL_GAP}{SQL_EXISTS}"
    rf"|CREATE{SQL_GAP}(?:(?:TEMP|TEMPORARY|VIRTUAL){SQL_GAP})?TABLE{SQL_GAP}{SQL_EXISTS}"
    rf"|TRUNCATE{SQL_GAP}(?:TABLE{SQL_GAP})?"
    rf"|CREATE{SQL_GAP}(?:UNIQUE{SQL_GAP})?INDEX{SQL_GAP}{SQL_EXISTS}{SQL_IDENT}{SQL_GAP}ON)"
    rf"(?:{SQL_GAP})?{SQL_TARGET}",
    re.IGNORECASE | re.DOTALL,
)
SOURCE_EXTENSIONS = {
    ".css",
    ".go",
    ".py",
    ".pyi",
    ".sh",
    ".bash",
    ".ts",
    ".tsx",
    ".js",
    ".jsx",
    ".mjs",
    ".cjs",
    ".mts",
    ".cts",
}
GENERIC_NAMES = {"helpers", "utils", "common", "misc", "shared"}

GO_PUBLIC_BASELINE = set()
STORAGE_BASELINE = ()
NAME_BASELINE = set()
GO_NAME_BASELINE = set()
GO_FILE_SUFFIXES = re.compile(
    r"(?:_(?:aix|android|darwin|dragonfly|freebsd|illumos|ios|js|linux|netbsd|openbsd|"
    r"plan9|solaris|wasip1|windows|other|386|amd64|arm|arm64|loong64|mips|mipsle|mips64|"
    r"mips64le|ppc64|ppc64le|riscv64|s390x|wasm|test))+$"
)


def repository_entries():
    files = subprocess.check_output(
        ["git", "ls-files", "-z", "-co", "--exclude-standard"]
    )
    return sorted(
        {
            path
            for name in fsdecode(files).split("\0")
            if name and ((path := Path(name)).is_file() or path.is_symlink())
        }
    )


API_DRIVER_FORBIDDEN = (
    "internal/terminal",
    "internal/session/host",
    "internal/session/ipc",
    "internal/session/driver/term",
    "internal/agents",
    "internal/agent/execution",
)


def matches_go_package(target, prefix):
    return target == prefix or target.startswith(prefix + "/")


def is_api_driver_forbidden(local_target):
    return any(
        matches_go_package(local_target, forbidden)
        for forbidden in API_DRIVER_FORBIDDEN
    )


def go_layer_violations(file, line, local_target, target):
    source_pkg = Path(file).parent.as_posix()
    location = f"{file}:{line}"

    # 1. Layer 1 driver contract must stay independent of concrete drivers and Layer 3 agents.
    if source_pkg == "internal/session/driver" and any(
        matches_go_package(local_target, forbidden)
        for forbidden in (
            "internal/session/driver/term",
            "internal/session/driver/api",
            "internal/agents",
        )
    ):
        yield f"{location}: internal/session/driver contract cannot import {target}"

    # 2. Layer 1 built-in API driver must have zero PTY/terminal/term-driver/execution/CLI-agent coupling.
    if matches_go_package(source_pkg, "internal/session/driver/api") and is_api_driver_forbidden(local_target):
        yield f"{location}: internal/session/driver/api cannot import {target}"

    # 3. Layer 3 concrete agent packages are strictly isolated from peer agents,
    # agent registry/execution orchestrators, and upper/API layers.
    if source_pkg.startswith("internal/agents/"):
        agent_kind = source_pkg.split("/")[2]
        cross_agent = local_target == "internal/agents" or (
            local_target.startswith("internal/agents/")
            and local_target.split("/")[2] != agent_kind
        )
        orchestrator_back_edge = local_target in {
            "internal/agent",
            "internal/agent/execution",
        }
        if (
            cross_agent
            or orchestrator_back_edge
            or any(
                matches_go_package(local_target, forbidden)
                for forbidden in (
                    "internal/agent/execution/structured",
                    "internal/server",
                    "internal/api",
                    "internal/session/driver/api",
                )
            )
        ):
            yield f"{location}: internal/agents/{agent_kind} cannot import {target}"

    # 4. Layer 2 terminal substrate cannot depend upward on Layer 3 agents or Layer 1 drivers.
    if matches_go_package(source_pkg, "internal/terminal") and any(
        matches_go_package(local_target, forbidden)
        for forbidden in (
            "internal/agents",
            "internal/session/driver",
        )
    ):
        yield f"{location}: internal/terminal cannot import {target}"

    # 5. Layer 1 recovery primitives cannot depend upward on server or HTTP API packages.
    if matches_go_package(source_pkg, "internal/session/recovery") and any(
        matches_go_package(local_target, forbidden)
        for forbidden in (
            "internal/server",
            "internal/api",
        )
    ):
        yield f"{location}: internal/session/recovery cannot import {target}"

    # 6. Storage layer packages stay path-neutral and must not import internal/runtime.
    if (
        matches_go_package(source_pkg, "internal/storage")
        or matches_go_package(source_pkg, "internal/metadb")
    ) and matches_go_package(local_target, "internal/runtime"):
        yield f"{location}: {source_pkg} cannot import {target}"

    # 7. HTTP API packages must route root session operations through internal/application.
    if matches_go_package(source_pkg, "internal/api") and local_target == "internal/session":
        yield f"{location}: {source_pkg} cannot import {target}"

    # 8. Roami City (internal/api/town) is strictly isolated: only internal/api/wiring.go
    # and internal/api/town itself may import internal/api/town, and town cannot import other internal/* packages.
    if (
        matches_go_package(local_target, "internal/api/town")
        and Path(file).as_posix() != "internal/api/wiring.go"
        and not matches_go_package(source_pkg, "internal/api/town")
    ):
        yield f"{location}: only internal/api/wiring.go may import {target}"
    if (
        matches_go_package(source_pkg, "internal/api/town")
        and local_target.startswith("internal/")
        and not matches_go_package(local_target, "internal/api/town")
    ):
        yield f"{location}: internal/api/town cannot import host package {target}"


def local_go_package(target):
    if target == GO_MODULE_ROOT:
        return "."
    if target.startswith(GO_MODULE):
        return target.removeprefix(GO_MODULE)
    return None


def is_auditable_go_file(file):
    if file.suffix != ".go":
        return False
    return not any(
        part in GO_SKIP_DIRS or part.startswith(".")
        for part in file.parts[:-1]
    )


def api_driver_transitive_violations(entries):
    # Build directed package graph across all repository Go packages (including module root '.')
    # from non-test Go files to mirror compiler transitive reachability.
    graph = {}
    api_edges = []
    for entry in entries:
        file, line, target = entry["file"], entry["line"], entry["path"]
        local_target = local_go_package(target)
        if local_target is None:
            continue
        source_pkg = Path(file).parent.as_posix()
        if not file.endswith("_test.go"):
            graph.setdefault(source_pkg, set()).add(local_target)
        if matches_go_package(source_pkg, "internal/session/driver/api") and not is_api_driver_forbidden(local_target):
            api_edges.append((file, line, source_pkg, local_target))

    ordered_graph = {pkg: sorted(deps) for pkg, deps in graph.items()}
    for file, line, source_pkg, first_hop in api_edges:
        visited = {source_pkg, first_hop}
        queue = deque([[source_pkg, first_hop]])
        while queue:
            chain = queue.popleft()
            current = chain[-1]
            found = False
            for neighbor in ordered_graph.get(current, ()):
                next_chain = [*chain, neighbor]
                if is_api_driver_forbidden(neighbor):
                    yield (
                        f"{file}:{line}: internal/session/driver/api transitively imports "
                        f"forbidden package via {' -> '.join(next_chain)}"
                    )
                    found = True
                    break
                if neighbor not in visited:
                    visited.add(neighbor)
                    queue.append(next_chain)
            if found:
                break


def go_violations(files):
    for file in files:
        if file.suffix == ".go" and file.parts[0] == "backend":
            yield f"{file}: backend/ is reserved for build output"
    candidates = [file for file in files if is_auditable_go_file(file)]
    if not candidates:
        return
    reader = Path(__file__).resolve().with_name("arch-boundary-go.go")
    output = subprocess.check_output(
        ["go", "run", reader],
        input=json.dumps([str(file) for file in candidates]),
        text=True,
    )
    entries = [json.loads(raw) for raw in output.splitlines()]
    for entry in entries:
        file, line, target = entry["file"], entry["line"], entry["path"]
        local_target = local_go_package(target)
        if local_target is None:
            continue
        target_layer = local_target.split("/")[0]
        parts = Path(file).parts
        layer = parts[0] if len(parts) > 1 else "."
        location = f"{file}:{line}"
        if (
            layer in {"pkg", "plugins"}
            and target_layer == "internal"
            and (file, local_target) not in GO_PUBLIC_BASELINE
        ):
            yield f"{location}: {layer}/ cannot import {target}"
        if target_layer == "backend":
            yield f"{location}: {layer}/ cannot import {target}"
        yield from go_layer_violations(file, line, local_target, target)
    yield from api_driver_transitive_violations(entries)


def python_imports(file):
    package = ".".join(file.parent.relative_to(PYTHON_ROOT).parts)
    tree = ast.parse(file.read_bytes(), filename=str(file))
    dynamic = {"__import__", "importlib.import_module"}
    for node in ast.walk(tree):
        if isinstance(node, ast.ImportFrom) and node.module == "importlib":
            dynamic.update(
                alias.asname or alias.name
                for alias in node.names
                if alias.name == "import_module"
            )
        elif isinstance(node, ast.Import):
            dynamic.update(
                f"{alias.asname}.import_module"
                for alias in node.names
                if alias.name == "importlib" and alias.asname
            )
    for node in ast.walk(tree):
        if (
            isinstance(node, ast.Call)
            and node.args
            and ast.unparse(node.func) in dynamic
        ):
            value = node.args[0]
            if isinstance(value, ast.Constant) and isinstance(value.value, str):
                target = value.value
                if target.startswith("."):
                    origin = node.args[1] if len(node.args) > 1 else None
                    target = resolve_name(
                        target,
                        origin.value if isinstance(origin, ast.Constant) else package,
                    )
                yield node.lineno, target
        if isinstance(node, ast.Import):
            for alias in node.names:
                yield alias.lineno, alias.name
        elif isinstance(node, ast.ImportFrom):
            module = node.module or ""
            if node.level:
                module = resolve_name("." * node.level + module, package)
            if module == "roami_agent":
                for alias in node.names:
                    yield alias.lineno, f"{module}.{alias.name}"
            else:
                yield node.lineno, module


def application_sql_violations(file):
    tree = ast.parse(file.read_bytes(), filename=str(file))
    for node in ast.walk(tree):
        if not (
            isinstance(node, ast.Call)
            and isinstance(node.func, ast.Attribute)
            and node.func.attr in {"execute", "executemany", "executescript"}
            and node.args
        ):
            continue
        statement = node.args[0]
        if (
            isinstance(statement, ast.Constant)
            and isinstance(statement.value, str)
            and SQL_STATEMENT.match(statement.value)
        ):
            yield f"{file}:{node.lineno}: application must use the public persistence contract"


def python_violations(files):
    remaining = Counter(STORAGE_BASELINE)
    for file in files:
        if file.suffix not in {".py", ".pyi"}:
            continue
        if any(source in file.parents for source in PRODUCT_SOURCES):
            for line, target in python_imports(file):
                parts = target.split(".")
                if (
                    len(parts) > 1
                    and parts[0] == "roami_agent"
                    and parts[1] in PRIVATE_AGENT_LAYERS
                ):
                    yield f"{file}:{line}: application cannot import private module {target}"
            yield from application_sql_violations(file)
            continue
        if AGENT_SOURCE not in file.parents:
            continue
        relative = file.relative_to(AGENT_SOURCE)
        layer = relative.parts[0]
        for line, target in python_imports(file):
            location = f"{file}:{line}"
            if target.split(".")[0] in {"roami_okr", "roami_publication"}:
                yield f"{location}: roami_agent cannot import {target}"
            if not target.startswith("roami_agent."):
                continue
            local_target = target.removeprefix("roami_agent.")
            target_layer = local_target.split(".")[0]
            if layer == "protocol" and target_layer != "protocol":
                yield f"{location}: roami_agent.protocol cannot import {target}"
            if layer == "storage" and target_layer not in {"storage", "protocol"}:
                entry = (str(relative.relative_to("storage")), local_target)
                if remaining[entry]:
                    remaining[entry] -= 1
                else:
                    yield f"{location}: new roami_agent.storage upward import of {target}"


def _root_prefixes(roots):
    return tuple(f"{root.as_posix()}/" for root in roots)


FRAMEWORK_PREFIXES = _root_prefixes(FRAMEWORK_ROOTS)
PROMOTION_PREFIXES = _root_prefixes(PROMOTION_ROOTS)
LEDGER_OWNER_PREFIXES = _root_prefixes(LEDGER_OWNERS)
FRONTEND_OKR_PREFIXES = _root_prefixes((*SHARED_UI_ROOTS, LOCALE_ROOT))
TEAM_COPY_PREFIXES = _root_prefixes(TEAM_COPY_ROOTS)


def framework_violations(files):
    for file in files:
        posix = file.as_posix()
        if file != FRAMEWORK_PROXY and not posix.startswith(FRAMEWORK_PREFIXES):
            continue
        try:
            source = file.read_text(encoding="utf-8")
        except UnicodeDecodeError:
            continue
        path_match = BUSINESS_TERMS.search(posix)
        if path_match:
            yield f"{file}: framework path contains prohibited term {path_match.group()}"
        if not BUSINESS_TERMS.search(source):
            continue
        for line, content in enumerate(source.splitlines(), 1):
            for match in BUSINESS_TERMS.finditer(content):
                yield f"{file}:{line}: framework contains prohibited term {match.group()}"


def promotion_residue_violations(files):
    for file in files:
        posix = file.as_posix()
        if file not in PROMOTION_FILES and not posix.startswith(PROMOTION_PREFIXES):
            continue
        try:
            source = file.read_text(encoding="utf-8")
        except UnicodeDecodeError:
            continue
        path_match = PROMOTION_TERMS.search(posix)
        if path_match:
            yield f"{file}: project business path term {path_match.group()}"
        if not PROMOTION_TERMS.search(source):
            continue
        for line, content in enumerate(source.splitlines(), 1):
            match = PROMOTION_TERMS.search(content)
            if match:
                yield f"{file}:{line}: project business term {match.group()}"


def skill_layer_violations(files):
    for file in files:
        if file.parts[0] != "skills":
            continue
        if "okr-development" in file.parts[1:]:
            yield f"{file}: OKR authoring Skill belongs under internal/okr/skills/"
        if file.suffix == ".go":
            yield f"{file}: skills/ cannot contain Go source"


def name_violations(files):
    for file in files:
        stem = re.sub(r"^(?:test_)|(?:[._](?:test|spec))$", "", file.stem)
        # Descriptive test names may refer to a grandfathered module or behavior.
        tokens = {stem} if stem != file.stem else set(re.split(r"[._-]", stem))
        if (
            GENERIC_NAMES.intersection((*file.parts[:-1], *tokens))
            and str(file) not in NAME_BASELINE
        ):
            yield f"{file}: use a domain-specific source name instead of helpers/utils/common/misc/shared"
        if file.suffix == ".go" and str(file) not in GO_NAME_BASELINE:
            go_stem = GO_FILE_SUFFIXES.sub("", file.stem)
            if "-" in go_stem and "_" in go_stem:
                yield f"{file}: Go source name mixes hyphens and underscores"


def frontend_zero_okr_violations(files):
    for file in files:
        if file in OKR_LOCALES or not file.as_posix().startswith(FRONTEND_OKR_PREFIXES):
            continue
        imports = OKR_LOCALE_IMPORTS.get(file, ())
        source = file.read_text(encoding="utf-8", errors="replace")
        if "okr" not in source.lower():
            continue
        for line, content in enumerate(source.splitlines(), 1):
            if content.strip() not in imports and OKR_TOKEN.search(content):
                yield f"{file}:{line}: shared swarm/agent UI must not reference OKR identifiers, routes, error codes, classes or i18n keys"


def team_copy_violations(files):
    for file in files:
        if file.as_posix().startswith(TEAM_COPY_PREFIXES):
            source = file.read_text(encoding="utf-8", errors="replace")
            if "蜂群" not in source:
                continue
            for line, content in enumerate(source.splitlines(), 1):
                if "蜂群" in content:
                    yield f"{file}:{line}: use 团队 in place of 蜂群"


def join_sql_literals(source):
    # Keep the source offsets of statements that span several literals.
    parts = []
    joins, removed = [0], [0]
    start = 0
    for match in SQL_LITERAL_JOIN.finditer(source):
        parts.append(source[start : match.start()])
        joins.append(match.start() - removed[-1])
        removed.append(removed[-1] + len(match.group()))
        start = match.end()
    parts.append(source[start:])
    return "".join(parts), joins, removed


def ledger_violations(files):
    for file in files:
        if file in LEDGER_TESTS or file in LEDGER_DESIGN_DOCS or file in AUDIT_SOURCES or file.as_posix().startswith(LEDGER_OWNER_PREFIXES):
            continue
        try:
            source = file.read_text(encoding="utf-8")
        except UnicodeDecodeError:
            continue
        yield from ledger_source_violations(file, source)


def storage_import_offsets(file, source, line_starts):
    def text_offset(node):
        start = line_starts[node.lineno - 1]
        end = line_starts[node.lineno] if node.lineno < len(line_starts) else len(source)
        # Python AST columns count UTF-8 bytes.
        return start + len(source[start:end].encode()[: node.col_offset].decode())

    for node in ast.walk(ast.parse(source, filename=str(file))):
        if not isinstance(node, ast.ImportFrom) or node.level or not node.module:
            continue
        if node.module == "roami_agent.storage":
            for alias in node.names:
                if alias.name in LEDGER_STORAGE_MODULES:
                    yield text_offset(alias)
        else:
            package, _, module = node.module.rpartition(".")
            if package == "roami_agent.storage" and module in LEDGER_STORAGE_MODULES:
                offset = source.find(module, text_offset(node), text_offset(node.names[0]))
                if offset != -1:
                    yield offset


def ledger_source_violations(file, source):
    # A literal escape must delimit SQL tokens without moving their source positions.
    view = SOURCE_ESCAPE.sub(lambda match: " " * len(match[0]), source) if "\\" in source else source
    low_view = view.lower()
    source_references = (
        list(LEDGER_REFERENCE.finditer(view))
        if any(table in low_view for table in LEDGER_TABLES)
        else []
    )
    if "'" in view or '"' in view or "`" in view:
        sql, joins, removed = join_sql_literals(view)
        if len(joins) > 1:
            low_sql = sql.lower()
            joined_references = (
                list(LEDGER_REFERENCE.finditer(sql))
                if any(table in low_sql for table in LEDGER_TABLES)
                else []
            )
        else:
            joined_references = source_references
    else:
        sql, joins, removed = view, [0], [0]
        joined_references = source_references
    if not source_references and not joined_references:
        return
    writes = list(LEDGER_WRITE.finditer(sql)) if joined_references else []

    line_starts = [0, *(match.end() for match in re.finditer("\n", source))]

    def original_offset(offset):
        return offset + removed[bisect_right(joins, offset) - 1]

    if file != WHEEL_SCHEMA_PROBE:
        imports = set()
        if AGENT_SOURCE in file.parents and file.suffix in {".py", ".pyi"}:
            imports.update(storage_import_offsets(file, source, line_starts))
        references = {
            (match.start(), match.group()) for match in source_references
        } | {
            (original_offset(match.start()), match.group()) for match in joined_references
        }
        for line, table in dict.fromkeys(
            (bisect_right(line_starts, start), table)
            for start, table in sorted(references)
            if start not in imports
        ):
            yield f"{file}:{line}: persistent goal ledger table {table} is private to storage"
    for match in writes:
        line = bisect_right(line_starts, original_offset(match.start()))
        yield f"{file}:{line}: persistent goal ledger write to {match['table']} requires a storage or migration owner"


TOWN_THREE_IMPORT_RE = re.compile(r"""(?:from\s+|import\s*\(\s*|import\s+)['"]three(?:/[^'"]*)?['"]""")
TOWN_FEATURE_IMPORT_RE = re.compile(r"""(?:from\s+|import\s*\(\s*)['"][^'"]*features/town(?:/[^'"]*)?['"]""")
TOWN_THREE_ALLOWED_FILES = {
    "frontend/src/components/swarm/studio/studio-scene.ts",
}


def town_runtime_violations(files):
    for file in files:
        posix = file.as_posix()
        if posix.startswith("agent-runtime/"):
            try:
                source = file.read_text(encoding="utf-8")
            except UnicodeDecodeError:
                continue
            if "internal/api/town" in source:
                for line, content in enumerate(source.splitlines(), 1):
                    if "internal/api/town" in content:
                        yield f"{file}:{line}: agent-runtime/ cannot reference internal/api/town"
            continue

        if posix.startswith("frontend/src/") and file.suffix in {".ts", ".tsx"} and not posix.startswith("frontend/src/features/town/"):
            try:
                source = file.read_text(encoding="utf-8")
            except UnicodeDecodeError:
                continue
            for line, content in enumerate(source.splitlines(), 1):
                if posix not in TOWN_THREE_ALLOWED_FILES and TOWN_THREE_IMPORT_RE.search(content):
                    yield f"{file}:{line}: only frontend/src/features/town/ may import three"
                if posix != "frontend/src/app/AppRoutes.tsx" and TOWN_FEATURE_IMPORT_RE.search(content):
                    yield f"{file}:{line}: only frontend/src/app/AppRoutes.tsx may lazy-import features/town"


def main():
    entries = repository_entries()
    paths = [path for path in entries if path.is_file()]
    files = [file for file in paths if file.suffix in SOURCE_EXTENSIONS]
    violations = [
        *go_violations(files),
        *python_violations(files),
        *town_runtime_violations(paths),
        *promotion_residue_violations(paths),
        *skill_layer_violations(entries),
        *name_violations(files),
        *framework_violations(paths),
        *frontend_zero_okr_violations(paths),
        *team_copy_violations(paths),
        *ledger_violations(paths),
    ]
    if violations:
        print("\n".join(violations), file=sys.stderr)
        return 1
    print("Architecture boundary audit passed")
    return 0


if __name__ == "__main__":
    sys.exit(main())
