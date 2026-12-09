from __future__ import annotations

import subprocess
import sys
import tempfile
import unittest
from pathlib import Path

from agent_brain import cli, integrations, update, vault
from agent_brain.config import AppConfig, load_config
from agent_brain.core.env import RuntimeEnv


class TestCliAndUpdate(unittest.TestCase):
    def test_help_lists_user_commands_and_excludes_sync(self) -> None:
        help_text = cli.build_parser().format_help()
        for cmd in ("status", "doctor", "config", "project", "recall", "update", "uninstall"):
            self.assertIn(cmd, help_text)
        # Ensure `sync` is completely removed from CLI subparsers
        with self.assertRaises(SystemExit) as cm:
            cli.build_parser().parse_args(["sync"])
        self.assertEqual(cm.exception.code, 2)

    def test_sticky_repo_url_in_state(self) -> None:
        with tempfile.TemporaryDirectory() as tmp:
            env = RuntimeEnv.for_root(Path(tmp))
            cfg = AppConfig()
            data_dir = cfg.storage.resolved_data_dir(env)
            vault.ensure_vault(data_dir, env)
            vault.sync_builtin_skills(env)

            st1 = integrations.sync_all(cfg, env=env, repo_url="https://example.com/agent-brain-cli.git")
            self.assertEqual(st1["repo_url"], "https://example.com/agent-brain-cli.git")

            st2 = integrations.sync_all(cfg, env=env, repo_url=None)
            self.assertEqual(st2["repo_url"], "https://example.com/agent-brain-cli.git")

    def test_update_errors_without_repo_url_or_bundle(self) -> None:
        with tempfile.TemporaryDirectory() as tmp:
            env = RuntimeEnv.for_root(Path(tmp))
            with self.assertRaises(ValueError):
                update.run_update(env)

    def test_update_with_mock_bundle_dir_forwards_flags(self) -> None:
        with tempfile.TemporaryDirectory() as tmp:
            root = Path(tmp)
            env = RuntimeEnv.for_root(root)
            bundle = root / "bundle"
            bundle.mkdir()
            marker = root / "called.txt"
            (bundle / "install.sh").write_text(
                f"#!/usr/bin/env bash\nprintf '%s\\n' \"$*\" > {str(marker)!r}\n",
                encoding="utf-8",
            )

            rc = update.run_update(env, bundle=str(bundle), upgrade_embed=True, no_service=True)
            self.assertEqual(rc, 0)
            self.assertEqual(marker.read_text(encoding="utf-8").strip(), "--upgrade-embed --no-service")

    def test_config_set_no_apply_subprocess(self) -> None:
        repo_src = str(Path(__file__).resolve().parents[1] / "src")
        with tempfile.TemporaryDirectory() as tmp:
            root = Path(tmp)
            proc = subprocess.run(
                [sys.executable, "-m", "agent_brain", "config", "set", "--no-apply", "embedding.dimensions=768"],
                env={"PATH": "/usr/bin:/bin", "HOME": str(root), "PYTHONPATH": repo_src},
                capture_output=True,
                text=True,
                check=True,
            )
            self.assertIn("Updated", proc.stdout)
            env = RuntimeEnv.for_root(root)
            cfg = load_config(env=env)
            self.assertEqual(cfg.embedding.dimensions, 768)
            self.assertFalse((root / "agent-brain").exists())


if __name__ == "__main__":
    unittest.main()
