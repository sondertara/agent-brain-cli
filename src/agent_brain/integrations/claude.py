"""Claude Code integration adapter."""

from __future__ import annotations

import json
from pathlib import Path
from typing import Any

from ..config import AppConfig
from ..core.env import CheckResult, RuntimeEnv, read_json_dict
from .base import AgentAdapter, IntegrationContext, VERIFY_SECTION


def _iter_claude_commands(item: Any) -> list[str]:
    if not isinstance(item, dict):
        return []
    hooks = item.get("hooks")
    if not isinstance(hooks, list):
        return []
    return [str(h.get("command", "")) for h in hooks if isinstance(h, dict)]


def _is_managed_claude_session_hook(item: Any) -> bool:
    return any(
        ("hook session-start" in cmd or "hooks/session-start.py" in cmd) and "--harness claude" in cmd
        for cmd in _iter_claude_commands(item)
    )


def _is_current_claude_session_hook(item: Any, cli_bin: Path) -> bool:
    expected = f'"{cli_bin}" hook session-start --harness claude'
    return any(expected in cmd and "hooks/session-start.py" not in cmd for cmd in _iter_claude_commands(item))


def _is_managed_claude_prompt_hook(item: Any) -> bool:
    return any(
        "hook prompt-submit" in cmd and "--harness claude" in cmd
        for cmd in _iter_claude_commands(item)
    )


def _is_current_claude_prompt_hook(item: Any, cli_bin: Path) -> bool:
    expected = f'"{cli_bin}" hook prompt-submit --harness claude'
    return any(expected in cmd for cmd in _iter_claude_commands(item))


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
        changed = False

        for event, subcmd, matcher_fn in (
            ("SessionStart", "session-start", _is_managed_claude_session_hook),
            ("UserPromptSubmit", "prompt-submit", _is_managed_claude_prompt_hook),
        ):
            existing = hooks.setdefault(event, [])
            if not isinstance(existing, list):
                raise ValueError(f"hooks.{event} is not a list in {path}")
            desired_entry = {
                "matcher": "",
                "hooks": [
                    {
                        "type": "command",
                        "command": f'"{ctx.env.cli_bin}" hook {subcmd} --harness claude',
                        "timeout": 5,
                    }
                ],
            }
            filtered = [item for item in existing if not matcher_fn(item)]
            filtered.append(desired_entry)
            if filtered != existing:
                hooks[event] = filtered
                changed = True

        if changed:
            ctx.patcher.write_json(path, data)
            print(f"  [hook] configured SessionStart + UserPromptSubmit in {path}")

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
        changed = False
        for event, matcher_fn in (
            ("SessionStart", _is_managed_claude_session_hook),
            ("UserPromptSubmit", _is_managed_claude_prompt_hook),
        ):
            existing = hooks.get(event)
            if not isinstance(existing, list):
                continue
            filtered = [item for item in existing if not matcher_fn(item)]
            if len(filtered) != len(existing):
                changed = True
                if filtered:
                    hooks[event] = filtered
                else:
                    del hooks[event]
        if not changed:
            return
        if not hooks:
            del data["hooks"]
        ctx.patcher.write_json(path, data, backup=False)
        print(f"  [hook] removed agent-brain hooks from {path}")

    def verify(self, env: RuntimeEnv, cfg: AppConfig) -> list[CheckResult]:
        if not self.is_detected(env):
            return []
        results = [self._verify_json_mcp(env, self._mcp_path(env))]
        if cfg.agents.hooks:
            sp = self._settings_path(env)
            try:
                data = read_json_dict(sp) if sp.is_file() else {}
            except Exception as exc:
                results.append(CheckResult("fail", VERIFY_SECTION, f"Claude Code settings.json invalid JSON: {exc}"))
                data = {}
            hooks = data.get("hooks") or {}
            ss = hooks.get("SessionStart") or []
            ups = hooks.get("UserPromptSubmit") or []
            ss_ok = isinstance(ss, list) and any(_is_current_claude_session_hook(item, env.cli_bin) for item in ss)
            ups_ok = isinstance(ups, list) and any(_is_current_claude_prompt_hook(item, env.cli_bin) for item in ups)
            if ss_ok and ups_ok:
                results.append(CheckResult("ok", VERIFY_SECTION, "Claude Code SessionStart + UserPromptSubmit hooks registered"))
            else:
                results.append(CheckResult("fail", VERIFY_SECTION, f"Claude Code hooks missing or incomplete ({sp})"))
        results.extend(self._verify_md_rule(cfg, self._rule_path(env)))
        return results
