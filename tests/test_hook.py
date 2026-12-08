from __future__ import annotations

import json
import tempfile
import time
import unittest
from pathlib import Path

from agent_brain import hook, project, vault
from agent_brain.config import AppConfig
from agent_brain.core.env import RuntimeEnv


class TestHook(unittest.TestCase):
    def test_hook_formats_and_latency(self) -> None:
        with tempfile.TemporaryDirectory() as tmp:
            root = Path(tmp)
            env = RuntimeEnv.for_root(root)
            cfg = AppConfig()
            data_dir = cfg.storage.resolved_data_dir(env)
            vault.ensure_vault(data_dir, env)

            proj_dir = root / "workspace" / "alpha"
            proj_dir.mkdir(parents=True)
            project.init_project(cfg, str(proj_dir), None, env=env)

            t0 = time.perf_counter()
            brief = hook.build_brief({"cwd": str(proj_dir), "workspacePaths": [str(proj_dir)]}, env=env)
            elapsed_ms = (time.perf_counter() - t0) * 1000

            self.assertIn("Global L0 Index", brief)
            self.assertIn("Active Project L0 Index (`projects/alpha/index.md`)", brief)
            self.assertLess(elapsed_ms, 20.0)

            agy = json.loads(hook.format_output("antigravity", brief))
            self.assertEqual(agy["injectSteps"][0]["systemMessage"]["systemMessage"], brief)

            claude = json.loads(hook.format_output("claude", brief))
            self.assertEqual(claude["hookSpecificOutput"]["hookEventName"], "SessionStart")
            self.assertEqual(claude["hookSpecificOutput"]["additionalContext"], brief)

            self.assertEqual(hook.format_output("plain", brief), brief)
            self.assertEqual(hook.format_output("antigravity", ""), "{}")


if __name__ == "__main__":
    unittest.main()
