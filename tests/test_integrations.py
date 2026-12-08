from __future__ import annotations

import stat
import sys
import tempfile
import unittest
from pathlib import Path

from agent_brain import integrations, vault
from agent_brain.config import AppConfig
from agent_brain.core.env import RuntimeEnv, VALID_AGENTS, read_json_dict, write_json_atomic
from agent_brain.integrations import ADAPTER_REGISTRY


class TestIntegrations(unittest.TestCase):
    def _setup_mock_omp(self, env: RuntimeEnv) -> Path:
        omp_state_file = env.home / ".omp" / "mock-state.txt"
        omp_script = env.bin_dir / "omp"
        omp_script.parent.mkdir(parents=True, exist_ok=True)
        omp_script.write_text(
            f"""#!{sys.executable}
import pathlib, sys
state_path = pathlib.Path({str(omp_state_file)!r})
data = {{}}
if state_path.exists():
    for ln in state_path.read_text().splitlines():
        if "=" in ln:
            k, v = ln.split("=", 1)
            data[k] = v
if sys.argv[1:3] == ["config", "get"]:
    print(data.get(sys.argv[3], "true" if sys.argv[3] == "autolearn.enabled" else "mnemopi"))
elif sys.argv[1:3] == ["config", "set"]:
    data[sys.argv[3]] = sys.argv[4]
    state_path.parent.mkdir(parents=True, exist_ok=True)
    state_path.write_text("\\n".join(f"{{k}}={{v}}" for k, v in data.items()) + "\\n")
""",
            encoding="utf-8",
        )
        omp_script.chmod(omp_script.stat().st_mode | stat.S_IXUSR)
        return omp_state_file

    def _seed_host_agents(self, env: RuntimeEnv, data_dir: Path) -> None:
        env.bin_dir.mkdir(parents=True, exist_ok=True)
        env.bm_bin.write_text("#!/bin/sh\nexit 0\n", encoding="utf-8")
        env.bm_bin.chmod(0o755)
        env.cli_bin.write_text("#!/bin/sh\nexit 0\n", encoding="utf-8")
        env.cli_bin.chmod(0o755)

        write_json_atomic(
            env.home / ".gemini" / "config" / "mcp_config.json",
            {"mcpServers": {"sibling": {"command": "node"}}},
        )
        (env.home / ".gemini" / "GEMINI.md").write_text("# Existing Antigravity Rule\n", encoding="utf-8")

        write_json_atomic(
            env.home / ".claude" / "settings.json",
            {"hooks": {"SessionStart": [{"hooks": [{"type": "command", "command": "echo user"}]}]}},
        )
        (env.home / ".claude.json").write_text("{}\n", encoding="utf-8")
        (env.home / ".cursor").mkdir(parents=True, exist_ok=True)
        (env.home / ".omp" / "agent").mkdir(parents=True, exist_ok=True)
        (env.home / ".codex").mkdir(parents=True, exist_ok=True)
        (env.home / ".codex" / "config.toml").write_text('model = "gpt-5"\n', encoding="utf-8")
        self._setup_mock_omp(env)

        existing_skill = env.home / ".agents" / "skills" / "my-existing-skill" / "SKILL.md"
        existing_skill.parent.mkdir(parents=True, exist_ok=True)
        existing_skill.write_text("---\nname: my-existing-skill\ndescription: user\n---\n", encoding="utf-8")

        vault_skill = data_dir / "skills" / "my-vault-skill" / "SKILL.md"
        vault_skill.parent.mkdir(parents=True, exist_ok=True)
        vault_skill.write_text("---\nname: my-vault-skill\ndescription: custom\n---\n", encoding="utf-8")

    def test_registry_sync_verify_idempotency_and_uninstall_materialize(self) -> None:
        self.assertEqual(tuple(ADAPTER_REGISTRY.keys()), VALID_AGENTS)

        with tempfile.TemporaryDirectory() as tmp:
            env = RuntimeEnv.for_root(Path(tmp))
            cfg = AppConfig()
            data_dir = cfg.storage.resolved_data_dir(env)
            vault.ensure_vault(data_dir, env)
            vault.sync_builtin_skills(env)
            self._seed_host_agents(env, data_dir)

            state1 = integrations.sync_all(cfg, env=env, installed_embed_service=True)
            self.assertEqual(set(state1["agents"]), set(VALID_AGENTS))
            self.assertTrue(state1["installed_embed_service"])
            self.assertEqual(state1["omp_prev"], {"memory.backend": "mnemopi", "autolearn.enabled": "true"})

            # Antigravity MCP must NOT contain toolTimeout
            agy_mcp = read_json_dict(env.home / ".gemini" / "config" / "mcp_config.json")["mcpServers"]["basic-memory"]
            self.assertNotIn("toolTimeout", agy_mcp)
            self.assertIn("sibling", read_json_dict(env.home / ".gemini" / "config" / "mcp_config.json")["mcpServers"])

            # Claude SessionStart preserves pre-existing hook
            claude_ss = read_json_dict(env.home / ".claude" / "settings.json")["hooks"]["SessionStart"]
            self.assertEqual(len(claude_ss), 2)

            # Second sync preserves sticky installed_embed_service=True
            state2 = integrations.sync_all(cfg, env=env, installed_embed_service=None)
            self.assertTrue(state2["installed_embed_service"])
            self.assertEqual(state2["builtin_links"], state1["builtin_links"])
            self.assertEqual(state2["user_skill_links"], state1["user_skill_links"])

            checks = integrations.verify_all(cfg, env)
            self.assertTrue(all(c.status == "ok" for c in checks), [c for c in checks if c.status != "ok"])

            # Uninstall with materialize policy
            integrations.uninstall_all(cfg, env=env, skill_policy="materialize")

            # Builtin skill unlinked, custom vault skill materialized, user existing skill preserved
            self.assertFalse((env.home / ".agents" / "skills" / "brain-protocol").exists())
            materialized = env.home / ".agents" / "skills" / "my-vault-skill"
            self.assertTrue(materialized.is_dir())
            self.assertFalse(materialized.is_symlink())
            self.assertTrue((materialized / "SKILL.md").is_file())
            self.assertTrue((env.home / ".agents" / "skills" / "my-existing-skill" / "SKILL.md").is_file())

            # Sibling MCP, hook, rule, codex config preserved
            self.assertIn("sibling", read_json_dict(env.home / ".gemini" / "config" / "mcp_config.json")["mcpServers"])
            self.assertNotIn("basic-memory", read_json_dict(env.home / ".gemini" / "config" / "mcp_config.json")["mcpServers"])
            self.assertEqual(len(read_json_dict(env.home / ".claude" / "settings.json")["hooks"]["SessionStart"]), 1)
            self.assertEqual((env.home / ".gemini" / "GEMINI.md").read_text(encoding="utf-8"), "# Existing Antigravity Rule\n")
            self.assertEqual((env.home / ".codex" / "config.toml").read_text(encoding="utf-8"), 'model = "gpt-5"\n')
            omp_state = (env.home / ".omp" / "mock-state.txt").read_text(encoding="utf-8")
            self.assertIn("memory.backend=mnemopi", omp_state)
            self.assertIn("autolearn.enabled=true", omp_state)

    def test_uninstall_unlink_policy(self) -> None:
        with tempfile.TemporaryDirectory() as tmp:
            env = RuntimeEnv.for_root(Path(tmp))
            cfg = AppConfig()
            data_dir = cfg.storage.resolved_data_dir(env)
            vault.ensure_vault(data_dir, env)
            vault.sync_builtin_skills(env)
            self._seed_host_agents(env, data_dir)

            integrations.sync_all(cfg, env=env)
            custom_link = env.home / ".agents" / "skills" / "my-vault-skill"
            self.assertTrue(custom_link.is_symlink())

            integrations.uninstall_all(cfg, env=env, skill_policy="unlink")
            self.assertFalse(custom_link.exists() or custom_link.is_symlink())
            self.assertTrue((data_dir / "skills" / "my-vault-skill" / "SKILL.md").is_file())


if __name__ == "__main__":
    unittest.main()
