"""Base contract and shared Template Method helpers for host agent adapters."""

from __future__ import annotations

from abc import ABC, abstractmethod
from dataclasses import dataclass
from pathlib import Path
from typing import Any, Mapping

from ..config import AppConfig
from ..core.env import CheckResult, RuntimeEnv, read_json_dict
from ..core.patcher import FilePatcher, MD_BEGIN, MD_END


VERIFY_SECTION = "Multi-Agent MCP, Hooks, Rules & Skills"


@dataclass(frozen=True)
class IntegrationContext:
    """Shared context passed to every AgentAdapter during sync and uninstall."""

    env: RuntimeEnv
    cfg: AppConfig
    patcher: FilePatcher
    rule_fragment: str
    existing_state: Mapping[str, Any]


class AgentAdapter(ABC):
    """Abstract adapter encapsulating detection, sync, uninstall, and verification for one host agent."""

    name: str
    label: str

    @abstractmethod
    def is_detected(self, env: RuntimeEnv) -> bool:
        """Return True if this host agent appears installed or configured."""

    def skill_dir(self, env: RuntimeEnv) -> Path | None:
        """Return the global skills directory read by this agent, if any."""
        return None

    @abstractmethod
    def sync(self, ctx: IntegrationContext) -> dict[str, Any]:
        """Apply idempotent MCP, hook, rule, and setting integration; return optional state updates."""

    @abstractmethod
    def uninstall(self, ctx: IntegrationContext, *, no_restore_omp: bool = False) -> None:
        """Surgically remove agent-brain integration without harming user-owned entries."""

    @abstractmethod
    def verify(self, env: RuntimeEnv, cfg: AppConfig) -> list[CheckResult]:
        """Verify live integration status when this agent is detected."""

    @staticmethod
    def bm_mcp_entry(env: RuntimeEnv, *, include_type: bool = False) -> dict[str, Any]:
        entry: dict[str, Any] = {
            "command": str(env.bm_bin),
            "args": ["mcp"],
            "env": {"BASIC_MEMORY_NO_PROMOS": "1"},
        }
        if include_type:
            return {"type": "stdio", **entry}
        return entry

    def _sync_json_mcp(
        self,
        ctx: IntegrationContext,
        path: Path,
        *,
        include_type: bool = False,
    ) -> None:
        entry = self.bm_mcp_entry(ctx.env, include_type=include_type)
        if ctx.patcher.upsert_mcp_server(path, "basic-memory", entry):
            print(f"  [mcp] registered basic-memory in {path}")
        else:
            print(f"  [mcp] already configured in {path}")

    def _remove_json_mcp(self, ctx: IntegrationContext, path: Path) -> None:
        if ctx.patcher.remove_mcp_server(path, "basic-memory"):
            print(f"  [mcp] removed basic-memory from {path}")

    def _verify_json_mcp(self, env: RuntimeEnv, path: Path) -> CheckResult:
        if not path.is_file():
            return CheckResult("fail", VERIFY_SECTION, f"{self.label} MCP config missing ({path})")
        data = read_json_dict(path)
        bm = (data.get("mcpServers") or {}).get("basic-memory") or {}
        if bm.get("command") == str(env.bm_bin) and "toolTimeout" not in bm:
            return CheckResult("ok", VERIFY_SECTION, f"{self.label} MCP registered ({path})")
        return CheckResult("fail", VERIFY_SECTION, f"{self.label} MCP invalid in {path}: {bm}")

    def _sync_md_rule(self, ctx: IntegrationContext, path: Path) -> None:
        if ctx.cfg.agents.rules and ctx.patcher.upsert_marked_block(
            path,
            MD_BEGIN,
            MD_END,
            ctx.rule_fragment,
        ):
            print(f"  [rule] updated {path}")

    def _remove_md_rule(self, ctx: IntegrationContext, path: Path) -> None:
        existed = path.is_file()
        if ctx.patcher.remove_marked_block(path, MD_BEGIN, MD_END, remove_if_empty=True):
            if existed and not path.exists():
                print(f"  [rule] removed empty {path}")
            else:
                print(f"  [rule] removed agent-brain block from {path}")

    def _verify_md_rule(self, cfg: AppConfig, path: Path) -> list[CheckResult]:
        if not cfg.agents.rules:
            return []
        if path.is_file() and MD_BEGIN in path.read_text(encoding="utf-8"):
            return [CheckResult("ok", VERIFY_SECTION, f"{self.label} global rule block present")]
        return [CheckResult("fail", VERIFY_SECTION, f"{self.label} global rule block missing ({path})")]
