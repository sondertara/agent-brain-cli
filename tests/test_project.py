from __future__ import annotations

import tempfile
import unittest
from pathlib import Path

from agent_brain import project, vault
from agent_brain.config import AppConfig
from agent_brain.core.env import RuntimeEnv


class TestProject(unittest.TestCase):
    def test_sanitize_slug_unicode_and_invalid(self) -> None:
        self.assertEqual(project.sanitize_slug("测试 非Git 项目"), "测试-非Git-项目")
        self.assertEqual(project.sanitize_slug("my/repo:app"), "my-repo-app")
        for bad in ("", "...", "_template"):
            with self.assertRaises(ValueError):
                project.sanitize_slug(bad)

    def test_non_git_chinese_project_init_resolve_and_remove(self) -> None:
        with tempfile.TemporaryDirectory() as tmp:
            root = Path(tmp)
            env = RuntimeEnv.for_root(root)
            cfg = AppConfig()
            data_dir = cfg.storage.resolved_data_dir(env)
            vault.ensure_vault(data_dir, env)

            non_git_proj = root / "工作区" / "测试非Git项目"
            nested = non_git_proj / "子目录" / "深层"
            nested.mkdir(parents=True)

            slug, mem_dir = project.init_project(cfg, str(non_git_proj), None, env=env)
            self.assertEqual(slug, "测试非Git项目")
            self.assertTrue((mem_dir / "pitfalls.md").is_file())
            self.assertTrue((mem_dir / "decisions.md").is_file())
            self.assertFalse((mem_dir / "index.md").exists())
            self.assertFalse((non_git_proj / ".agents").exists())
            self.assertFalse((data_dir / "memory" / "global" / "index.md").exists())

            matched = project.resolve_project(nested, None, data_dir / "memory" / "projects", env=env)
            self.assertEqual(matched, ("测试非Git项目", mem_dir))

            rows = project.list_projects(cfg, env=env)
            self.assertEqual(len(rows), 1)
            self.assertTrue(rows[0]["has_memory"])

            project.remove_project(cfg, slug, env=env, purge=True)
            self.assertFalse(mem_dir.exists())
            self.assertIsNone(project.resolve_project(nested, None, data_dir / "memory" / "projects", env=env))

    def test_vcs_and_agent_marker_fallback_tiers(self) -> None:
        with tempfile.TemporaryDirectory() as tmp:
            root = Path(tmp)
            env = RuntimeEnv.for_root(root)
            cfg = AppConfig()
            data_dir = cfg.storage.resolved_data_dir(env)
            vault.ensure_vault(data_dir, env)

            git_proj = root / "repos" / "demo-service"
            (git_proj / ".git").mkdir(parents=True)
            subdir = git_proj / "pkg" / "sub"
            subdir.mkdir(parents=True)

            # Create memory directory directly without local projects.json binding to test Tier 3 (.git)
            proj_pit = data_dir / "memory" / "projects" / "demo-service" / "pitfalls.md"
            proj_pit.parent.mkdir(parents=True)
            proj_pit.write_text("# Demo Service Pitfalls\n", encoding="utf-8")

            found = project.resolve_project(subdir, None, data_dir / "memory" / "projects", env=env)
            self.assertEqual(found, ("demo-service", proj_pit.parent))


if __name__ == "__main__":
    unittest.main()
