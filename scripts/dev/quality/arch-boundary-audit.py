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
AGENT_SOURCE = Path("agent-runtime/src/roami_agent")
SHARED_UI_ROOTS = (
    Path("frontend/src/components/swarm"),
    Path("frontend/src/components/agent"),
)
OKR_TOKEN = re.compile(r"okr", re.IGNORECASE)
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


def source_files():
    files = subprocess.check_output(["git", "ls-files", "-z", "-co", "--exclude-standard"])
    return sorted(
        {
            path
            for name in fsdecode(files).split("\0")
            if name and (path := Path(name)).suffix in SOURCE_EXTENSIONS and path.is_file()
        }
    )


def go_violations(files):
    for file in files:
        if file.suffix == ".go" and file.parts[0] == "backend":
            yield f"{file}: backend/ is reserved for build output"
    candidates = [
        file
        for file in files
        if file.suffix == ".go" and file.parts[0] in {"cmd", "internal", "pkg", "plugins"}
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
    package = ".".join(("roami_agent", *file.parent.relative_to(AGENT_SOURCE).parts))
    for node in ast.walk(ast.parse(file.read_bytes(), filename=str(file))):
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


def python_violations(files):
    remaining = Counter(STORAGE_BASELINE)
    for file in files:
        if file.suffix not in {".py", ".pyi"} or AGENT_SOURCE not in file.parents:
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
    files = source_files()
    violations = [*go_violations(files), *python_violations(files), *name_violations(files), *frontend_zero_okr_violations(files)]
    if violations:
        print("\n".join(violations), file=sys.stderr)
        return 1
    print("Architecture boundary audit passed")
    return 0


if __name__ == "__main__":
    sys.exit(main())
