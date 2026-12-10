from __future__ import annotations

import os
import sqlite3
import tempfile
import time
import unittest
import warnings
from pathlib import Path

from agent_brain import project, recall, vault
from agent_brain.config import AppConfig
from agent_brain.core.env import RuntimeEnv


class TestRecall(unittest.TestCase):
    def test_trivial_prompt_filter(self) -> None:
        for text in ("", "   ", "ok", "好的", "开始吧", "push下吧", "/compact", "继续。", "hello", "Hello!", "hi", "你好", "在吗？"):
            self.assertTrue(recall.is_trivial_prompt(text), f"expected trivial: {text!r}")
        for text in ("fix webkitgtk portal css", "帮我排查 glibc 2.31 兼容性", "bwrap"):
            self.assertFalse(recall.is_trivial_prompt(text), f"expected non-trivial: {text!r}")

    def test_domain_matching_with_substring_and_relative_paths(self) -> None:
        with tempfile.TemporaryDirectory() as tmp:
            root = Path(tmp)
            env = RuntimeEnv.for_root(root)
            cfg = AppConfig()
            data_dir = cfg.storage.resolved_data_dir(env)
            vault.ensure_vault(data_dir, env)

            (data_dir / "memory" / "domains" / "frontend-svelte.md").write_text(
                "---\ntitle: Svelte\nmatch_files:\n  - svelte.config.js\n  - web/svelte/package.json:svelte\n---\n- [stack] Svelte 5 bits-ui\n",
                encoding="utf-8",
            )
            ws = root / "workspace" / "app"
            (ws / "web" / "svelte").mkdir(parents=True)
            (ws / "web" / "svelte" / "package.json").write_text('{"dependencies":{"svelte":"^5.0.0"}}', encoding="utf-8")

            matched = recall.match_domain_files(data_dir, [ws], excluded=set())
            self.assertEqual([rel for rel, _ in matched], ["domains/frontend-svelte.md"])

    def test_multi_domain_attach_supports_up_to_four_cards(self) -> None:
        with tempfile.TemporaryDirectory() as tmp:
            root = Path(tmp)
            env = RuntimeEnv.for_root(root)
            cfg = AppConfig()
            data_dir = cfg.storage.resolved_data_dir(env)
            vault.ensure_vault(data_dir, env)

            for fname, marker in (
                ("frontend-svelte.md", "svelte.config.js"),
                ("go.md", "go.mod"),
                ("python.md", "pyproject.toml"),
            ):
                (data_dir / "memory" / "domains" / fname).write_text(
                    f"---\ntitle: {fname}\nmatch_files: [{marker}]\n---\n- [stack] {fname}\n",
                    encoding="utf-8",
                )

            ws = root / "workspace" / "polyglot"
            ws.mkdir(parents=True)
            for marker in ("svelte.config.js", "go.mod", "pyproject.toml"):
                (ws / marker).write_text("", encoding="utf-8")

            matched = recall.match_domain_files(data_dir, [ws], excluded=set())
            self.assertEqual(
                [rel for rel, _ in matched],
                ["domains/frontend-svelte.md", "domains/go.md", "domains/python.md"],
            )

    def test_routine_prompts_and_path_dirs_do_not_leak_false_positives(self) -> None:
        with tempfile.TemporaryDirectory() as tmp:
            root = Path(tmp)
            env = RuntimeEnv.for_root(root)
            cfg = AppConfig()
            data_dir = cfg.storage.resolved_data_dir(env)
            vault.ensure_vault(data_dir, env)

            ws_a = root / "workspace" / "alpha"
            ws_b = root / "workspace" / "beta"
            ws_a.mkdir(parents=True)
            ws_b.mkdir(parents=True)
            project.init_project(cfg, str(ws_a), None, env=env)
            project.init_project(cfg, str(ws_b), None, env=env)

            (data_dir / "memory" / "projects" / "beta" / "pitfalls.md").write_text(
                "# Beta\n## Observations\n- [pitfall] Beta storage server dir config tmp css html pitfall\n",
                encoding="utf-8",
            )
            (data_dir / "memory" / "domains" / "web.md").write_text(
                "# Web\n## Observations\n- [style] Prefer clean css and html templates with env config\n",
                encoding="utf-8",
            )

            for routine in (
                "check /home/user/local/storage/my-file-20261209.tar.gz",
                "update model config list and env dir",
                "clean up tmp logs and build html css",
                "把这个模块拆成两个文件，保持职责单一",
            ):
                res = recall.recall_observations(routine, cwd=ws_a, allow_sync=False, env=env, cfg=cfg)
                self.assertEqual(res.hits, [], f"unexpected hits for routine prompt {routine!r}: {res.hits}")

    def test_greetings_host_agent_names_and_uuids_do_not_cause_lexical_noise(self) -> None:
        with tempfile.TemporaryDirectory() as tmp:
            root = Path(tmp)
            env = RuntimeEnv.for_root(root)
            cfg = AppConfig()
            data_dir = cfg.storage.resolved_data_dir(env)
            vault.ensure_vault(data_dir, env)

            playbook = data_dir / "memory" / "playbooks" / "go-and-omp.md"
            playbook.parent.mkdir(parents=True, exist_ok=True)
            playbook.write_text(
                "# Notes\n## Observations\n"
                "- [binary-size] Build hello baseline binary with -s -w\n"
                "- [omp-gui] Legacy omp client requires glibc 2.28 compatibility shim\n"
                "- [release] Commit 79d87ed fixed mnemopi batch size\n",
                encoding="utf-8",
            )

            for noisy in (
                "hello",
                "say hello",
                "看下这个omp会话： 01a25e9a-3703-770f-b6b2-78e244d40e38 与 commit 79d87ed",
            ):
                res = recall.recall_observations(noisy, cwd=root, allow_sync=False, env=env, cfg=cfg)
                self.assertEqual(res.hits, [], f"unexpected lexical hits for {noisy!r}: {res.hits}")

            res_real = recall.recall_observations("omp client glibc 2.28 issue", cwd=root, allow_sync=False, env=env, cfg=cfg)
            self.assertTrue(any("glibc 2.28" in h.content for h in res_real.hits), res_real.hits)

    def test_scoped_isolation_and_cross_project_rare_term_override(self) -> None:
        with tempfile.TemporaryDirectory() as tmp:
            root = Path(tmp)
            env = RuntimeEnv.for_root(root)
            cfg = AppConfig()
            data_dir = cfg.storage.resolved_data_dir(env)
            vault.ensure_vault(data_dir, env)

            ws_a = root / "workspace" / "proj-a"
            ws_b = root / "workspace" / "proj-b"
            ws_a.mkdir(parents=True)
            ws_b.mkdir(parents=True)
            project.init_project(cfg, str(ws_a), None, env=env)
            project.init_project(cfg, str(ws_b), None, env=env)

            (data_dir / "memory" / "domains" / "linux-packaging.md").write_text(
                "# Linux\n## Observations\n- [environment] Kylin V10 glibc 2.31 wheel floor requires manylinux_2_28\n",
                encoding="utf-8",
            )
            (data_dir / "memory" / "projects" / "proj-a" / "decisions.md").write_text(
                "# A\n## Observations\n- [decision] Never shell out to pkill -f on gateway service\n",
                encoding="utf-8",
            )
            (data_dir / "memory" / "projects" / "proj-b" / "pitfalls.md").write_text(
                "# B\n## Observations\n- [pitfall] PyInstaller inside bwrap fails unless --die-with-parent and tmpfs /tmp are set\n- [pitfall] Proj-B unrelated MySQL collation issue\n",
                encoding="utf-8",
            )

            # Query about Proj-A + glibc packaging should NOT leak Proj-B's MySQL pitfall
            res1 = recall.recall_observations(
                "Check glibc 2.31 manylinux compatibility for packaging",
                cwd=ws_a,
                allow_sync=False,
                env=env,
                cfg=cfg,
            )
            paths1 = [h.file_path for h in res1.hits]
            self.assertIn("domains/linux-packaging.md", paths1)
            self.assertFalse(any("proj-b" in p for p in paths1))

            # Query mentioning rare entity `bwrap` allows cross-project pitfall from proj-b (still no MySQL leak)
            res2 = recall.recall_observations(
                "Review bwrap sandbox flags and --die-with-parent behavior",
                cwd=ws_a,
                allow_sync=False,
                env=env,
                cfg=cfg,
            )
            contents2 = "\n".join(h.content for h in res2.hits)
            self.assertIn("bwrap", contents2)
            self.assertNotIn("collation", contents2)

    def test_mtime_dirty_detection_debounce(self) -> None:
        with tempfile.TemporaryDirectory() as tmp:
            root = Path(tmp)
            env = RuntimeEnv.for_root(root)
            cfg = AppConfig()
            data_dir = cfg.storage.resolved_data_dir(env)
            vault.ensure_vault(data_dir, env)

            # Create mock bm binary and memory.db with older mtime
            env.bin_dir.mkdir(parents=True, exist_ok=True)
            marker = root / "reindex_count.txt"
            env.bm_bin.write_text(
                f"#!/bin/sh\necho x >> {str(marker)!r}\n",
                encoding="utf-8",
            )
            env.bm_bin.chmod(0o755)
            env.bm_db_file.parent.mkdir(parents=True, exist_ok=True)
            conn = sqlite3.connect(str(env.bm_db_file))
            conn.close()

            old_ns = 1_700_000_000_000_000_000
            os.utime(env.bm_db_file, ns=(old_ns, old_ns))
            note = data_dir / "memory" / "core" / "profile.md"
            os.utime(note, ns=(old_ns + 5_000_000_000, old_ns + 5_000_000_000))

            with warnings.catch_warnings():
                warnings.simplefilter("ignore", ResourceWarning)
                self.assertTrue(recall.maybe_trigger_background_sync(data_dir, env))
                # Second call within 30s debounce window must not spawn again
                self.assertFalse(recall.maybe_trigger_background_sync(data_dir, env))
                time.sleep(0.05)


if __name__ == "__main__":
    unittest.main()
