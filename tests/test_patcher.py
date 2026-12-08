from __future__ import annotations

import stat
import tempfile
import unittest
from pathlib import Path

from agent_brain.core.env import RuntimeEnv, read_json_dict
from agent_brain.core.patcher import FilePatcher, MD_BEGIN, MD_END, TOML_BEGIN, TOML_END


class TestPatcher(unittest.TestCase):
    def test_atomic_write_and_single_shot_backup(self) -> None:
        with tempfile.TemporaryDirectory() as tmp:
            env = RuntimeEnv.for_root(Path(tmp))
            patcher = FilePatcher(env)
            target = env.home / ".gemini" / "GEMINI.md"
            target.parent.mkdir(parents=True, exist_ok=True)
            target.write_text("# User Existing Rule\n", encoding="utf-8")

            changed = patcher.upsert_marked_block(target, MD_BEGIN, MD_END, "Block v1")
            self.assertTrue(changed)
            changed2 = patcher.upsert_marked_block(target, MD_BEGIN, MD_END, "Block v2")
            self.assertTrue(changed2)
            # Second identical write is a no-op
            self.assertFalse(patcher.upsert_marked_block(target, MD_BEGIN, MD_END, "Block v2"))

            backup_files = list(env.backups_dir.glob("*.orig"))
            self.assertEqual(len(backup_files), 1)
            self.assertEqual(backup_files[0].read_text(encoding="utf-8"), "# User Existing Rule\n")
            self.assertIn("# User Existing Rule", target.read_text(encoding="utf-8"))
            self.assertIn("Block v2", target.read_text(encoding="utf-8"))

            patcher.remove_marked_block(target, MD_BEGIN, MD_END, remove_if_empty=True)
            self.assertEqual(target.read_text(encoding="utf-8"), "# User Existing Rule\n")

    def test_remove_empty_marked_file_and_mode(self) -> None:
        with tempfile.TemporaryDirectory() as tmp:
            env = RuntimeEnv.for_root(Path(tmp))
            patcher = FilePatcher(env)
            toml_path = env.home / ".codex" / "config.toml"

            patcher.upsert_marked_block(toml_path, TOML_BEGIN, TOML_END, "[mcp_servers.basic-memory]")
            self.assertTrue(toml_path.is_file())
            patcher.remove_marked_block(toml_path, TOML_BEGIN, TOML_END, remove_if_empty=True)
            self.assertFalse(toml_path.exists())

            secret_path = env.config_dir / "test.json"
            patcher.write_json(secret_path, {"ok": True}, backup=False, mode=0o600)
            self.assertEqual(stat.S_IMODE(secret_path.stat().st_mode), 0o600)

    def test_mcp_server_merge_and_removal(self) -> None:
        with tempfile.TemporaryDirectory() as tmp:
            env = RuntimeEnv.for_root(Path(tmp))
            patcher = FilePatcher(env)
            mcp_path = env.home / ".cursor" / "mcp.json"
            patcher.write_json(
                mcp_path,
                {"theme": "dark", "mcpServers": {"other-tool": {"command": "echo"}}},
                backup=False,
            )

            entry = {"command": str(env.bm_bin), "args": ["mcp"], "env": {"BASIC_MEMORY_NO_PROMOS": "1"}}
            self.assertTrue(patcher.upsert_mcp_server(mcp_path, "basic-memory", entry))
            self.assertFalse(patcher.upsert_mcp_server(mcp_path, "basic-memory", entry))

            data = read_json_dict(mcp_path)
            self.assertEqual(data["theme"], "dark")
            self.assertIn("other-tool", data["mcpServers"])
            self.assertEqual(data["mcpServers"]["basic-memory"], entry)

            self.assertTrue(patcher.remove_mcp_server(mcp_path, "basic-memory"))
            data_after = read_json_dict(mcp_path)
            self.assertIn("other-tool", data_after["mcpServers"])
            self.assertNotIn("basic-memory", data_after["mcpServers"])


if __name__ == "__main__":
    unittest.main()
