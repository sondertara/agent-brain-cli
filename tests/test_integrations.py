from __future__ import annotations

import stat
import sys
import tempfile
import unittest
from pathlib import Path

from agent_brain import integrations, vault
from agent_brain.config import AppConfig
from agent_brain.core.env import RuntimeEnv, VALID_AGENTS, read_json_dict, read_jsonc_dict, write_json_atomic
from agent_brain.core.patcher import MD_BEGIN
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

    def _setup_mock_opencode(self, env: RuntimeEnv, version_str: str = "opencode v2.3.2") -> Path:
        oc_script = env.bin_dir / "opencode"
        oc_script.parent.mkdir(parents=True, exist_ok=True)
        oc_script.write_text(
            f"""#!{sys.executable}
import sys
if "--version" in sys.argv:
    print({version_str!r})
""",
            encoding="utf-8",
        )
        oc_script.chmod(oc_script.stat().st_mode | stat.S_IXUSR)
        return oc_script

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
        # Seed legacy invalid nested hooks.json alongside a valid top-level user hook to test migration
        write_json_atomic(
            env.home / ".gemini" / "config" / "hooks.json",
            {
                "user-hook": {"enabled": True, "Stop": [{"type": "command", "command": "echo ok"}]},
                "hooks": {"agent-brain-session-start": {"enabled": True, "SessionStart": []}},
            },
        )
        (env.home / ".gemini" / "GEMINI.md").write_text("# Existing Antigravity Rule\n", encoding="utf-8")

        write_json_atomic(
            env.home / ".claude" / "settings.json",
            {"hooks": {"SessionStart": [{"hooks": [{"type": "command", "command": "echo user"}]}]}},
        )
        (env.home / ".claude.json").write_text("{}\n", encoding="utf-8")
        write_json_atomic(
            env.home / ".cursor" / "hooks.json",
            {"version": 1, "hooks": {"beforeShellExecution": [{"command": "echo user"}]}},
        )
        (env.home / ".omp" / "agent").mkdir(parents=True, exist_ok=True)
        (env.home / ".codex").mkdir(parents=True, exist_ok=True)
        (env.home / ".codex" / "config.toml").write_text('model = "gpt-5"\n', encoding="utf-8")
        self._setup_mock_omp(env)
        self._setup_mock_opencode(env, "opencode v2.3.2")
        oc_dir = env.config_home / "opencode"
        oc_dir.mkdir(parents=True, exist_ok=True)
        (oc_dir / "opencode.jsonc").write_text(
            '{\n  // user comment preserved before rewrite\n  "$schema": "https://opencode.ai/config.json",\n'
            '  "providers": {"magpie": {"name": "magpie"}},\n'
            '  "plugins": ["other-plugin"],\n'
            '  "mcp": {"servers": {"sibling": {"type": "remote", "url": "https://example.com"}}},\n'
            '}\n',
            encoding="utf-8",
        )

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

            # Antigravity hooks.json must use top-level `agent-brain-memory` (no outer `hooks` wrapper) and migrate legacy key
            agy_hooks = read_json_dict(env.home / ".gemini" / "config" / "hooks.json")
            self.assertNotIn("hooks", agy_hooks)
            self.assertIn("user-hook", agy_hooks)
            self.assertIn("agent-brain-memory", agy_hooks)
            self.assertIn("SessionStart", agy_hooks["agent-brain-memory"])
            self.assertIn("PreInvocation", agy_hooks["agent-brain-memory"])

            # Claude SessionStart + UserPromptSubmit preserve pre-existing hook and include matcher
            claude_hooks = read_json_dict(env.home / ".claude" / "settings.json")["hooks"]
            self.assertEqual(len(claude_hooks["SessionStart"]), 2)
            self.assertEqual(len(claude_hooks["UserPromptSubmit"]), 1)
            self.assertEqual(claude_hooks["SessionStart"][-1]["matcher"], "")
            self.assertEqual(claude_hooks["UserPromptSubmit"][-1]["matcher"], "")

            # Cursor hooks.json has sessionStart while preserving sibling hooks
            cursor_hooks = read_json_dict(env.home / ".cursor" / "hooks.json")
            self.assertEqual(cursor_hooks["version"], 1)
            self.assertIn("beforeShellExecution", cursor_hooks["hooks"])
            self.assertEqual(len(cursor_hooks["hooks"]["sessionStart"]), 1)

            # OMP has AGENTS.md rule block and managed auto-recall extension
            omp_ext = env.home / ".omp" / "agent" / "extensions" / "agent-brain.js"
            self.assertTrue(omp_ext.is_file())
            self.assertIn("// Managed by agent-brain (omp extension)", omp_ext.read_text(encoding="utf-8"))
            self.assertIn(MD_BEGIN, (env.home / ".omp" / "agent" / "AGENTS.md").read_text(encoding="utf-8"))

            # Codex has AGENTS.md and shares ~/.agents/skills (not ~/.codex/skills)
            self.assertIn(MD_BEGIN, (env.home / ".codex" / "AGENTS.md").read_text(encoding="utf-8"))
            self.assertFalse((env.home / ".codex" / "skills" / "brain-protocol").exists())

            # OpenCode v2 updated existing opencode.jsonc (no duplicate opencode.json), preserved providers/plugins
            oc_jsonc = env.config_home / "opencode" / "opencode.jsonc"
            self.assertFalse((env.config_home / "opencode" / "opencode.json").exists())
            oc_data = read_jsonc_dict(oc_jsonc)
            self.assertEqual(oc_data["$schema"], "https://opencode.ai/config.json")
            self.assertEqual(oc_data["providers"]["magpie"]["name"], "magpie")
            self.assertEqual(oc_data["plugins"], ["other-plugin"])
            self.assertIn("sibling", oc_data["mcp"]["servers"])
            self.assertEqual(
                oc_data["mcp"]["servers"]["basic-memory"],
                {
                    "type": "local",
                    "command": [str(env.bm_bin), "mcp"],
                    "environment": {"BASIC_MEMORY_NO_PROMOS": "1"},
                },
            )
            oc_plugin = env.config_home / "opencode" / "plugins" / "agent-brain.js"
            self.assertIn("// Managed by agent-brain (opencode v2)", oc_plugin.read_text(encoding="utf-8"))
            self.assertIn(MD_BEGIN, (env.config_home / "opencode" / "AGENTS.md").read_text(encoding="utf-8"))
            self.assertTrue((env.config_home / "opencode" / "skills" / "brain-protocol").is_symlink())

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

            # Sibling MCP, hook, rule, codex config preserved; Cursor/OMP/Codex/OpenCode cleaned surgically
            self.assertIn("sibling", read_json_dict(env.home / ".gemini" / "config" / "mcp_config.json")["mcpServers"])
            self.assertNotIn("basic-memory", read_json_dict(env.home / ".gemini" / "config" / "mcp_config.json")["mcpServers"])
            agy_hooks_after = read_json_dict(env.home / ".gemini" / "config" / "hooks.json")
            self.assertEqual(list(agy_hooks_after.keys()), ["user-hook"])
            claude_hooks_after = read_json_dict(env.home / ".claude" / "settings.json")["hooks"]
            self.assertEqual(len(claude_hooks_after["SessionStart"]), 1)
            self.assertNotIn("UserPromptSubmit", claude_hooks_after)
            cursor_hooks_after = read_json_dict(env.home / ".cursor" / "hooks.json")
            self.assertNotIn("sessionStart", cursor_hooks_after["hooks"])
            self.assertIn("beforeShellExecution", cursor_hooks_after["hooks"])
            self.assertFalse(omp_ext.exists())
            self.assertFalse((env.home / ".omp" / "agent" / "AGENTS.md").exists())
            self.assertFalse((env.home / ".codex" / "AGENTS.md").exists())
            self.assertFalse(oc_plugin.exists())
            self.assertFalse((env.config_home / "opencode" / "AGENTS.md").exists())
            self.assertFalse((env.config_home / "opencode" / "skills" / "brain-protocol").exists())
            oc_after = read_json_dict(oc_jsonc)
            self.assertIn("sibling", oc_after["mcp"]["servers"])
            self.assertNotIn("basic-memory", oc_after["mcp"]["servers"])
            self.assertEqual(oc_after["plugins"], ["other-plugin"])
            self.assertEqual((env.home / ".gemini" / "GEMINI.md").read_text(encoding="utf-8"), "# Existing Antigravity Rule\n")
            self.assertEqual((env.home / ".codex" / "config.toml").read_text(encoding="utf-8"), 'model = "gpt-5"\n')
            omp_state = (env.home / ".omp" / "mock-state.txt").read_text(encoding="utf-8")
            self.assertIn("memory.backend=mnemopi", omp_state)
            self.assertIn("autolearn.enabled=true", omp_state)

    def test_claude_legacy_hook_verify_fails_and_opencode_v1_to_v2_migration(self) -> None:
        with tempfile.TemporaryDirectory() as tmp:
            env = RuntimeEnv.for_root(Path(tmp))
            cfg = AppConfig()
            data_dir = cfg.storage.resolved_data_dir(env)
            vault.ensure_vault(data_dir, env)
            vault.sync_builtin_skills(env)
            env.bin_dir.mkdir(parents=True, exist_ok=True)
            env.bm_bin.write_text("#!/bin/sh\nexit 0\n", encoding="utf-8")
            env.bm_bin.chmod(0o755)
            env.cli_bin.write_text("#!/bin/sh\nexit 0\n", encoding="utf-8")
            env.cli_bin.chmod(0o755)

            # 1. Legacy Claude script should fail verify() until sync_all replaces it
            write_json_atomic(
                env.home / ".claude" / "settings.json",
                {
                    "hooks": {
                        "SessionStart": [{"hooks": [{"type": "command", "command": "python3 ~/.local/share/agent-brain/hooks/session-start.py --harness claude"}]}],
                    }
                },
            )
            write_json_atomic(env.home / ".claude.json", {})
            pre_checks = ADAPTER_REGISTRY["claude"].verify(env, cfg)
            self.assertTrue(any(c.status == "fail" and "hooks missing" in c.message for c in pre_checks), pre_checks)

            # 2. JSONC parsing preserves URLs with `//` inside strings while stripping comments & trailing commas
            oc_cfg = env.config_home / "opencode" / "opencode.jsonc"
            oc_cfg.parent.mkdir(parents=True, exist_ok=True)
            oc_cfg.write_text(
                '{\n  /* block comment */\n  "$schema": "https://opencode.ai/config.json",\n'
                '  // line comment\n  "plugin": ["other"],\n  "mcp": {"sib": {"type": "remote", "url": "https://x.test/mcp",},},\n}\n',
                encoding="utf-8",
            )
            parsed_jsonc = read_jsonc_dict(oc_cfg)
            self.assertEqual(parsed_jsonc["$schema"], "https://opencode.ai/config.json")
            self.assertEqual(parsed_jsonc["mcp"]["sib"]["url"], "https://x.test/mcp")

            # 3. Sync OpenCode v1 -> flat mcp.basic-memory + opencode v1 plugin
            self._setup_mock_opencode(env, "opencode 1.9.0")
            integrations.sync_all(cfg, env=env, agents_override="opencode")
            v1_data = read_jsonc_dict(oc_cfg)
            self.assertEqual(v1_data["mcp"]["basic-memory"]["enabled"], True)
            self.assertEqual(v1_data["mcp"]["basic-memory"]["command"], [str(env.bm_bin), "mcp"])
            plugin_path = env.config_home / "opencode" / "plugins" / "agent-brain.js"
            self.assertIn("// Managed by agent-brain (opencode v1)", plugin_path.read_text(encoding="utf-8"))
            self.assertTrue(all(c.status == "ok" for c in ADAPTER_REGISTRY["opencode"].verify(env, cfg)))

            # 4. Upgrade OpenCode binary to v2 -> sync migrates mcp.basic-memory -> mcp.servers.basic-memory & upgrades plugin
            self._setup_mock_opencode(env, "opencode v2.3.2")
            integrations.sync_all(cfg, env=env, agents_override="opencode")
            v2_data = read_jsonc_dict(oc_cfg)
            self.assertNotIn("basic-memory", v2_data["mcp"])
            self.assertEqual(v2_data["mcp"]["servers"]["basic-memory"]["command"], [str(env.bm_bin), "mcp"])
            self.assertIn("sib", v2_data["mcp"])  # unrelated keys preserved
            self.assertIn("// Managed by agent-brain (opencode v2)", plugin_path.read_text(encoding="utf-8"))
            self.assertTrue(all(c.status == "ok" for c in ADAPTER_REGISTRY["opencode"].verify(env, cfg)))

    def test_uninstall_unlink_policy(self) -> None:
        with tempfile.TemporaryDirectory() as tmp:
            env = RuntimeEnv.for_root(Path(tmp))
            cfg = AppConfig()
            data_dir = cfg.storage.resolved_data_dir(env)
            vault.ensure_vault(data_dir, env)
            vault.sync_builtin_skills(env)
            self._seed_host_agents(env, data_dir)

            integrations.sync_all(cfg, env=env)
            (env.home / ".codex" / "config.toml").unlink()
            state_after_drop = integrations.sync_all(cfg, env=env)
            self.assertNotIn("codex", state_after_drop["agents"])

            custom_link = env.home / ".agents" / "skills" / "my-vault-skill"
            self.assertTrue(custom_link.is_symlink())

            integrations.uninstall_all(cfg, env=env, skill_policy="unlink")
            self.assertFalse(custom_link.exists() or custom_link.is_symlink())
            self.assertTrue((data_dir / "skills" / "my-vault-skill" / "SKILL.md").is_file())


if __name__ == "__main__":
    unittest.main()
