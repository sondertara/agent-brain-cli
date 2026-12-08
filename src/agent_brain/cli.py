"""Unified CLI entrypoint for `agent-brain`."""

from __future__ import annotations

import argparse
import json
import subprocess
import sys

from . import __version__, doctor, hook, integrations, project, uninstall, vault
from .backends.basic_memory import BasicMemoryClient
from .config import load_config, render_toml, save_config, set_config_values
from .core.env import RuntimeEnv


def _cmd_sync(args: argparse.Namespace, env: RuntimeEnv) -> int:
    cfg = load_config(env=env)
    if args.data_dir:
        cfg.storage.data_dir = args.data_dir
    if args.embed_url:
        cfg.embedding.api_base = args.embed_url
    if args.embed_model:
        cfg.embedding.model = args.embed_model
    if args.embed_dim:
        cfg.embedding.dimensions = args.embed_dim
    if args.agents:
        if args.agents.strip().lower() == "auto":
            cfg.agents.targets = "auto"
        else:
            cfg.agents.targets = [x.strip().lower() for x in args.agents.split(",") if x.strip()]

    data_dir = cfg.storage.resolved_data_dir(env)
    print(f"==> [1/4] Syncing data vault ({data_dir}) & builtin skills")
    vault.ensure_vault(data_dir, env, dry_run=args.dry_run)
    vault.sync_builtin_skills(env, dry_run=args.dry_run)

    print("==> [2/4] Writing config.toml & runtime env")
    save_config(cfg, env=env, dry_run=args.dry_run)
    vault.write_env_file(cfg, env, dry_run=args.dry_run)

    print("==> [3/4] Configuring Basic Memory & rebuilding index")
    BasicMemoryClient(env).sync_config_and_index(
        cfg,
        dry_run=args.dry_run,
        force_reindex=args.reindex,
        fallback_fastembed=args.fallback_fastembed,
    )

    print("==> [4/4] Integrating coding agents")
    embed_flag = None
    if args.installed_embed_service is not None:
        embed_flag = args.installed_embed_service == "true"
    integrations.sync_all(
        cfg,
        env=env,
        agents_override=args.agents,
        installed_embed_service=embed_flag,
        dry_run=args.dry_run,
    )
    print("\nSync complete. Run 'agent-brain doctor' to verify.")
    return 0


def _cmd_config(args: argparse.Namespace, env: RuntimeEnv) -> int:
    sub = args.config_cmd or "show"
    cfg_path = env.config_file

    if sub == "path":
        print(cfg_path)
        return 0

    cfg = load_config(cfg_path, env=env)
    if sub == "show":
        if not cfg_path.is_file():
            print(f"# {cfg_path} does not exist yet (showing defaults):\n")
        print(render_toml(cfg), end="")
        return 0

    if sub == "edit":
        if not cfg_path.is_file():
            save_config(cfg, cfg_path, env=env)
        editor = env.environ.get("EDITOR") or env.environ.get("VISUAL") or "vi"
        return subprocess.run([editor, str(cfg_path)]).returncode

    if sub == "set":
        cfg = set_config_values(cfg, args.assignments)
        save_config(cfg, cfg_path, env=env)
        print(f"Updated {cfg_path}. Run 'agent-brain sync' to apply changes.")
        return 0

    raise ValueError(f"Unknown config subcommand: {sub}")


def _cmd_project(args: argparse.Namespace, env: RuntimeEnv) -> int:
    cfg = load_config(env=env)
    if args.project_cmd == "init":
        project.init_project(cfg, args.dir, args.slug, env=env, dry_run=args.dry_run)
        return 0
    if args.project_cmd == "list":
        rows = project.list_projects(cfg, env=env)
        if args.json:
            print(json.dumps(rows, indent=2, ensure_ascii=False))
            return 0
        if not rows:
            print("No projects registered yet.")
            return 0
        for row in rows:
            status = "ready" if row["has_memory"] else "missing-index"
            bps = ", ".join(row["bound_paths"]) or "(unbound)"
            print(f"{row['slug']} [{status}] -> {bps}")
        return 0
    if args.project_cmd == "rm":
        project.remove_project(cfg, args.target, env=env, purge=args.purge, dry_run=args.dry_run)
        return 0
    raise ValueError(f"Unknown project subcommand: {args.project_cmd}")


def build_parser() -> argparse.ArgumentParser:
    parser = argparse.ArgumentParser(
        prog="agent-brain",
        description="Unified multi-agent memory & skill governance CLI.",
    )
    parser.add_argument("--version", action="version", version=f"%(prog)s {__version__}")
    sub = parser.add_subparsers(dest="command", required=True)

    # sync
    p_sync = sub.add_parser("sync", help="Idempotently converge vault, config, Basic Memory, and agent integrations")
    p_sync.add_argument("--data-dir", help="Override storage.data_dir in config.toml")
    p_sync.add_argument("--embed-url", help="Override embedding.api_base")
    p_sync.add_argument("--embed-model", help="Override embedding.model")
    p_sync.add_argument("--embed-dim", type=int, help="Override embedding.dimensions")
    p_sync.add_argument("--agents", help="Comma-separated agents or 'auto'")
    p_sync.add_argument("--fallback-fastembed", action="store_true", help="Fallback to fastembed if api_base is unreachable")
    p_sync.add_argument("--reindex", action="store_true", help="Force full Basic Memory reindex")
    p_sync.add_argument("--installed-embed-service", choices=["true", "false"], default=None, help=argparse.SUPPRESS)
    p_sync.add_argument("--dry-run", action="store_true", help="Print actions without modifying disk")

    # status
    p_status = sub.add_parser("status", help="Show current config, vault stats, integrated agents, and bound projects")
    p_status.add_argument("--json", action="store_true", help="Output JSON")

    # doctor (alias: verify)
    p_doc = sub.add_parser("doctor", aliases=["verify"], help="Run full end-to-end health, embedding, hook, and hygiene checks")
    p_doc.add_argument("--json", action="store_true", help="Output JSON")

    # config
    p_cfg = sub.add_parser("config", help="View or update ~/.config/agent-brain/config.toml")
    cfg_sub = p_cfg.add_subparsers(dest="config_cmd")
    cfg_sub.add_parser("show", help="Print active configuration (default)")
    cfg_sub.add_parser("path", help="Print config.toml path")
    cfg_sub.add_parser("edit", help="Open config.toml in $EDITOR")
    p_cfg_set = cfg_sub.add_parser("set", help="Atomically update one or more config keys (e.g. embedding.model=...)")
    p_cfg_set.add_argument("assignments", nargs="+", metavar="KEY=VAL")

    # project
    p_proj = sub.add_parser("project", help="Manage project memory directories and local path bindings")
    proj_sub = p_proj.add_subparsers(dest="project_cmd", required=True)
    p_proj_init = proj_sub.add_parser("init", help="Bind a Git or non-Git directory and scaffold its project memory")
    p_proj_init.add_argument("dir", nargs="?", default=None, help="Directory path (defaults to current working directory)")
    p_proj_init.add_argument("--slug", default=None, help="Explicit project slug override")
    p_proj_init.add_argument("--dry-run", action="store_true")

    p_proj_list = proj_sub.add_parser("list", help="List registered project memories and bound paths")
    p_proj_list.add_argument("--json", action="store_true")

    p_proj_rm = proj_sub.add_parser("rm", help="Unbind a project path or slug (use --purge to delete memory files)")
    p_proj_rm.add_argument("target", help="Project slug or directory path")
    p_proj_rm.add_argument("--purge", action="store_true", help="Also delete memory/projects/<slug>/ and global pointer")
    p_proj_rm.add_argument("--dry-run", action="store_true")

    # uninstall
    p_un = sub.add_parser("uninstall", help="Surgically remove agent integrations and runtime")
    p_un.add_argument("--purge-data", action="store_true", help="Also delete ~/.basic-memory and data_dir")
    p_un.add_argument("--remove-embed", action="store_true", help="Stop/delete local llama-embed.service and model")
    p_un.add_argument("--unlink-skills", action="store_true", help="Unlink custom user skills instead of materializing")
    p_un.add_argument("--no-service", action="store_true", help="Do not invoke systemctl --user")
    p_un.add_argument("--no-restore-omp", action="store_true", help="Do not restore previous omp settings")
    p_un.add_argument("--dry-run", action="store_true")

    # hook (internal plumbing)
    p_hook = sub.add_parser("hook", help="Internal agent lifecycle hooks")
    hook_sub = p_hook.add_subparsers(dest="hook_cmd", required=True)
    p_hs = hook_sub.add_parser("session-start", help="Emit L0 context brief for SessionStart")
    p_hs.add_argument("--harness", choices=["antigravity", "claude", "plain"], default="plain")

    return parser


def main(argv: list[str] | None = None) -> int:
    parser = build_parser()
    args = parser.parse_args(argv)
    env = RuntimeEnv.from_system()

    try:
        if args.command == "sync":
            return _cmd_sync(args, env)
        if args.command == "status":
            return doctor.run_status(env=env, as_json=args.json)
        if args.command in ("doctor", "verify"):
            return doctor.run_doctor(env=env, as_json=args.json)
        if args.command == "config":
            return _cmd_config(args, env)
        if args.command == "project":
            return _cmd_project(args, env)
        if args.command == "uninstall":
            return uninstall.run_uninstall(
                env=env,
                purge_data=args.purge_data,
                remove_embed=args.remove_embed,
                unlink_skills=args.unlink_skills,
                no_service=args.no_service,
                no_restore_omp=args.no_restore_omp,
                dry_run=args.dry_run,
            )
        if args.command == "hook" and args.hook_cmd == "session-start":
            return hook.run_session_start(args.harness, env=env)
    except Exception as exc:
        print(f"Error: {exc}", file=sys.stderr)
        return 1
    return 0


if __name__ == "__main__":
    raise SystemExit(main())
