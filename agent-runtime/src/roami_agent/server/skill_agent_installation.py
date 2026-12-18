"""Publish reviewed or built-in skill bundles to local Agent discovery directories."""

import os
import re
import shutil
import tempfile
from pathlib import Path, PurePosixPath

from roami_agent.protocol.errors import DomainError
from roami_agent.server.model_settings import ModelSettings
from roami_agent.server.skill_package import materialize_package, package_files

_MCODE_PROFILE_RE = re.compile(r"^[A-Za-z0-9][A-Za-z0-9._-]{0,63}$")


def _mcode_base(home: Path) -> Path:
    explicit = os.environ.get("MINIMAX_DATA_DIR", "").strip()
    if explicit:
        return Path(explicit)
    profile = os.environ.get("MINIMAX_PROFILE", "").strip()
    if (
        profile
        and profile != "default"
        and _MCODE_PROFILE_RE.match(profile)
        and ".." not in profile
        and not profile.endswith(".")
    ):
        return home / f".minimax-{profile}"
    return home / ".minimax"


def _target_roots():
    home = Path.home()
    claude = Path(os.environ.get("CLAUDE_CONFIG_DIR") or home / ".claude")
    codex = Path(os.environ.get("CODEX_HOME") or home / ".codex")
    config = Path(os.environ.get("XDG_CONFIG_HOME") or home / ".config")
    opencode = config / "opencode"
    pi_dir = Path(os.environ.get("PI_CODING_AGENT_DIR") or home / ".pi" / "agent")
    mcode = _mcode_base(home)
    entries = [
        ("local", home / ".agents" / "skills", True),
        ("claude", claude / "skills", claude.is_dir() or bool(shutil.which("claude"))),
        ("codex", codex / "skills", codex.is_dir() or bool(shutil.which("codex"))),
        (
            "antigravity",
            home / ".gemini" / "config" / "skills",
            (home / ".gemini").is_dir() or bool(shutil.which("agy")),
        ),
        (
            "opencode",
            opencode / "skills",
            opencode.is_dir() or (home / ".opencode").is_dir() or bool(shutil.which("opencode")),
        ),
        ("pi", pi_dir / "skills", pi_dir.is_dir() or bool(shutil.which("pi"))),
        (
            "mcode",
            mcode / "skills",
            mcode.is_dir() or bool(shutil.which("mcode") or shutil.which("minimax-code")),
        ),
    ]
    if any(not path.is_absolute() for _, path, _ in entries):
        raise DomainError("INVALID_SKILL_TARGET")
    return entries


def skill_directories():
    return {key: path for key, path, _ in _target_roots()}


def detect_skill_targets():
    roots = skill_directories()
    detected_map = {key: detected for key, _, detected in _target_roots()}
    return [
        {"id": key, "path": str(path), "detected": bool(detected_map.get(key, key == "local"))}
        for key, path in roots.items()
    ]


def _validate_rel_path(name: str):
    if (
        not isinstance(name, str)
        or not name
        or "\\" in name
        or "\0" in name
        or PurePosixPath(name).is_absolute()
        or any(part in {"", ".", ".."} for part in name.split("/"))
    ):
        raise DomainError("INVALID_SKILL_PACKAGE")


def catalog_skill_files(runtime, name: str) -> dict[str, bytes]:
    skill = runtime.tools.skills.get(name)
    if not skill:
        raise DomainError("CAPABILITY_NOT_FOUND", 404)
    files: dict[str, bytes] = {}
    managed = runtime.capability_imports.saved["skills"].get(name)
    if managed and managed.get("files"):
        files.update(package_files(managed))
    for ref_path, ref in (skill.get("references") or {}).items():
        _validate_rel_path(ref_path)
        files[ref_path] = ref["text"].encode()
    files["SKILL.md"] = skill["text"].encode()
    return files


def inspect_catalog_skill_targets(runtime, name: str) -> dict[str, str]:
    try:
        roots = skill_directories()
        expected = catalog_skill_files(runtime, name)
    except DomainError:
        return {}
    statuses: dict[str, str] = {}
    for key, root in roots.items():
        target_dir = root / name
        if not target_dir.exists() and not target_dir.is_symlink():
            statuses[key] = "missing"
            continue
        if not target_dir.is_dir():
            statuses[key] = "outdated"
            continue
        all_match = True
        for rel_path, content in expected.items():
            file_path = target_dir / rel_path
            try:
                if not file_path.is_file() or file_path.read_bytes() != content:
                    all_match = False
                    break
            except OSError:
                all_match = False
                break
        statuses[key] = "installed" if all_match else "outdated"
    return statuses


def _write_skill_bundle(target_dir: Path, files: dict[str, bytes], packages_root: Path) -> str:
    existed = target_dir.exists() or target_dir.is_symlink()
    if target_dir.is_symlink():
        try:
            resolved = target_dir.resolve()
        except OSError:
            raise DomainError("SKILL_TARGET_EXISTS", 409) from None
        if packages_root not in resolved.parents:
            raise DomainError("SKILL_TARGET_EXISTS", 409)
        target_dir.unlink()
        existed = True
    elif target_dir.exists() and not target_dir.is_dir():
        raise DomainError("SKILL_TARGET_EXISTS", 409)

    target_dir.mkdir(parents=True, exist_ok=True)
    changed = False
    for rel_path, content in sorted(files.items()):
        _validate_rel_path(rel_path)
        dest = target_dir / rel_path
        for parent in dest.parents:
            if parent == target_dir:
                break
            if parent.is_symlink():
                raise DomainError("SKILL_TARGET_EXISTS", 409)
        dest.parent.mkdir(parents=True, exist_ok=True)
        if dest.is_symlink():
            raise DomainError("SKILL_TARGET_EXISTS", 409)
        if dest.exists():
            if not dest.is_file():
                raise DomainError("SKILL_TARGET_EXISTS", 409)
            if dest.read_bytes() == content:
                continue
        descriptor, temp_path = tempfile.mkstemp(prefix=".skill-file-", dir=dest.parent)
        try:
            with os.fdopen(descriptor, "wb") as output:
                os.fchmod(output.fileno(), 0o644)
                output.write(content)
                output.flush()
                os.fsync(output.fileno())
            os.replace(temp_path, dest)
        finally:
            if os.path.exists(temp_path):
                os.unlink(temp_path)
        changed = True
    if not existed:
        return "installed"
    return "updated" if changed else "unchanged"


async def install_catalog_skill(runtime, owner, name, targets):
    ModelSettings.owner(owner)
    roots = skill_directories()
    if (
        not isinstance(name, str)
        or not name
        or not isinstance(targets, list)
        or not targets
        or len(targets) > len(roots)
        or any(not isinstance(target, str) or target not in roots for target in targets)
        or len(set(targets)) != len(targets)
    ):
        raise DomainError("INVALID_SKILL_TARGET")
    files = catalog_skill_files(runtime, name)
    packages_root = (Path(runtime.db.data_root) / "agents" / "capability-packages").resolve()
    locations = {}
    results = {}
    try:
        for key in targets:
            dest_dir = roots[key] / name
            results[key] = _write_skill_bundle(dest_dir, files, packages_root)
            locations[key] = str(dest_dir)
    except OSError:
        raise DomainError("SKILL_INSTALL_FAILED", 503) from None
    return {
        "kind": "skills",
        "name": name,
        "targets": targets,
        "locations": locations,
        "results": results,
    }


async def install_skill(runtime, owner, entry, targets):
    roots = skill_directories()
    if (
        not isinstance(targets, list)
        or not targets
        or len(targets) > len(roots) + 1
        or any(not isinstance(target, str) or target not in {*roots, "roami"} for target in targets)
        or len(set(targets)) != len(targets)
    ):
        raise DomainError("INVALID_SKILL_TARGET")
    imports = runtime.capability_imports
    saved = imports.saved["skills"].get(entry["name"])
    if "roami" in targets and saved != entry:
        imports.check_collisions({"skills": {entry["name"]: entry}})
    destinations = {key: roots[key] / entry["name"] for key in targets if key != "roami"}
    created = []
    try:
        package = Path(materialize_package(runtime.db.data_root, entry, force=True))
        for path in destinations.values():
            if path.is_symlink() and path.resolve() == package:
                continue
            if path.exists() or path.is_symlink():
                raise DomainError("SKILL_TARGET_EXISTS", 409)
        for path in destinations.values():
            if path.is_symlink() and path.resolve() == package:
                continue
            path.parent.mkdir(parents=True, exist_ok=True)
            try:
                path.symlink_to(package, target_is_directory=True)
            except FileExistsError:
                raise DomainError("SKILL_TARGET_EXISTS", 409) from None
            created.append(path)
        if "roami" in targets and saved != entry:
            await imports.save(owner, "skills", entry)
    except BaseException as exc:
        for path in reversed(created):
            if path.is_symlink() and path.resolve() == package:
                path.unlink()
        if isinstance(exc, OSError):
            raise DomainError("SKILL_INSTALL_FAILED", 503) from None
        raise
    return {
        "kind": "skills",
        "name": entry["name"],
        "origin": entry["origin"],
        "state": "installed",
        "targets": targets,
        "locations": {key: str(path) for key, path in destinations.items()},
    }
