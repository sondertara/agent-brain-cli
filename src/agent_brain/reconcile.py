"""Idempotent state reconciliation pipeline (invoked by `doctor --fix`, `config`, `update`, and installers)."""

from __future__ import annotations

from typing import Any

from . import integrations, vault
from .backends.basic_memory import BasicMemoryClient
from .config import load_config, save_config
from .core.env import RuntimeEnv


def reconcile(
    env: RuntimeEnv,
    *,
    data_dir: str | None = None,
    embed_url: str | None = None,
    embed_model: str | None = None,
    embed_dim: int | None = None,
    agents: str | None = None,
    repo_url: str | None = None,
    installed_embed_service: bool | None = None,
    force_reindex: bool = False,
    fallback_fastembed: bool = False,
    dry_run: bool = False,
) -> dict[str, Any]:
    cfg = load_config(env=env)
    if data_dir:
        cfg.storage.data_dir = data_dir
    if embed_url:
        cfg.embedding.api_base = embed_url
    if embed_model:
        cfg.embedding.model = embed_model
    if embed_dim:
        cfg.embedding.dimensions = embed_dim
    if agents:
        if agents.strip().lower() == "auto":
            cfg.agents.targets = "auto"
        else:
            cfg.agents.targets = [x.strip().lower() for x in agents.split(",") if x.strip()]

    resolved_data = cfg.storage.resolved_data_dir(env)
    print(f"==> [1/4] Converging data vault ({resolved_data}) & builtin skills")
    vault.ensure_vault(resolved_data, env, dry_run=dry_run)
    vault.sync_builtin_skills(env, dry_run=dry_run)

    print("==> [2/4] Writing config.toml & runtime env")
    save_config(cfg, env=env, dry_run=dry_run)
    vault.write_env_file(cfg, env, dry_run=dry_run)

    print("==> [3/4] Configuring Basic Memory & rebuilding index")
    BasicMemoryClient(env).sync_config_and_index(
        cfg,
        dry_run=dry_run,
        force_reindex=force_reindex,
        fallback_fastembed=fallback_fastembed,
    )

    print("==> [4/4] Integrating coding agents")
    return integrations.sync_all(
        cfg,
        env=env,
        agents_override=agents,
        installed_embed_service=installed_embed_service,
        repo_url=repo_url,
        dry_run=dry_run,
    )
