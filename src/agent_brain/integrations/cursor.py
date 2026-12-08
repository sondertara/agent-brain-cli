"""Cursor IDE integration adapter."""

from __future__ import annotations

from pathlib import Path
from typing import Any

from ..config import AppConfig
from ..core.env import CheckResult, RuntimeEnv
from .base import AgentAdapter, IntegrationContext


class CursorAdapter(AgentAdapter):
    name = "cursor"
    label = "Cursor"

    @staticmethod
    def _mcp_path(env: RuntimeEnv) -> Path:
        return env.home / ".cursor" / "mcp.json"

    def is_detected(self, env: RuntimeEnv) -> bool:
        return (env.home / ".cursor").is_dir() or bool(env.which("cursor"))

    def skill_dir(self, env: RuntimeEnv) -> Path:
        return env.home / ".cursor" / "skills"

    def sync(self, ctx: IntegrationContext) -> dict[str, Any]:
        print(f"[{self.name}]")
        self._sync_json_mcp(ctx, self._mcp_path(ctx.env))
        return {}

    def uninstall(self, ctx: IntegrationContext, *, no_restore_omp: bool = False) -> None:
        self._remove_json_mcp(ctx, self._mcp_path(ctx.env))

    def verify(self, env: RuntimeEnv, cfg: AppConfig) -> list[CheckResult]:
        if not self.is_detected(env):
            return []
        return [self._verify_json_mcp(env, self._mcp_path(env))]
