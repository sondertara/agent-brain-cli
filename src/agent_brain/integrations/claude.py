"""Claude Code integration adapter."""

from __future__ import annotations

import json
from pathlib import Path
from typing import Any

from ..config import AppConfig
from ..core.env import CheckResult, RuntimeEnv, read_json_dict
from .base import AgentAdapter, IntegrationContext, VERIFY_SECTION


def _is_claude_session_hook(item: Any) -> bool:
    s = json.dumps(item)
    return ("hook session-start" in s or "hooks/session-start.py" in s) and "--harness claude" in s


class ClaudeAdapter(AgentAdapter):
    name = "claude"
    label = "Claude Code"

    @staticmethod
    def _mcp_path(env: RuntimeEnv) -> Path:
        return env.home / ".claude.json"

    @staticmethod
    def _settings_path(env: RuntimeEnv) -> Path:
        return env.home / ".claude" / "settings.json"

    @staticmethod
    def _rule_path(env: RuntimeEnv) -> Path:
        return env.home / ".claude" / "CLAUDE.md"

    def is_detected(self, env: RuntimeEnv) -> bool:
        return (env.home / ".claude").is_dir() or (env.home / ".claude.json").is_file() or bool(env.which("claude"))

    def skill_dir(self, env: RuntimeEnv) -> Path:
        return env.home / ".claude" / "skills"

    def sync(self, ctx: IntegrationContext) -> dict[str, Any]:
        print(f"[{self.name}]")
        self._sync_json_mcp(ctx, self._mcp_path(ctx.env))
        if ctx.cfg.agents.hooks:
            self._configure_hook(ctx)
        self._sync_md_rule(ctx, self._rule_path(ctx.env))
        return {}

    def _configure_hook(self, ctx: IntegrationContext) -> None:
        path = self._settings_path(ctx.env)
        data = read_json_dict(path)
        hooks = data.setdefault("hooks", {})
        if not isinstance(hooks, dict):
            raise ValueError(f"hooks is not an object in {path}")
        session_start = hooks.setdefault("SessionStart", [])
        if not isinstance(session_start, list):
            raise ValueError(f"hooks.SessionStart is not a list in {path}")

        desired_entry = {
            "hooks": [
                {
                    "type": "command",
                    "command": f'"{ctx.env.cli_bin}" hook session-start --harness claude',
                    "timeout": 5,
                }
            ]
        }
        filtered = [item for item in session_start if not _is_claude_session_hook(item)]
        filtered.append(desired_entry)
        if filtered != session_start:
            hooks["SessionStart"] = filtered
            ctx.patcher.write_json(path, data)
            print(f"  [hook] configured SessionStart in {path}")

    def uninstall(self, ctx: IntegrationContext, *, no_restore_omp: bool = False) -> None:
        self._remove_json_mcp(ctx, self._mcp_path(ctx.env))
        self._remove_hook(ctx)
        self._remove_md_rule(ctx, self._rule_path(ctx.env))

    def _remove_hook(self, ctx: IntegrationContext) -> None:
        path = self._settings_path(ctx.env)
        if not path.is_file():
            return
        data = read_json_dict(path)
        hooks = data.get("hooks")
        if not isinstance(hooks, dict):
            return
        session_start = hooks.get("SessionStart")
        if not isinstance(session_start, list):
            return
        filtered = [item for item in session_start if not _is_claude_session_hook(item)]
        if len(filtered) == len(session_start):
            return
        if filtered:
            hooks["SessionStart"] = filtered
        else:
            del hooks["SessionStart"]
        if not hooks:
            del data["hooks"]
        ctx.patcher.write_json(path, data, backup=False)
        print(f"  [hook] removed SessionStart entry from {path}")

    def verify(self, env: RuntimeEnv, cfg: AppConfig) -> list[CheckResult]:
        if not self.is_detected(env):
            return []
        results = [self._verify_json_mcp(env, self._mcp_path(env))]
        if cfg.agents.hooks:
            sp = self._settings_path(env)
            data = read_json_dict(sp) if sp.is_file() else {}
            ss = (data.get("hooks") or {}).get("SessionStart") or []
            if isinstance(ss, list) and any(_is_claude_session_hook(item) for item in ss):
                results.append(CheckResult("ok", VERIFY_SECTION, "Claude Code SessionStart hook registered"))
            else:
                results.append(CheckResult("fail", VERIFY_SECTION, f"Claude Code SessionStart hook missing ({sp})"))
        results.extend(self._verify_md_rule(cfg, self._rule_path(env)))
        return results
