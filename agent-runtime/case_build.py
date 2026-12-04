"""Ship canonical runtime resources and assemble the optional product bundle."""

import os
from pathlib import Path

from hatchling.builders.hooks.plugin.interface import BuildHookInterface


class CaseBuildHook(BuildHookInterface):
    def initialize(self, version, build_data):
        root = Path(self.root)
        prompts = root / "prompts"
        if not prompts.is_dir():
            prompts = root.parent / "prompts"
        for name in (
            "agent-capabilities.md",
            "task-execution.md",
            "task-report-managed.md",
            "task-report-session.md",
            "task-report-legacy.md",
            "task-report-swarm.md",
            "swarm-kickoff.md",
        ):
            source = prompts / name
            if not source.is_file():
                raise FileNotFoundError(f"Canonical execution prompt is required: {name}")
            destination = "roami_agent/prompts/" if self.target_name == "wheel" else "prompts/"
            build_data["force_include"][str(source)] = destination + name
        if os.environ.get("ROAMI_AGENT_PRODUCT_BUNDLE") == "1":
            self.include_product(root, build_data["force_include"])
        if os.environ.get("ROAMI_RSI_CONTAINER_BUILD") == "1":
            return
        cases = root / "cases"
        if not cases.is_dir():
            cases = root.parent / "cases"
        if not cases.is_dir():
            raise FileNotFoundError("Canonical cases/ directory is required for runtime packaging")
        destination = "roami_rsi/cases" if self.target_name == "wheel" else "cases"
        build_data["force_include"][str(cases)] = destination

    def include_product(self, root, includes):
        if self.target_name == "wheel":
            for name in ("roami_okr", "roami_publication"):
                package = root / "src" / name
                for source in package.rglob("*"):
                    if source.is_file() and source.suffix in {".py", ".json"}:
                        includes[str(source)] = str(Path(name) / source.relative_to(package))
        skill = root / "skills/okr-development"
        if not skill.is_dir():
            skill = root.parent / "skills/okr-development"
        if not (skill / "SKILL.md").is_file():
            raise FileNotFoundError("Canonical skills/okr-development is required for packaging")
        destination = (
            "roami_okr/skills/okr-development"
            if self.target_name == "wheel"
            else "skills/okr-development"
        )
        includes[str(skill)] = destination
