"""Adapter registry and orchestration entrypoints for multi-agent integration."""

from __future__ import annotations

from pathlib import Path
from typing import Any

from ..config import AppConfig
from ..core.env import CheckResult, RuntimeEnv, VALID_AGENTS, read_json_dict, write_json_atomic
from ..core.patcher import FilePatcher
from .antigravity import AntigravityAdapter
from .base import AgentAdapter, IntegrationContext
from .claude import ClaudeAdapter
from .codex import CodexAdapter
from .cursor import CursorAdapter
from .omp import OmpAdapter
from .opencode import OpenCodeAdapter
from .skills import SkillManager


ADAPTER_REGISTRY: dict[str, AgentAdapter] = {
    "antigravity": AntigravityAdapter(),
    "claude": ClaudeAdapter(),
    "cursor": CursorAdapter(),
    "omp": OmpAdapter(),
    "codex": CodexAdapter(),
    "opencode": OpenCodeAdapter(),
}


def resolve_adapters(
    targets: str | list[str],
    env: RuntimeEnv,
    *,
    for_uninstall: bool = False,
) -> list[AgentAdapter]:
    if isinstance(targets, list):
        names = [a.strip().lower() for a in targets if a.strip() and a.strip().lower() in ADAPTER_REGISTRY]
        return [ADAPTER_REGISTRY[n] for n in names]
    if targets != "auto":
        names = [a.strip().lower() for a in targets.split(",") if a.strip() and a.strip().lower() in ADAPTER_REGISTRY]
        return [ADAPTER_REGISTRY[n] for n in names]
    if for_uninstall:
        return [ADAPTER_REGISTRY[n] for n in VALID_AGENTS]
    return [ADAPTER_REGISTRY[n] for n in VALID_AGENTS if ADAPTER_REGISTRY[n].is_detected(env)]


def _unique_skill_dirs(adapters: list[AgentAdapter], env: RuntimeEnv) -> list[Path]:
    seen: set[Path] = set()
    dirs: list[Path] = []
    for adapter in adapters:
        sdir = adapter.skill_dir(env)
        if sdir is not None and sdir not in seen:
            seen.add(sdir)
            dirs.append(sdir)
    return dirs


def sync_all(
    cfg: AppConfig,
    env: RuntimeEnv | None = None,
    *,
    agents_override: str | None = None,
    installed_embed_service: bool | None = None,
    repo_url: str | None = None,
    dry_run: bool = False,
) -> dict[str, Any]:
    runtime = env or RuntimeEnv.from_system()
    state_path = runtime.state_file
    existing_state = read_json_dict(state_path)
    data_dir = cfg.storage.resolved_data_dir(runtime)
    rule_fragment = (runtime.assets_dir / "rules" / "global_rule.md").read_text(encoding="utf-8")

    targets = agents_override if agents_override is not None else cfg.agents.targets
    adapters = resolve_adapters(targets, runtime, for_uninstall=False)
    agent_names = [a.name for a in adapters]
    print(f"==> Integrating agents: {', '.join(agent_names) if agent_names else '(none detected)'}")

    ctx = IntegrationContext(
        env=runtime,
        cfg=cfg,
        patcher=FilePatcher(runtime, dry_run=dry_run),
        rule_fragment=rule_fragment,
        existing_state=existing_state,
    )

    state_updates: dict[str, Any] = {}
    for adapter in adapters:
        updates = adapter.sync(ctx)
        if updates:
            state_updates.update(updates)

    target_dirs = _unique_skill_dirs(adapters, runtime)
    builtin_links, user_skill_links = SkillManager(runtime, dry_run=dry_run).sync(
        target_dirs,
        data_dir / "skills",
        existing_state,
    )

    installed_embed = bool(existing_state.get("installed_embed_service", False))
    if installed_embed_service is True:
        installed_embed = True

    saved_repo_url = (
        repo_url.strip()
        if repo_url and repo_url.strip()
        else str(existing_state.get("repo_url") or "")
    )

    omp_prev = state_updates.get("omp_prev", existing_state.get("omp_prev") or {})
    new_state: dict[str, Any] = {
        "data_dir": str(data_dir),
        "bm_bin": str(runtime.bm_bin),
        "cli_bin": str(runtime.cli_bin),
        "agents": (
            sorted(set(agent_names))
            if targets == "auto"
            else sorted(set(existing_state.get("agents", [])) | set(agent_names))
        ),
        "builtin_links": builtin_links,
        "user_skill_links": user_skill_links,
        "omp_prev": omp_prev,
        "installed_embed_service": installed_embed,
        "repo_url": saved_repo_url,
    }
    if not dry_run:
        write_json_atomic(state_path, new_state, mode=0o600)
    return new_state


def uninstall_all(
    cfg: AppConfig,
    env: RuntimeEnv | None = None,
    *,
    skill_policy: str | None = None,
    no_restore_omp: bool = False,
    dry_run: bool = False,
) -> dict[str, Any]:
    runtime = env or RuntimeEnv.from_system()
    state = read_json_dict(runtime.state_file)
    data_dir = runtime.expand_path(state["data_dir"]) if state.get("data_dir") else cfg.storage.resolved_data_dir(runtime)
    policy = skill_policy or cfg.skills.on_uninstall
    agent_names = sorted(set(state.get("agents") or []) | set(VALID_AGENTS))

    print(f"==> Uninstalling agent-brain integrations ({', '.join(agent_names)})")
    ctx = IntegrationContext(
        env=runtime,
        cfg=cfg,
        patcher=FilePatcher(runtime, dry_run=dry_run),
        rule_fragment="",
        existing_state=state,
    )
    for name in agent_names:
        adapter = ADAPTER_REGISTRY.get(name)
        if adapter is not None:
            adapter.uninstall(ctx, no_restore_omp=no_restore_omp)

    all_skill_dirs = _unique_skill_dirs([ADAPTER_REGISTRY[n] for n in VALID_AGENTS], runtime)
    SkillManager(runtime, dry_run=dry_run).uninstall(
        all_skill_dirs,
        data_dir / "skills",
        state,
        policy,
    )
    return state


def verify_all(cfg: AppConfig, env: RuntimeEnv | None = None) -> list[CheckResult]:
    runtime = env or RuntimeEnv.from_system()
    detected = [ADAPTER_REGISTRY[n] for n in VALID_AGENTS if ADAPTER_REGISTRY[n].is_detected(runtime)]
    results: list[CheckResult] = []
    for adapter in detected:
        results.extend(adapter.verify(runtime, cfg))

    data_dir = cfg.storage.resolved_data_dir(runtime)
    target_dirs = _unique_skill_dirs(detected, runtime)
    results.extend(SkillManager(runtime).verify(target_dirs, data_dir / "skills"))
    return results


__all__ = [
    "ADAPTER_REGISTRY",
    "AgentAdapter",
    "IntegrationContext",
    "SkillManager",
    "resolve_adapters",
    "sync_all",
    "uninstall_all",
    "verify_all",
]
