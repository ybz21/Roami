import ast
import json
import re
import subprocess
import sys
from collections import Counter
from importlib.util import resolve_name
from os import fsdecode
from pathlib import Path

GO_MODULE = "github.com/ybz21/Roami/"
PYTHON_ROOT = Path("agent-runtime/src")
AGENT_SOURCE = PYTHON_ROOT / "roami_agent"
SHARED_UI_ROOTS = (
    Path("frontend/src/components/swarm"),
    Path("frontend/src/components/agent"),
)
OKR_TOKEN = re.compile(r"okr", re.IGNORECASE)
PRODUCT_SOURCES = {PYTHON_ROOT / name for name in ("roami_okr",)}
PRIVATE_AGENT_LAYERS = {"storage", "dispatch", "server"}
FRAMEWORK_ROOTS = (
    AGENT_SOURCE,
    Path("internal/cli/swarm"),
    Path("internal/agent/execution"),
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


def go_violations(files):
    for file in files:
        if file.suffix == ".go" and file.parts[0] == "backend":
            yield f"{file}: backend/ is reserved for build output"
    candidates = [
        file
        for file in files
        if file.suffix == ".go"
        and file.parts[0] in {"cmd", "internal", "pkg", "plugins"}
    ]
    if not candidates:
        return
    reader = Path(__file__).resolve().with_name("arch-boundary-go.go")
    output = subprocess.check_output(
        ["go", "run", reader],
        input=json.dumps([str(file) for file in candidates]),
        text=True,
    )
    for entry in map(json.loads, output.splitlines()):
        file, line, target = entry["file"], entry["line"], entry["path"]
        if not target.startswith(GO_MODULE):
            continue
        local_target = target.removeprefix(GO_MODULE)
        target_layer = local_target.split("/")[0]
        layer = Path(file).parts[0]
        location = f"{file}:{line}"
        if (
            layer in {"pkg", "plugins"}
            and target_layer == "internal"
            and (file, local_target) not in GO_PUBLIC_BASELINE
        ):
            yield f"{location}: {layer}/ cannot import {target}"
        if target_layer == "backend":
            yield f"{location}: {layer}/ cannot import {target}"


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


def framework_violations(files):
    for file in files:
        if file != FRAMEWORK_PROXY and not any(
            root in file.parents for root in FRAMEWORK_ROOTS
        ):
            continue
        try:
            source = file.read_text(encoding="utf-8")
        except UnicodeDecodeError:
            continue
        path_match = BUSINESS_TERMS.search(file.as_posix())
        if path_match:
            yield f"{file}: framework path contains prohibited term {path_match.group()}"
        for line, content in enumerate(source.splitlines(), 1):
            for match in BUSINESS_TERMS.finditer(content):
                yield f"{file}:{line}: framework contains prohibited term {match.group()}"


def promotion_residue_violations(files):
    for file in files:
        if file not in PROMOTION_FILES and not any(
            root == file or root in file.parents for root in PROMOTION_ROOTS
        ):
            continue
        try:
            source = file.read_text(encoding="utf-8")
        except UnicodeDecodeError:
            continue
        path_match = PROMOTION_TERMS.search(file.as_posix())
        if path_match:
            yield f"{file}: project business path term {path_match.group()}"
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
        if not any(root in file.parents for root in SHARED_UI_ROOTS):
            continue
        if OKR_TOKEN.search(file.read_text(encoding="utf-8", errors="replace")):
            yield f"{file}: shared swarm/agent UI must not reference OKR identifiers, routes, error codes, classes or i18n keys"


def main():
    entries = repository_entries()
    paths = [path for path in entries if path.is_file()]
    files = [file for file in paths if file.suffix in SOURCE_EXTENSIONS]
    violations = [
        *go_violations(files),
        *python_violations(files),
        *promotion_residue_violations(paths),
        *skill_layer_violations(entries),
        *name_violations(files),
        *framework_violations(paths),
        *frontend_zero_okr_violations(files),
    ]
    if violations:
        print("\n".join(violations), file=sys.stderr)
        return 1
    print("Architecture boundary audit passed")
    return 0


if __name__ == "__main__":
    sys.exit(main())
