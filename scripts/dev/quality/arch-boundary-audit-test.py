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
        subprocess.run(["git", "init", "-q"], cwd=self.root, env=FIXTURE_ENV, check=True)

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
        self.write(
            "pkg/plugin/sdk/sdk.go", f'package sdk\nimport rpc "{GO_MODULE}/pkg/plugin/rpc"\n'
        )
        self.write(
            "internal/agent/execution/new.go",
            f'''package agentexecution
import "{GO_MODULE}/internal/project"
// import "{GO_MODULE}/backend/other"
var note = `import "{GO_MODULE}/backend/other"`
''',
        )
        self.write(f"{AGENT}/app.py", "from roami_okr import project\n")
        self.write(
            f"{AGENT}/storage/database.py", "from ..protocol.message_content import content\n"
        )
        self.write(
            f"{AGENT}/protocol/models.py",
            '''"""import roami_agent.server"""
import json  # import roami_okr
from . import errors
''',
        )
        result = self.audit()
        self.assertEqual(result.returncode, 0, result.stderr)

    def test_blocks_former_go_internal_baseline_edges(self):
        self.write(
            "internal/agent/execution/workspace.go",
            f'''package agentexecution
import (
    "{GO_MODULE}/backend/project"
    "{GO_MODULE}/backend/worktree"
)
''',
        )
        self.write(
            "internal/metadb/metadb.go", f'package metadb\nimport "{GO_MODULE}/backend/ttmux"\n'
        )
        result = self.audit()
        self.assertEqual(result.returncode, 1)
        self.assertEqual(
            result.stderr.splitlines(),
            [
                f"internal/agent/execution/workspace.go:3: new internal/ -> backend/ dependency on {GO_MODULE}/backend/project",
                f"internal/agent/execution/workspace.go:4: new internal/ -> backend/ dependency on {GO_MODULE}/backend/worktree",
                f"internal/metadb/metadb.go:2: new internal/ -> backend/ dependency on {GO_MODULE}/backend/ttmux",
            ],
        )

    def test_blocks_new_go_edges_in_grouped_and_single_imports(self):
        self.write(
            "pkg/plugin/sdk/sdk.go", f'package sdk\nimport _ "{GO_MODULE}/internal/plugin/rpc"\n'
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
        self.write(
            "internal/agent/execution/new_test.go",
            f'package agentexecution\nimport "{GO_MODULE}/backend/api"\n',
        )
        result = self.audit()
        self.assertEqual(result.returncode, 1)
        self.assertEqual(
            result.stderr.splitlines(),
            [
                f"internal/agent/execution/new_test.go:2: new internal/ -> backend/ dependency on {GO_MODULE}/backend/api",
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
        self.write(f"{AGENT}/storage/other.py", "import roami_agent.conversation.message_content\n")
        result = self.audit()
        self.assertEqual(result.returncode, 1)
        self.assertEqual(
            result.stderr.splitlines(),
            [
                f"{AGENT}/protocol/models.py:3: roami_agent.protocol cannot import roami_agent.storage",
                f"{AGENT}/protocol/models.py:5: only roami_agent/app.py may import roami_okr.project",
                f"{AGENT}/storage/database.py:1: new roami_agent.storage upward import of roami_agent.conversation.message_content",
                f"{AGENT}/storage/database.py:2: new roami_agent.storage upward import of roami_agent.dispatch",
                f"{AGENT}/storage/other.py:1: new roami_agent.storage upward import of roami_agent.conversation.message_content",
            ],
        )

    def test_blocks_generic_names_and_mixed_go_stems(self):
        self.write("frontend/src/components/files/file-utils.ts")
        self.write("scripts/shared/install.sh")
        self.write("backend/host/memory-swap_state_test.go")
        self.write("backend/host/memory-swap_linux_amd64_test.go")
        result = self.audit()
        self.assertEqual(result.returncode, 1)
        self.assertEqual(
            result.stderr.splitlines(),
            [
                "backend/host/memory-swap_state_test.go: Go source name mixes hyphens and underscores",
                "frontend/src/components/files/file-utils.ts: use a domain-specific source name instead of helpers/utils/common/misc/shared",
                "scripts/shared/install.sh: use a domain-specific source name instead of helpers/utils/common/misc/shared",
            ],
        )


if __name__ == "__main__":
    unittest.main()
