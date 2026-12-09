"""Antigravity IDE integration adapter."""

from __future__ import annotations

from pathlib import Path
from typing import Any

from ..config import AppConfig
from ..core.env import CheckResult, RuntimeEnv, read_json_dict
from .base import AgentAdapter, IntegrationContext, VERIFY_SECTION

HOOK_NAME = "agent-brain-memory"
LEGACY_HOOK_NAME = "agent-brain-session-start"


def _has_command(entries: Any, needle: str) -> bool:
    if not isinstance(entries, list):
        return False
    return any(isinstance(item, dict) and needle in str(item.get("command", "")) for item in entries)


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
        changed = False

        # Clean up legacy invalid nested `hooks.agent-brain-session-start` wrapper if present.
        legacy_hooks = data.get("hooks")
        if isinstance(legacy_hooks, dict) and LEGACY_HOOK_NAME in legacy_hooks:
            del legacy_hooks[LEGACY_HOOK_NAME]
            if not legacy_hooks:
                del data["hooks"]
            changed = True
        if LEGACY_HOOK_NAME in data:
            del data[LEGACY_HOOK_NAME]
            changed = True

        desired = {
            "enabled": True,
            "SessionStart": [
                {
                    "type": "command",
                    "command": f'"{ctx.env.cli_bin}" hook session-start --harness antigravity',
                    "timeout": 5,
                }
            ],
            "PreInvocation": [
                {
                    "type": "command",
                    "command": f'"{ctx.env.cli_bin}" hook prompt-submit --harness antigravity',
                    "timeout": 5,
                }
            ],
        }
        if data.get(HOOK_NAME) != desired:
            data[HOOK_NAME] = desired
            changed = True

        if changed:
            ctx.patcher.write_json(path, data)
            print(f"  [hook] configured {HOOK_NAME} (SessionStart + PreInvocation) in {path}")

    def uninstall(self, ctx: IntegrationContext, *, no_restore_omp: bool = False) -> None:
        self._remove_json_mcp(ctx, self._mcp_path(ctx.env))
        self._remove_hook(ctx)
        self._remove_md_rule(ctx, self._rule_path(ctx.env))

    def _remove_hook(self, ctx: IntegrationContext) -> None:
        path = self._hooks_path(ctx.env)
        if not path.is_file():
            return
        data = read_json_dict(path)
        changed = False
        for key in (HOOK_NAME, LEGACY_HOOK_NAME):
            if key in data:
                del data[key]
                changed = True
        legacy_hooks = data.get("hooks")
        if isinstance(legacy_hooks, dict) and LEGACY_HOOK_NAME in legacy_hooks:
            del legacy_hooks[LEGACY_HOOK_NAME]
            if not legacy_hooks:
                del data["hooks"]
            changed = True
        if not changed:
            return
        if not data:
            ctx.patcher.unlink(path)
            print(f"  [hook] removed empty {path}")
            return
        ctx.patcher.write_json(path, data, backup=False)
        print(f"  [hook] removed {HOOK_NAME} from {path}")

    def verify(self, env: RuntimeEnv, cfg: AppConfig) -> list[CheckResult]:
        if not self.is_detected(env):
            return []
        results = [self._verify_json_mcp(env, self._mcp_path(env))]
        if cfg.agents.hooks:
            hp = self._hooks_path(env)
            try:
                data = read_json_dict(hp) if hp.is_file() else {}
            except Exception as exc:
                results.append(CheckResult("fail", VERIFY_SECTION, f"Antigravity hooks.json invalid JSON: {exc}"))
                data = {}
            entry = data.get(HOOK_NAME)
            ss_ok = isinstance(entry, dict) and entry.get("enabled") is not False and _has_command(
                entry.get("SessionStart"), "hook session-start --harness antigravity"
            )
            pi_ok = isinstance(entry, dict) and _has_command(
                entry.get("PreInvocation"), "hook prompt-submit --harness antigravity"
            )
            if ss_ok and pi_ok:
                results.append(CheckResult("ok", VERIFY_SECTION, "Antigravity SessionStart + PreInvocation hooks registered"))
            else:
                results.append(CheckResult("fail", VERIFY_SECTION, f"Antigravity {HOOK_NAME} hook missing or malformed in {hp}"))
        results.extend(self._verify_md_rule(cfg, self._rule_path(env)))
        return results
