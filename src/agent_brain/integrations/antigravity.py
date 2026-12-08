"""Antigravity IDE integration adapter."""

from __future__ import annotations

from pathlib import Path
from typing import Any

from ..config import AppConfig
from ..core.env import CheckResult, RuntimeEnv, read_json_dict
from .base import AgentAdapter, IntegrationContext, VERIFY_SECTION


class AntigravityAdapter(AgentAdapter):
    name = "antigravity"
    label = "Antigravity"

    @staticmethod
    def _mcp_path(env: RuntimeEnv) -> Path:
        return env.home / ".gemini" / "config" / "mcp_config.json"

    @staticmethod
    def _hooks_path(env: RuntimeEnv) -> Path:
        return env.home / ".gemini" / "config" / "hooks.json"

    @staticmethod
    def _rule_path(env: RuntimeEnv) -> Path:
        return env.home / ".gemini" / "GEMINI.md"

    def is_detected(self, env: RuntimeEnv) -> bool:
        return (env.home / ".gemini" / "config").is_dir()

    def skill_dir(self, env: RuntimeEnv) -> Path:
        return env.home / ".agents" / "skills"

    def sync(self, ctx: IntegrationContext) -> dict[str, Any]:
        print(f"[{self.name}]")
        self._sync_json_mcp(ctx, self._mcp_path(ctx.env))
        if ctx.cfg.agents.hooks:
            self._configure_hook(ctx)
        self._sync_md_rule(ctx, self._rule_path(ctx.env))
        return {}

    def _configure_hook(self, ctx: IntegrationContext) -> None:
        path = self._hooks_path(ctx.env)
        data = read_json_dict(path)
        hooks = data.setdefault("hooks", {})
        if not isinstance(hooks, dict):
            raise ValueError(f"hooks is not an object in {path}")
        desired = {
            "enabled": True,
            "SessionStart": [
                {
                    "type": "command",
                    "command": f'"{ctx.env.cli_bin}" hook session-start --harness antigravity',
                    "timeout": 5,
                }
            ],
        }
        if hooks.get("agent-brain-session-start") != desired:
            hooks["agent-brain-session-start"] = desired
            ctx.patcher.write_json(path, data)
            print(f"  [hook] configured SessionStart in {path}")

    def uninstall(self, ctx: IntegrationContext, *, no_restore_omp: bool = False) -> None:
        self._remove_json_mcp(ctx, self._mcp_path(ctx.env))
        self._remove_hook(ctx)
        self._remove_md_rule(ctx, self._rule_path(ctx.env))

    def _remove_hook(self, ctx: IntegrationContext) -> None:
        path = self._hooks_path(ctx.env)
        if not path.is_file():
            return
        data = read_json_dict(path)
        hooks = data.get("hooks")
        if not isinstance(hooks, dict) or "agent-brain-session-start" not in hooks:
            return
        del hooks["agent-brain-session-start"]
        if not hooks and len(data) == 1:
            ctx.patcher.unlink(path)
            print(f"  [hook] removed empty {path}")
            return
        ctx.patcher.write_json(path, data, backup=False)
        print(f"  [hook] removed agent-brain-session-start from {path}")

    def verify(self, env: RuntimeEnv, cfg: AppConfig) -> list[CheckResult]:
        if not self.is_detected(env):
            return []
        results = [self._verify_json_mcp(env, self._mcp_path(env))]
        if cfg.agents.hooks:
            hp = self._hooks_path(env)
            if hp.is_file() and "agent-brain-session-start" in hp.read_text(encoding="utf-8"):
                results.append(CheckResult("ok", VERIFY_SECTION, "Antigravity SessionStart hook registered"))
            else:
                results.append(CheckResult("fail", VERIFY_SECTION, "Antigravity SessionStart hook missing"))
        results.extend(self._verify_md_rule(cfg, self._rule_path(env)))
        return results
