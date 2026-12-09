"""Cursor IDE integration adapter."""

from __future__ import annotations

from pathlib import Path
from typing import Any

from ..config import AppConfig
from ..core.env import CheckResult, RuntimeEnv, read_json_dict
from .base import AgentAdapter, IntegrationContext, VERIFY_SECTION


def _is_cursor_session_hook(item: Any) -> bool:
    if not isinstance(item, dict):
        return False
    cmd = str(item.get("command", ""))
    return "hook session-start" in cmd and "--harness cursor" in cmd


class CursorAdapter(AgentAdapter):
    name = "cursor"
    label = "Cursor"

    @staticmethod
    def _mcp_path(env: RuntimeEnv) -> Path:
        return env.home / ".cursor" / "mcp.json"

    @staticmethod
    def _hooks_path(env: RuntimeEnv) -> Path:
        return env.home / ".cursor" / "hooks.json"

    def is_detected(self, env: RuntimeEnv) -> bool:
        return (env.home / ".cursor").is_dir() or bool(env.which("cursor"))

    def skill_dir(self, env: RuntimeEnv) -> Path:
        return env.home / ".cursor" / "skills"

    def sync(self, ctx: IntegrationContext) -> dict[str, Any]:
        print(f"[{self.name}]")
        self._sync_json_mcp(ctx, self._mcp_path(ctx.env))
        if ctx.cfg.agents.hooks:
            self._configure_hook(ctx)
        return {}

    def _configure_hook(self, ctx: IntegrationContext) -> None:
        path = self._hooks_path(ctx.env)
        data = read_json_dict(path)
        changed = False
        if "version" not in data:
            data["version"] = 1
            changed = True
        hooks = data.setdefault("hooks", {})
        if not isinstance(hooks, dict):
            raise ValueError(f"hooks is not an object in {path}")
        existing = hooks.setdefault("sessionStart", [])
        if not isinstance(existing, list):
            raise ValueError(f"hooks.sessionStart is not a list in {path}")

        desired_entry = {
            "command": f'"{ctx.env.cli_bin}" hook session-start --harness cursor',
        }
        filtered = [item for item in existing if not _is_cursor_session_hook(item)]
        filtered.append(desired_entry)
        if filtered != existing:
            hooks["sessionStart"] = filtered
            changed = True

        if changed:
            ctx.patcher.write_json(path, data)
            print(f"  [hook] configured sessionStart in {path}")

    def uninstall(self, ctx: IntegrationContext, *, no_restore_omp: bool = False) -> None:
        self._remove_json_mcp(ctx, self._mcp_path(ctx.env))
        self._remove_hook(ctx)

    def _remove_hook(self, ctx: IntegrationContext) -> None:
        path = self._hooks_path(ctx.env)
        if not path.is_file():
            return
        data = read_json_dict(path)
        hooks = data.get("hooks")
        if not isinstance(hooks, dict):
            return
        existing = hooks.get("sessionStart")
        if not isinstance(existing, list):
            return
        filtered = [item for item in existing if not _is_cursor_session_hook(item)]
        if len(filtered) == len(existing):
            return
        if filtered:
            hooks["sessionStart"] = filtered
        else:
            del hooks["sessionStart"]
        if not hooks:
            del data["hooks"]
        if not data or list(data.keys()) == ["version"]:
            ctx.patcher.unlink(path)
            print(f"  [hook] removed empty {path}")
            return
        ctx.patcher.write_json(path, data, backup=False)
        print(f"  [hook] removed agent-brain sessionStart from {path}")

    def verify(self, env: RuntimeEnv, cfg: AppConfig) -> list[CheckResult]:
        if not self.is_detected(env):
            return []
        results = [self._verify_json_mcp(env, self._mcp_path(env))]
        if cfg.agents.hooks:
            hp = self._hooks_path(env)
            try:
                data = read_json_dict(hp) if hp.is_file() else {}
            except Exception as exc:
                results.append(CheckResult("fail", VERIFY_SECTION, f"Cursor hooks.json invalid JSON: {exc}"))
                data = {}
            ver_ok = data.get("version") == 1
            hooks = data.get("hooks") if isinstance(data.get("hooks"), dict) else {}
            ss = hooks.get("sessionStart") if isinstance(hooks, dict) else []
            ss_ok = isinstance(ss, list) and any(
                isinstance(item, dict) and f'"{env.cli_bin}" hook session-start --harness cursor' in str(item.get("command", ""))
                for item in ss
            )
            if ver_ok and ss_ok:
                results.append(CheckResult("ok", VERIFY_SECTION, f"Cursor sessionStart hook registered ({hp})"))
            else:
                results.append(CheckResult("fail", VERIFY_SECTION, f"Cursor sessionStart hook missing or malformed ({hp})"))
        return results
