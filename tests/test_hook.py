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
    def test_two_stage_hooks_formats_latency_and_dedup(self) -> None:
        with tempfile.TemporaryDirectory() as tmp:
            root = Path(tmp)
            env = RuntimeEnv.for_root(root)
            cfg = AppConfig()
            data_dir = cfg.storage.resolved_data_dir(env)
            vault.ensure_vault(data_dir, env)

            go_domain = data_dir / "memory" / "domains" / "go.md"
            go_domain.write_text(
                "---\ntitle: Go Preferences\nmatch_files: [go.mod]\n---\n## Observations\n- [stack] CGO_ENABLED=0 static builds\n",
                encoding="utf-8",
            )
            py_domain = data_dir / "memory" / "domains" / "python.md"
            py_domain.write_text(
                "---\ntitle: Python Preferences\nmatch_files: [pyproject.toml]\n---\n## Observations\n- [packaging] uv zipapp CLI\n",
                encoding="utf-8",
            )

            alpha_dir = root / "workspace" / "alpha"
            beta_dir = root / "workspace" / "beta"
            alpha_dir.mkdir(parents=True)
            beta_dir.mkdir(parents=True)
            (alpha_dir / "go.mod").write_text("module alpha\n", encoding="utf-8")
            project.init_project(cfg, str(alpha_dir), None, env=env)
            project.init_project(cfg, str(beta_dir), None, env=env)
            (data_dir / "memory" / "projects" / "alpha" / "pitfalls.md").write_text(
                "# Pitfalls\n## Observations\n- [pitfall] Never kill port 23424 daemon\n",
                encoding="utf-8",
            )
            (data_dir / "memory" / "projects" / "beta" / "pitfalls.md").write_text(
                "# Pitfalls\n## Observations\n- [pitfall] Beta secret bwrap flag pitfall\n",
                encoding="utf-8",
            )

            art_dir = root / "artifacts"
            payload = {
                "cwd": str(alpha_dir),
                "workspacePaths": [str(alpha_dir)],
                "artifactDirectoryPath": str(art_dir),
                "conversationId": "conv-1",
            }
            t0 = time.perf_counter()
            brief = hook.build_session_start_brief(payload, env=env)
            elapsed_ms = (time.perf_counter() - t0) * 1000

            self.assertIn("workspace-baseline", brief)
            self.assertIn("Core Environment", brief)
            self.assertIn("CGO_ENABLED=0 static builds", brief)
            self.assertIn("Never kill port 23424 daemon", brief)
            self.assertNotIn("uv zipapp CLI", brief)
            self.assertNotIn("beta", brief)
            self.assertLess(elapsed_ms, 25.0)

            agy = json.loads(hook.format_output("antigravity", brief, event="SessionStart"))
            self.assertEqual(agy["injectSteps"][0]["systemMessage"]["systemMessage"], brief)

            claude = json.loads(hook.format_output("claude", brief, event="SessionStart"))
            self.assertEqual(claude["hookSpecificOutput"]["hookEventName"], "SessionStart")
            self.assertEqual(claude["hookSpecificOutput"]["additionalContext"], brief)

            # Cursor sends snake_case `workspace_roots` and `conversation_id` without `cwd`
            cursor_brief = hook.build_session_start_brief(
                {"workspace_roots": [str(alpha_dir)], "conversation_id": "cursor-conv-1"},
                env=env,
            )
            self.assertIn("CGO_ENABLED=0 static builds", cursor_brief)
            self.assertIn("Never kill port 23424 daemon", cursor_brief)
            self.assertNotIn("beta", cursor_brief)
            cursor_out = json.loads(hook.format_output("cursor", cursor_brief, event="SessionStart"))
            self.assertEqual(cursor_out, {"additional_context": cursor_brief})
            self.assertEqual(hook.format_output("cursor", "", event="SessionStart"), "{}")

            # Follow-up invocationNum > 0 in same turn must return empty
            self.assertEqual(
                hook.build_prompt_recall_brief(
                    {**payload, "invocationNum": 1, "lastUserInput": "Need bwrap sandbox review"},
                    env=env,
                ),
                "",
            )
            # Trivial confirmation must return empty
            self.assertEqual(
                hook.build_prompt_recall_brief(
                    {**payload, "invocationNum": 0, "lastUserInput": "push下吧"},
                    env=env,
                ),
                "",
            )
            # Unrelated domain/playbook or cross-project rare term (bwrap) recalled once, then deduped on turn 2
            recall_1 = hook.build_prompt_recall_brief(
                {**payload, "invocationNum": 0, "lastUserInput": "Review bwrap sandbox flags"},
                env=env,
            )
            self.assertIn("bwrap", recall_1)
            self.assertNotIn("CGO_ENABLED=0 static builds", recall_1)  # already seen in Stage 1
            recall_2 = hook.build_prompt_recall_brief(
                {**payload, "invocationNum": 0, "lastUserInput": "Review bwrap sandbox flags"},
                env=env,
            )
            self.assertEqual(recall_2, "")

            claude_ups = json.loads(hook.format_output("claude", recall_1, event="UserPromptSubmit"))
            self.assertEqual(claude_ups["hookSpecificOutput"]["hookEventName"], "UserPromptSubmit")
            self.assertEqual(hook.format_output("antigravity", "", event="PreInvocation"), "{}")


if __name__ == "__main__":
    unittest.main()
