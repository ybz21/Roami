import subprocess
import tempfile
import unittest
from os import environ
from pathlib import Path

AUDIT = Path(__file__).resolve().with_name("arch-boundary-audit.py")
AGENT = "agent-runtime/src/roami_agent"
GO_MODULE = "github.com/ybz21/Roami"
GIT_VARIABLES = subprocess.check_output(
    ["git", "rev-parse", "--local-env-vars"], text=True
).splitlines()
FIXTURE_ENV = {key: value for key, value in environ.items() if key not in GIT_VARIABLES}


class ArchitectureBoundaryTest(unittest.TestCase):
    def setUp(self):
        self.root = Path(self.enterContext(tempfile.TemporaryDirectory()))
        subprocess.run(
            ["git", "init", "-q"], cwd=self.root, env=FIXTURE_ENV, check=True
        )

    def write(self, file, source=""):
        path = self.root / file
        path.parent.mkdir(parents=True, exist_ok=True)
        path.write_text(source, encoding="utf-8")

    def audit(self):
        return subprocess.run(
            ["python3", AUDIT],
            cwd=self.root,
            env=FIXTURE_ENV,
            capture_output=True,
            text=True,
            check=False,
        )

    def test_allows_existing_edges_and_ignores_comments_strings_and_ignored_files(self):
        self.write(".gitignore", "ignored_utils.py\n")
        self.write("ignored_utils.py")
        self.write("frontend/src/components/files/file-format.ts")
        self.write("scripts/install/lib/install-log.sh")
        self.write("backend/dist/roami-linux-amd64")
        self.write(
            "pkg/plugin/sdk/sdk.go",
            f'package sdk\nimport rpc "{GO_MODULE}/pkg/plugin/rpc"\n',
        )
        self.write(
            "internal/agent/execution/native-workspace_test.go",
            f'''package agentexecution_test
import "{GO_MODULE}/internal/api"
// import "{GO_MODULE}/backend/other"
var note = `import "{GO_MODULE}/backend/other"`
''',
        )
        self.write(
            f"{AGENT}/storage/database.py",
            "from ..protocol.message_content import content\n",
        )
        self.write(
            f"{AGENT}/protocol/models.py",
            '''"""import roami_agent.server"""
import json  # comment
from . import errors
''',
        )
        result = self.audit()
        self.assertEqual(result.returncode, 0, result.stderr)

    def test_blocks_go_sources_and_imports_under_backend(self):
        self.write("backend/api/api.go", "package api\n")
        self.write(
            "cmd/roami/main.go", f'package main\nimport "{GO_MODULE}/backend/api"\n'
        )
        self.write(
            "internal/agent/execution/native-workspace_test.go",
            f'package agentexecution_test\nimport "{GO_MODULE}/backend/api"\n',
        )
        result = self.audit()
        self.assertEqual(result.returncode, 1)
        self.assertEqual(
            result.stderr.splitlines(),
            [
                "backend/api/api.go: backend/ is reserved for build output",
                f"cmd/roami/main.go:2: cmd/ cannot import {GO_MODULE}/backend/api",
                f"internal/agent/execution/native-workspace_test.go:2: internal/ cannot import {GO_MODULE}/backend/api",
            ],
        )

    def test_blocks_new_go_edges_in_grouped_and_single_imports(self):
        self.write(
            "pkg/plugin/sdk/sdk.go",
            f'package sdk\nimport _ "{GO_MODULE}/internal/plugin/rpc"\n',
        )
        self.write(
            "plugins/hostmonitor/swap.go",
            f"""//go:build windows

package hostmonitor

import (
    . `{GO_MODULE}/internal/procctl`
)
""",
        )
        result = self.audit()
        self.assertEqual(result.returncode, 1)
        self.assertEqual(
            result.stderr.splitlines(),
            [
                f"pkg/plugin/sdk/sdk.go:2: pkg/ cannot import {GO_MODULE}/internal/plugin/rpc",
                f"plugins/hostmonitor/swap.go:6: plugins/ cannot import {GO_MODULE}/internal/procctl",
            ],
        )

    def test_blocks_new_python_imports_and_extra_occurrences_of_existing_imports(self):
        self.write(
            f"{AGENT}/protocol/models.py",
            """def load():
    from .. import (
        storage as store,
    )
    import json, roami_okr.project as project
""",
        )
        self.write(
            f"{AGENT}/storage/database.py",
            """from roami_agent.conversation.message_content import content
from roami_agent import dispatch
""",
        )
        self.write(
            f"{AGENT}/storage/other.py",
            "import roami_agent.conversation.message_content\n",
        )
        result = self.audit()
        self.assertEqual(result.returncode, 1)
        self.assertEqual(
            result.stderr.splitlines()[:5],
            [
                f"{AGENT}/protocol/models.py:3: roami_agent.protocol cannot import roami_agent.storage",
                f"{AGENT}/protocol/models.py:5: roami_agent cannot import roami_okr.project",
                f"{AGENT}/storage/database.py:1: new roami_agent.storage upward import of roami_agent.conversation.message_content",
                f"{AGENT}/storage/database.py:2: new roami_agent.storage upward import of roami_agent.dispatch",
                f"{AGENT}/storage/other.py:1: new roami_agent.storage upward import of roami_agent.conversation.message_content",
            ],
        )

    def test_blocks_product_import_in_agent_entrypoint(self):
        self.write(
            f"{AGENT}/app.py",
            "from roami_okr import project\nimport roami_publication\n",
        )
        result = self.audit()
        self.assertEqual(
            result.stderr.splitlines(),
            [
                f"{AGENT}/app.py:1: roami_agent cannot import roami_okr",
                f"{AGENT}/app.py:2: roami_agent cannot import roami_publication",
                f"{AGENT}/app.py:2: project business term roami_publication",
                f"{AGENT}/app.py:1: framework contains prohibited term okr",
            ],
        )

    def test_blocks_promotion_assets_in_product_and_build_roots(self):
        self.write("agent-runtime/src/roami_okr/tool.py", "seed = 'bilibili'\n")
        template = "internal/okr/skills/okr-development"
        self.write(f"{template}/parts/connectors/bilibili/SKILL.md", "video\n")
        self.write(f"{template}/SKILL.md", "x_channel\n")
        self.write("scripts/build/bundle.sh", "echo x_channel\n")
        self.write("scripts/dev/quality/agent-wheel-check.sh", "echo X_CHANNEL\n")
        result = self.audit()
        self.assertEqual(result.returncode, 1, result.stderr)
        for expected in (
            "agent-runtime/src/roami_okr/tool.py:1: project business term bilibili",
            f"{template}/parts/connectors/bilibili/SKILL.md: project business path term bilibili",
            f"{template}/SKILL.md:1: project business term x_channel",
            "scripts/build/bundle.sh:1: project business term x_channel",
            "scripts/dev/quality/agent-wheel-check.sh:1: project business term X_CHANNEL",
        ):
            self.assertIn(expected, result.stderr)

    def test_blocks_okr_authoring_skill_and_go_under_repository_skills(self):
        self.write("skills/okr-development/SKILL.md")
        self.write("skills/okr_template.go", "package okrtemplate\n")
        self.write("skills/example/source.go", "package example\n")
        self.write("internal/okr/skills/okr_template.go", "package okrtemplate\n")
        self.write("internal/okr/skills/okr-development/SKILL.md")
        result = self.audit()
        self.assertEqual(result.returncode, 1)
        self.assertEqual(
            result.stderr.splitlines(),
            [
                "skills/example/source.go: skills/ cannot contain Go source",
                "skills/okr-development/SKILL.md: OKR authoring Skill belongs under internal/okr/skills/",
                "skills/okr_template.go: skills/ cannot contain Go source",
            ],
        )

    def test_blocks_symlink_to_okr_authoring_skill_under_repository_skills(self):
        self.write("internal/okr/skills/okr-development/SKILL.md")
        legacy = self.root / "skills/okr-development"
        legacy.parent.mkdir()
        legacy.symlink_to("../internal/okr/skills/okr-development", target_is_directory=True)
        result = self.audit()
        self.assertEqual(result.returncode, 1)
        self.assertEqual(
            result.stderr.splitlines(),
            ["skills/okr-development: OKR authoring Skill belongs under internal/okr/skills/"],
        )

    def test_blocks_promotion_terms_in_migrations_but_allows_design_docs(self):
        self.write(
            "agent-runtime/migrations/0027_swarm_publications.sql",
            "CREATE TABLE t(channel TEXT CHECK(channel IN ('x','bilibili')));\n",
        )
        self.write(
            "docs/design/20261202-swarm-longevity-review/report.md",
            "roami_publication bilibili x_channel\n",
        )
        result = self.audit()
        self.assertEqual(result.returncode, 1, result.stderr)
        self.assertIn(
            "agent-runtime/migrations/0027_swarm_publications.sql:1: project business term bilibili",
            result.stderr,
        )
        self.assertNotIn("docs/design", result.stderr)

    def test_blocks_business_terms_in_every_backend_scope(self):
        self.write(f"{AGENT}/prompts/notice.md", "Daily-Operations")
        self.write(
            "internal/cli/swarm/route.go", 'package swarm\nconst term = "X_CHANNEL"'
        )
        self.write(
            "internal/agent/execution/route.go", "package execution\n// BiLiBiLi"
        )
        self.write(
            "internal/server/agent-runtime.go",
            'package server\nconst term = "ReviewedPublications"',
        )
        self.write("internal/server/other.go", "package server\n// OKR")
        result = self.audit()
        self.assertEqual(result.returncode, 1)
        self.assertEqual(len(result.stderr.splitlines()), 4, result.stderr)
        for term in (
            "Daily-Operations",
            "X_CHANNEL",
            "BiLiBiLi",
            "ReviewedPublications",
        ):
            self.assertIn(f"framework contains prohibited term {term}", result.stderr)

    def test_blocks_direct_package_and_dynamic_imports_from_both_applications(self):
        self.write(
            "agent-runtime/src/roami_okr/service.py",
            "from roami_agent import storage as db\nfrom importlib import import_module as load\n"
            'load("roami_agent.dispatch.scheduler")\nfrom roami_agent.spi import RuntimePlugin\n',
        )
        self.write(
            "agent-runtime/src/roami_okr/tool.py",
            'import roami_agent.server.http\n__import__("roami_agent.storage.database")\n',
        )
        result = self.audit()
        self.assertEqual(result.returncode, 1)
        self.assertEqual(len(result.stderr.splitlines()), 4, result.stderr)
        for target in (
            "storage",
            "dispatch.scheduler",
            "server.http",
            "storage.database",
        ):
            self.assertIn(
                f"application cannot import private module roami_agent.{target}",
                result.stderr,
            )

    def test_blocks_application_sql_even_without_a_private_import(self):
        path = "agent-runtime/src/roami_okr/service.py"
        self.write(
            path,
            'def read(store):\n    return store.execute("SELECT * FROM swarm_groups")\n',
        )
        result = self.audit()
        self.assertEqual(result.returncode, 1)
        self.assertEqual(
            result.stderr.splitlines(),
            [
                f"{path}:2: application must use the public persistence contract",
            ],
        )

    def test_blocks_escaped_ledger_references_and_mutations(self):
        python = f"{AGENT}/dispatch/escaped_ledger.py"
        go = "internal/agent/execution/escaped_ledger.go"
        self.write(
            python,
            r'''update = "UPDATE\nswarm_goal_pulse SET state='paused'"
insert = "INSERT INTO\tswarm_pulse_events VALUES (?)"
delete = "DELETE FROM\x20approval_gate_claims"
table = "\nswarm_goal_pulse"
''',
        )
        self.write(
            go,
            r'''package execution
const insert = "INSERT INTO\nswarm_goal_pulse VALUES (?)"
const remove = "DELETE FROM\tswarm_pulse_events"
''',
        )
        result = self.audit()
        self.assertEqual(result.returncode, 1, result.stdout)
        for path, line, table, mutation in (
            (python, 1, "swarm_goal_pulse", True),
            (python, 2, "swarm_pulse_events", True),
            (python, 3, "approval_gate_claims", True),
            (python, 4, "swarm_goal_pulse", False),
            (go, 2, "swarm_goal_pulse", True),
            (go, 3, "swarm_pulse_events", True),
        ):
            with self.subTest(path=path, line=line):
                self.assertIn(
                    f"{path}:{line}: persistent goal ledger table {table} is private to storage",
                    result.stderr.splitlines(),
                )
                write = f"{path}:{line}: persistent goal ledger write to {table} requires a storage or migration owner"
                self.assertEqual(write in result.stderr.splitlines(), mutation, result.stderr)

    def test_blocks_octal_sql_separators(self):
        path = "internal/agent/execution/octal_ledger.go"
        self.write(
            path,
            r'''package execution
const write = "INSERT\040INTO\011swarm_goal_pulse VALUES (?)"
''',
        )
        result = self.audit()
        self.assertEqual(result.returncode, 1, result.stderr)
        self.assertEqual(
            result.stderr.splitlines(),
            [
                f"{path}:2: persistent goal ledger table swarm_goal_pulse is private to storage",
                f"{path}:2: persistent goal ledger write to swarm_goal_pulse requires a storage or migration owner",
            ],
        )

    def test_allows_plain_and_multiline_storage_imports(self):
        self.write(
            f"{AGENT}/dispatch/ledger_reader.py",
            """from roami_agent.storage import swarm_goal_pulse
from roami_agent.storage import (
    swarm_member_health as health,
    workspace_reservations,
)
from roami_agent.storage.swarm_recovery_attempts import latest
""",
        )
        result = self.audit()
        self.assertEqual(result.returncode, 0, result.stderr)

    def test_blocks_okr_references_in_shared_swarm_and_agent_ui_including_real_css(self):
        reason = "shared swarm/agent UI must not reference OKR identifiers, routes, error codes, classes or i18n keys"
        self.write("frontend/src/components/files/file-okr.css", ".okr-file { color: red }\n")
        self.write("frontend/src/components/agent/chat/request.ts", "throw new Error('OKR_MESSAGE_CONTEXT_TOO_LARGE')\n")
        self.write("frontend/src/components/swarm/SwarmPanel.tsx", "const label = t('swarm.OkrRole')\n")
        self.write("frontend/src/components/swarm/swarm.css", ".okr-main-chat { color: red }\n")
        result = self.audit()
        self.assertEqual(result.returncode, 1)
        self.assertEqual(
            result.stderr.splitlines(),
            [
                f"frontend/src/components/agent/chat/request.ts:1: {reason}",
                f"frontend/src/components/swarm/SwarmPanel.tsx:1: {reason}",
                f"frontend/src/components/swarm/swarm.css:1: {reason}",
            ],
        )

    def test_allows_out_of_scope_okr_css_and_neutral_shared_classes(self):
        self.write("frontend/src/components/files/file-okr.css", ".okr-file { color: red }\n")
        self.write("frontend/src/components/swarm/swarm.css", ".swarm-chat { color: red }\n")
        result = self.audit()
        self.assertEqual(result.returncode, 0, result.stderr)

    def test_blocks_generic_names_and_mixed_go_stems(self):
        retired_install_log = Path("scripts/install/lib") / "common.sh"
        self.write(retired_install_log)
        self.write("frontend/src/components/files/file-utils.ts")
        self.write("scripts/shared/install.sh")
        self.write("internal/terminal/pty/memory-swap_state_test.go", "package pty\n")
        self.write(
            "internal/terminal/pty/memory-swap_linux_amd64_test.go", "package pty\n"
        )
        result = self.audit()
        self.assertEqual(result.returncode, 1)
        self.assertEqual(
            result.stderr.splitlines(),
            [
                "frontend/src/components/files/file-utils.ts: use a domain-specific source name instead of helpers/utils/common/misc/shared",
                "internal/terminal/pty/memory-swap_state_test.go: Go source name mixes hyphens and underscores",
                f"{retired_install_log}: use a domain-specific source name instead of helpers/utils/common/misc/shared",
                "scripts/shared/install.sh: use a domain-specific source name instead of helpers/utils/common/misc/shared",
            ],
        )

    def test_allows_valid_three_layer_session_driver_architecture(self):
        self.write(
            "internal/session/driver/contract.go",
            "package driver\nimport \"sync\"\nvar _ sync.Mutex\n",
        )
        self.write(
            "internal/session/driver/api/driver.go",
            f"""package api
import (
    "{GO_MODULE}/internal/agent/runtime"
    "{GO_MODULE}/internal/session/driver"
)
""",
        )
        self.write(
            "internal/session/driver/term/driver.go",
            f"""package term
import (
    "{GO_MODULE}/internal/agent/execution"
    "{GO_MODULE}/internal/session/driver"
)
""",
        )
        self.write(
            "internal/session/recovery/proof.go",
            f'package recovery\nimport "{GO_MODULE}/internal/fsguard"\n',
        )
        self.write(
            "internal/terminal/pty/native.go",
            f'package pty\nimport "{GO_MODULE}/internal/session/backend"\n',
        )
        self.write(
            "internal/agents/claude/session.go",
            f"""package claude
import (
    "{GO_MODULE}/internal/agent/execution/record"
    "{GO_MODULE}/internal/agents/claude/sub"
    "{GO_MODULE}/internal/session/recovery"
)
""",
        )
        result = self.audit()
        self.assertEqual(result.returncode, 0, result.stderr)

    def test_blocks_three_layer_session_driver_boundary_violations(self):
        self.write(
            "internal/session/driver/contract.go",
            f"""package driver
import (
    "{GO_MODULE}/internal/session/driver/term"
    "{GO_MODULE}/internal/session/driver/api"
    "{GO_MODULE}/internal/agents/claude"
)
""",
        )
        self.write(
            "internal/session/driver/api/bridge.go",
            f"""package api
import (
    "{GO_MODULE}/internal/terminal/pty"
    "{GO_MODULE}/internal/session/host"
    "{GO_MODULE}/internal/session/ipc"
    "{GO_MODULE}/internal/session/driver/term"
    "{GO_MODULE}/internal/agents/codex"
)
""",
        )
        self.write(
            "internal/agents/claude/reconciliation.go",
            f"""package claude
import (
    "{GO_MODULE}/internal/agents/codex"
    "{GO_MODULE}/internal/server"
    "{GO_MODULE}/internal/api/sessions"
    "{GO_MODULE}/internal/session/driver/api"
)
""",
        )
        self.write(
            "internal/terminal/pty/backend.go",
            f"""package pty
import (
    "{GO_MODULE}/internal/agents/mcode"
    "{GO_MODULE}/internal/session/driver"
    "{GO_MODULE}/internal/session/driver/term"
)
""",
        )
        self.write(
            "internal/session/recovery/closure.go",
            f"""package recovery
import (
    "{GO_MODULE}/internal/server/config"
    "{GO_MODULE}/internal/api/agent"
)
""",
        )
        result = self.audit()
        self.assertEqual(result.returncode, 1)
        self.assertEqual(
            result.stderr.splitlines(),
            [
                f"internal/agents/claude/reconciliation.go:3: internal/agents/claude cannot import {GO_MODULE}/internal/agents/codex",
                f"internal/agents/claude/reconciliation.go:4: internal/agents/claude cannot import {GO_MODULE}/internal/server",
                f"internal/agents/claude/reconciliation.go:5: internal/agents/claude cannot import {GO_MODULE}/internal/api/sessions",
                f"internal/agents/claude/reconciliation.go:6: internal/agents/claude cannot import {GO_MODULE}/internal/session/driver/api",
                f"internal/session/driver/api/bridge.go:3: internal/session/driver/api cannot import {GO_MODULE}/internal/terminal/pty",
                f"internal/session/driver/api/bridge.go:4: internal/session/driver/api cannot import {GO_MODULE}/internal/session/host",
                f"internal/session/driver/api/bridge.go:5: internal/session/driver/api cannot import {GO_MODULE}/internal/session/ipc",
                f"internal/session/driver/api/bridge.go:6: internal/session/driver/api cannot import {GO_MODULE}/internal/session/driver/term",
                f"internal/session/driver/api/bridge.go:7: internal/session/driver/api cannot import {GO_MODULE}/internal/agents/codex",
                f"internal/session/driver/contract.go:3: internal/session/driver contract cannot import {GO_MODULE}/internal/session/driver/term",
                f"internal/session/driver/contract.go:4: internal/session/driver contract cannot import {GO_MODULE}/internal/session/driver/api",
                f"internal/session/driver/contract.go:5: internal/session/driver contract cannot import {GO_MODULE}/internal/agents/claude",
                f"internal/session/recovery/closure.go:3: internal/session/recovery cannot import {GO_MODULE}/internal/server/config",
                f"internal/session/recovery/closure.go:4: internal/session/recovery cannot import {GO_MODULE}/internal/api/agent",
                f"internal/terminal/pty/backend.go:3: internal/terminal cannot import {GO_MODULE}/internal/agents/mcode",
                f"internal/terminal/pty/backend.go:4: internal/terminal cannot import {GO_MODULE}/internal/session/driver",
                f"internal/terminal/pty/backend.go:5: internal/terminal cannot import {GO_MODULE}/internal/session/driver/term",
            ],
        )

    def test_blocks_transitive_api_driver_imports(self):
        self.write(
            "internal/cli/spawn/spawn.go",
            f'package spawn\nimport "{GO_MODULE}/internal/terminal/log"\n',
        )
        self.write(
            "internal/application/sessions.go",
            f'package application\nimport "{GO_MODULE}/internal/terminal"\n',
        )
        self.write(
            "internal/midpkg/bridge.go",
            f'package midpkg\nimport "{GO_MODULE}/internal/terminal/pty"\n',
        )
        self.write(
            "internal/session/driver/api/single_hop.go",
            f'package api\nimport "{GO_MODULE}/internal/cli/spawn"\n',
        )
        self.write(
            "internal/session/driver/api/aliased_and_grouped.go",
            f"""package api
import (
    app "{GO_MODULE}/internal/application"
    _ "{GO_MODULE}/internal/midpkg"
    execpkg "{GO_MODULE}/internal/agent/execution"
)
""",
        )
        result = self.audit()
        self.assertEqual(result.returncode, 1)
        self.assertEqual(
            result.stderr.splitlines(),
            [
                f"internal/session/driver/api/aliased_and_grouped.go:5: internal/session/driver/api cannot import {GO_MODULE}/internal/agent/execution",
                "internal/session/driver/api/aliased_and_grouped.go:3: internal/session/driver/api transitively imports forbidden package via internal/session/driver/api -> internal/application -> internal/terminal",
                "internal/session/driver/api/aliased_and_grouped.go:4: internal/session/driver/api transitively imports forbidden package via internal/session/driver/api -> internal/midpkg -> internal/terminal/pty",
                "internal/session/driver/api/single_hop.go:2: internal/session/driver/api transitively imports forbidden package via internal/session/driver/api -> internal/cli/spawn -> internal/terminal/log",
            ],
        )

    def test_blocks_transitive_api_driver_imports_via_prompts_and_module_root(self):
        self.write(
            "prompts/bridge.go",
            f'package prompts\nimport "{GO_MODULE}/internal/terminal"\n',
        )
        self.write(
            "root_bridge.go",
            f'package roami\nimport "{GO_MODULE}/internal/terminal/pty"\n',
        )
        self.write(
            "internal/session/driver/api/via_non_core_pkgs.go",
            f"""package api
import (
    "{GO_MODULE}/prompts"
    rootpkg "{GO_MODULE}"
)
""",
        )
        result = self.audit()
        self.assertEqual(result.returncode, 1)
        self.assertEqual(
            result.stderr.splitlines(),
            [
                "internal/session/driver/api/via_non_core_pkgs.go:3: internal/session/driver/api transitively imports forbidden package via internal/session/driver/api -> prompts -> internal/terminal",
                "internal/session/driver/api/via_non_core_pkgs.go:4: internal/session/driver/api transitively imports forbidden package via internal/session/driver/api -> . -> internal/terminal/pty",
            ],
        )

    def test_blocks_storage_and_metadb_importing_runtime(self):
        self.write(
            "internal/metadb/metadb.go",
            f'package metadb\nimport "{GO_MODULE}/internal/runtime"\n',
        )
        self.write(
            "internal/storage/layout.go",
            f'package metadb\nimport "{GO_MODULE}/internal/runtime"\n',
        )
        result = self.audit()
        self.assertEqual(result.returncode, 1)
        self.assertEqual(
            result.stderr.splitlines(),
            [
                f"internal/metadb/metadb.go:2: internal/metadb cannot import {GO_MODULE}/internal/runtime",
                f"internal/storage/layout.go:2: internal/storage cannot import {GO_MODULE}/internal/runtime",
            ],
        )

    def test_blocks_agents_importing_agent_root_and_execution_orchestrators_but_allows_leaf_subpackages(self):
        self.write(
            "internal/agents/antigravity/launch.go",
            f"""package antigravity
import (
    "{GO_MODULE}/internal/agent"
    "{GO_MODULE}/internal/agent/execution"
    "{GO_MODULE}/internal/agent/execution/structured"
    "{GO_MODULE}/internal/agent/execution/record"
    "{GO_MODULE}/internal/agent/execution/journal"
    "{GO_MODULE}/internal/agent/execution/process"
    "{GO_MODULE}/internal/agent/execution/output"
    "{GO_MODULE}/internal/agent/execution/fixture"
    "{GO_MODULE}/internal/agent/lifecycle"
    "{GO_MODULE}/internal/agent/providers"
    "{GO_MODULE}/internal/agent/startup"
    "{GO_MODULE}/internal/agent/runtime"
    "{GO_MODULE}/internal/agent/mcode"
)
""",
        )
        result = self.audit()
        self.assertEqual(result.returncode, 1)
        self.assertEqual(
            result.stderr.splitlines(),
            [
                f"internal/agents/antigravity/launch.go:3: internal/agents/antigravity cannot import {GO_MODULE}/internal/agent",
                f"internal/agents/antigravity/launch.go:4: internal/agents/antigravity cannot import {GO_MODULE}/internal/agent/execution",
                f"internal/agents/antigravity/launch.go:5: internal/agents/antigravity cannot import {GO_MODULE}/internal/agent/execution/structured",
            ],
        )

    def test_blocks_api_importing_session_root_but_allows_subpackages(self):
        self.write(
            "internal/api/routes.go",
            f'package api\nimport "{GO_MODULE}/internal/session"\n',
        )
        self.write(
            "internal/api/sessions/session_processes.go",
            f"""package sessions
import (
    "{GO_MODULE}/internal/application"
    "{GO_MODULE}/internal/session"
    "{GO_MODULE}/internal/session/backend"
    "{GO_MODULE}/internal/session/lifecycle"
    "{GO_MODULE}/internal/session/store"
)
""",
        )
        result = self.audit()
        self.assertEqual(result.returncode, 1)
        self.assertEqual(
            result.stderr.splitlines(),
            [
                f"internal/api/routes.go:2: internal/api cannot import {GO_MODULE}/internal/session",
                f"internal/api/sessions/session_processes.go:4: internal/api/sessions cannot import {GO_MODULE}/internal/session",
            ],
        )

    def test_blocks_town_imports_outside_wiring_and_in_agent_runtime(self):
        self.write(
            "internal/api/wiring.go",
            f'package api\nimport "{GO_MODULE}/internal/api/town"\n',
        )
        self.write(
            "internal/api/town/handler_test.go",
            f'package town_test\nimport "{GO_MODULE}/internal/api/town"\n',
        )
        self.write(
            "internal/api/api.go",
            f'package api\nimport "{GO_MODULE}/internal/api/town"\n',
        )
        self.write(
            "internal/server/server.go",
            f'package server\nimport "{GO_MODULE}/internal/api/town"\n',
        )
        self.write(
            f"{AGENT}/app.py",
            'TOWN_PKG = "internal/api/town"\n',
        )
        result = self.audit()
        self.assertEqual(result.returncode, 1)
        self.assertEqual(
            result.stderr.splitlines(),
            [
                f"internal/api/api.go:2: only internal/api/wiring.go may import {GO_MODULE}/internal/api/town",
                f"internal/server/server.go:2: only internal/api/wiring.go may import {GO_MODULE}/internal/api/town",
                f"{AGENT}/app.py:1: agent-runtime/ cannot reference internal/api/town",
            ],
        )


if __name__ == "__main__":
    unittest.main()
