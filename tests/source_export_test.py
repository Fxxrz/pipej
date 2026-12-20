"""Check Git publication filters without staging actual local files."""

import io
from pathlib import Path
import shutil
import subprocess
import tarfile
import tempfile
import unittest


REPO = Path(__file__).resolve().parents[1]
RULES = {".gitignore", ".gitattributes"}
LOCAL = {
    "AGENTS.md", "sub/agents.OVERRIDE.Md", "sub/Claude.md", "GEMINI.md",
    ".agents/task.md", "sub/.codex/state.json", ".claude/settings.json",
    ".cursor/rules/local.mdc", ".gemini/settings.json", ".continue/config.yaml",
    ".windsurf/rules/local.md", ".cursorrules", ".windsurfrules", ".aider.history",
    ".claude.json", ".codex.json", "sub/.mcp.json", "sub/.vscode/mcp.json",
    ".github/copilot-instructions.md", ".github/instructions/test.md",
    ".github/prompts/test.md", ".github/agents/test.md",
    "private/config.json", "sub/.private/config.json", "local/report.txt",
    "recordings/sample.jsonl", "asmond-record-000/session.jsonl",
    ".env", "sub/.env.local", "profiles/live.local.json", "broker.local.conf",
    "auth.secret", "tls.pem", "tls.key", "tls.p12", "tls.pfx",
    "examples/asmond.macmini-ha.json", "examples/.DS_Store", "sub/pipej.log",
    "dist/pipej", "coverage.out", "__pycache__/example.pyc", ".venv/bin/python",
}
PUBLIC = {
    ".env.example", "cmd/pipej/main.go", ".github/workflows/test.yml",
    "examples/asmond.mock.json", "examples/mosquitto-loopback.conf",
    "tests/fixtures/generated.jsonl", "licenses/edl-v10",
}


class SourceExportTest(unittest.TestCase):
    def test_git_ignores_local_files_and_omits_them_even_if_force_added(self):
        with tempfile.TemporaryDirectory(prefix="pipej-export-test-") as directory:
            root = Path(directory)

            def git(*args):
                return subprocess.check_output(["git", "-C", root, *args])

            git("init", "--quiet")
            for name in RULES:
                shutil.copyfile(REPO / name, root / name)
            for name in LOCAL | PUBLIC:
                path = root / name
                path.parent.mkdir(parents=True, exist_ok=True)
                path.write_bytes(b"synthetic fixture\n")
            ignored = set(git("ls-files", "-o", "-i", "--exclude-standard").decode().splitlines())
            self.assertEqual(ignored, LOCAL)
            git("add", "-f", "--", ".")
            tree = git("write-tree").decode().strip()
            archive = git("archive", "--format=tar", tree)
            with tarfile.open(fileobj=io.BytesIO(archive)) as tar:
                self.assertEqual({entry.name for entry in tar if not entry.isdir()}, PUBLIC | RULES)


if __name__ == "__main__":
    unittest.main()
