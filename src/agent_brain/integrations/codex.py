"""OpenAI Codex CLI integration adapter."""

from __future__ import annotations

from pathlib import Path
from typing import Any

from ..config import AppConfig
from ..core.env import CheckResult, RuntimeEnv
from ..core.patcher import TOML_BEGIN, TOML_END
from .base import AgentAdapter, IntegrationContext, VERIFY_SECTION


class CodexAdapter(AgentAdapter):
    name = "codex"
    label = "Codex"

    @staticmethod
    def _config_path(env: RuntimeEnv) -> Path:
        return env.home / ".codex" / "config.toml"

    @staticmethod
    def _rule_path(env: RuntimeEnv) -> Path:
        return env.home / ".codex" / "AGENTS.md"

    def is_detected(self, env: RuntimeEnv) -> bool:
        return bool(env.which("codex")) or self._config_path(env).is_file()

    def skill_dir(self, env: RuntimeEnv) -> Path:
        return env.home / ".agents" / "skills"

    def sync(self, ctx: IntegrationContext) -> dict[str, Any]:
        print(f"[{self.name}]")
        body = (
            "[mcp_servers.basic-memory]\n"
            f'command = "{ctx.env.bm_bin}"\n'
            'args = ["mcp"]\n\n'
            "[mcp_servers.basic-memory.env]\n"
            'BASIC_MEMORY_NO_PROMOS = "1"'
        )
        if ctx.patcher.upsert_marked_block(self._config_path(ctx.env), TOML_BEGIN, TOML_END, body):
            print(f"  [mcp] updated {self._config_path(ctx.env)}")
        self._sync_md_rule(ctx, self._rule_path(ctx.env))
        return {}

    def uninstall(self, ctx: IntegrationContext, *, no_restore_omp: bool = False) -> None:
        cfg_path = self._config_path(ctx.env)
        existed = cfg_path.is_file()
        if ctx.patcher.remove_marked_block(cfg_path, TOML_BEGIN, TOML_END, remove_if_empty=True):
            if existed and not cfg_path.exists():
                print(f"  [mcp] removed empty {cfg_path}")
            else:
                print(f"  [mcp] removed agent-brain block from {cfg_path}")
        self._remove_md_rule(ctx, self._rule_path(ctx.env))

    def verify(self, env: RuntimeEnv, cfg: AppConfig) -> list[CheckResult]:
        if not self.is_detected(env):
            return []
        results: list[CheckResult] = []
        cfg_path = self._config_path(env)
        if cfg_path.is_file() and TOML_BEGIN in cfg_path.read_text(encoding="utf-8"):
            results.append(CheckResult("ok", VERIFY_SECTION, f"Codex MCP config block present ({cfg_path})"))
        else:
            results.append(CheckResult("fail", VERIFY_SECTION, f"Codex MCP config block missing ({cfg_path})"))
        results.extend(self._verify_md_rule(cfg, self._rule_path(env)))
        return results
