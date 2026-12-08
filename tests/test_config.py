from __future__ import annotations

import tempfile
import unittest
from pathlib import Path

from agent_brain.config import (
    AppConfig,
    load_config,
    render_toml,
    save_config,
    set_config_values,
    validate_config,
)
from agent_brain.core.env import RuntimeEnv


class TestConfig(unittest.TestCase):
    def test_defaults_and_validation(self) -> None:
        cfg = AppConfig()
        self.assertEqual(cfg.embedding.provider, "openai")
        self.assertEqual(cfg.embedding.dimensions, 1024)
        self.assertEqual(cfg.skills.on_uninstall, "materialize")
        self.assertIs(validate_config(cfg), cfg)

        bad = AppConfig()
        bad.embedding.provider = "unknown"
        with self.assertRaises(ValueError):
            validate_config(bad)

        bad2 = AppConfig()
        bad2.embedding.dimensions = 0
        with self.assertRaises(ValueError):
            validate_config(bad2)

        bad3 = AppConfig()
        bad3.embedding.min_similarity = 1.5
        with self.assertRaises(ValueError):
            validate_config(bad3)

        bad4 = AppConfig()
        bad4.skills.on_uninstall = "delete"
        with self.assertRaises(ValueError):
            validate_config(bad4)

        bad5 = AppConfig()
        bad5.agents.targets = ["antigravity", "invalid-ide"]
        with self.assertRaises(ValueError):
            validate_config(bad5)

    def test_set_config_values_and_roundtrip(self) -> None:
        with tempfile.TemporaryDirectory() as tmp:
            env = RuntimeEnv.for_root(Path(tmp))
            cfg = AppConfig()
            set_config_values(
                cfg,
                [
                    "storage.data_dir=~/vault-x",
                    "embedding.dimensions=768",
                    "embedding.min_similarity=0.42",
                    "embedding.reranker_enabled=yes",
                    "agents.targets=antigravity, claude",
                    "skills.on_uninstall=unlink",
                ],
            )
            self.assertEqual(cfg.embedding.dimensions, 768)
            self.assertAlmostEqual(cfg.embedding.min_similarity, 0.42)
            self.assertTrue(cfg.embedding.reranker_enabled)
            self.assertEqual(cfg.agents.targets, ["antigravity", "claude"])
            self.assertEqual(cfg.skills.on_uninstall, "unlink")

            saved = save_config(cfg, env=env)
            self.assertEqual(saved, env.config_file)
            loaded = load_config(env=env)
            self.assertEqual(render_toml(loaded), render_toml(cfg))

            set_config_values(cfg, ["agents.targets=auto"])
            self.assertEqual(cfg.agents.targets, "auto")

    def test_resolved_data_dir_expansion_and_env_override(self) -> None:
        with tempfile.TemporaryDirectory() as tmp:
            root = Path(tmp)
            env = RuntimeEnv.for_root(root)
            cfg = AppConfig()
            self.assertEqual(cfg.storage.resolved_data_dir(env), (root.resolve() / "agent-brain"))

            env_override = RuntimeEnv.for_root(
                root,
                environ={"AGENT_BRAIN_DATA_DIR": "~/custom-brain", "PATH": str(root / ".local" / "bin")},
            )
            self.assertEqual(cfg.storage.resolved_data_dir(env_override), (root.resolve() / "custom-brain"))


if __name__ == "__main__":
    unittest.main()
