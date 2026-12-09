"""Unified CLI entrypoint for `agent-brain`."""

from __future__ import annotations

import argparse
import json
import subprocess
import sys
from pathlib import Path

from . import __version__, doctor, hook, project, recall, reconcile, uninstall, update
from .config import load_config, render_toml, save_config, set_config_values
from .core.env import RuntimeEnv


def _cmd_doctor(args: argparse.Namespace, env: RuntimeEnv) -> int:
    if args.fix:
        embed_flag = None
        if args.installed_embed_service is not None:
            embed_flag = args.installed_embed_service == "true"
        reconcile.reconcile(
            env,
            data_dir=args.data_dir,
            embed_url=args.embed_url,
            embed_model=args.embed_model,
            embed_dim=args.embed_dim,
            agents=args.agents,
            repo_url=args.repo_url,
            installed_embed_service=embed_flag,
            force_reindex=args.reindex,
            fallback_fastembed=args.fallback_fastembed,
            dry_run=args.dry_run,
        )
        if args.no_check or args.dry_run:
            return 0
    return doctor.run_doctor(env=env, as_json=args.json)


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
        before = cfg_path.read_text(encoding="utf-8")
        editor = env.environ.get("EDITOR") or env.environ.get("VISUAL") or "vi"
        rc = subprocess.run([editor, str(cfg_path)]).returncode
        if rc != 0:
            return rc
        after = cfg_path.read_text(encoding="utf-8") if cfg_path.is_file() else ""
        if after != before:
            load_config(cfg_path, env=env)
            if not args.no_apply:
                print(f"Updated {cfg_path}. Applying changes...")
                reconcile.reconcile(env)
        return 0

    if sub == "set":
        cfg = set_config_values(cfg, args.assignments)
        save_config(cfg, cfg_path, env=env)
        if args.no_apply:
            print(f"Updated {cfg_path}.")
            return 0
        print(f"Updated {cfg_path}. Applying changes...")
        reconcile.reconcile(env)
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
            status = "ready" if row["has_memory"] else "empty"
            bps = ", ".join(row["bound_paths"]) or "(unbound)"
            print(f"{row['slug']} [{status}] -> {bps}")
        return 0
    if args.project_cmd == "rm":
        project.remove_project(cfg, args.target, env=env, purge=args.purge, dry_run=args.dry_run)
        return 0
    raise ValueError(f"Unknown project subcommand: {args.project_cmd}")


def _cmd_recall(args: argparse.Namespace, env: RuntimeEnv) -> int:
    cfg = load_config(env=env)
    data_dir = cfg.storage.resolved_data_dir(env)
    cwd = env.expand_path(args.cwd) if args.cwd else env.home.joinpath(".").resolve()
    if not args.cwd:
        cwd = Path.cwd()
    res = recall.recall_observations(
        args.query,
        cwd=cwd,
        workspace_paths=[str(cwd)],
        limit=args.limit,
        allow_sync=not args.no_sync,
        env=env,
        cfg=cfg,
    )
    if args.json:
        out = {
            "elapsed_ms": round(res.elapsed_ms, 2),
            "used_vector": res.used_vector,
            "current_project": res.current_project,
            "sync_triggered": res.sync_triggered,
            "skipped_reason": res.skipped_reason,
            "candidates_considered": res.candidates_considered,
            "hits": [h.to_dict() for h in res.hits],
            "filtered_out": res.filtered_out if args.explain else [],
        }
        print(json.dumps(out, indent=2, ensure_ascii=False))
        return 0

    mode = "hybrid vector+lexical" if res.used_vector else "lexical fallback"
    print(f"[recall] project={res.current_project or '-'} | mode={mode} | {res.elapsed_ms:.1f}ms | hits={len(res.hits)}")
    if res.skipped_reason:
        print(f"Skipped: {res.skipped_reason}")
        return 0
    if res.hits:
        print()
        print(recall.format_recall_block(res, data_dir))
    else:
        print("No observations passed the scoped confidence threshold.")
    if args.explain:
        print("\n--- Score Breakdown ---")
        for h in res.hits:
            print(f"  PASS score={h.score:.3f} cos={h.cosine:.3f} lex={h.lex_score:.2f} [{h.reason}] {h.file_path} :: {h.content[:90]}")
        for f in res.filtered_out:
            print(f"  DROP cos={f['cosine']} lex={f['lex_score']} rare={f['rare_terms']} {f['file_path']} :: {f['preview']}")
    return 0


def build_parser() -> argparse.ArgumentParser:
    parser = argparse.ArgumentParser(
        prog="agent-brain",
        description="Unified multi-agent memory & skill governance CLI.",
    )
    parser.add_argument("--version", action="version", version=f"%(prog)s {__version__}")
    sub = parser.add_subparsers(dest="command", required=True)

    # status
    p_status = sub.add_parser("status", help="Show current config, vault stats, integrated agents, and bound projects")
    p_status.add_argument("--json", action="store_true", help="Output JSON")

    # doctor (alias: verify)
    p_doc = sub.add_parser("doctor", aliases=["verify"], help="Verify health, or converge/repair configuration and links with --fix")
    p_doc.add_argument("--fix", action="store_true", help="Converge vault, config, Basic Memory index, and agent integrations")
    p_doc.add_argument("--reindex", action="store_true", help="(with --fix) Force full Basic Memory reindex")
    p_doc.add_argument("--json", action="store_true", help="Output JSON")
    p_doc.add_argument("--dry-run", action="store_true", help="(with --fix) Print actions without modifying disk")
    p_doc.add_argument("--no-check", action="store_true", help=argparse.SUPPRESS)
    p_doc.add_argument("--data-dir", help=argparse.SUPPRESS)
    p_doc.add_argument("--embed-url", help=argparse.SUPPRESS)
    p_doc.add_argument("--embed-model", help=argparse.SUPPRESS)
    p_doc.add_argument("--embed-dim", type=int, help=argparse.SUPPRESS)
    p_doc.add_argument("--agents", help=argparse.SUPPRESS)
    p_doc.add_argument("--fallback-fastembed", action="store_true", help=argparse.SUPPRESS)
    p_doc.add_argument("--installed-embed-service", choices=["true", "false"], default=None, help=argparse.SUPPRESS)
    p_doc.add_argument("--repo-url", help=argparse.SUPPRESS)

    # config
    p_cfg = sub.add_parser("config", help="View or update ~/.config/agent-brain/config.toml")
    cfg_sub = p_cfg.add_subparsers(dest="config_cmd")
    cfg_sub.add_parser("show", help="Print active configuration (default)")
    cfg_sub.add_parser("path", help="Print config.toml path")
    p_cfg_edit = cfg_sub.add_parser("edit", help="Open config.toml in $EDITOR and apply changes")
    p_cfg_edit.add_argument("--no-apply", action="store_true", help="Save edits without running reconciliation")
    p_cfg_set = cfg_sub.add_parser("set", help="Atomically update config keys and apply changes")
    p_cfg_set.add_argument("assignments", nargs="+", metavar="KEY=VAL")
    p_cfg_set.add_argument("--no-apply", action="store_true", help="Save changes without running reconciliation")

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
    p_proj_rm.add_argument("--purge", action="store_true", help="Also delete memory/projects/<slug>/")
    p_proj_rm.add_argument("--dry-run", action="store_true")

    # recall
    p_rec = sub.add_parser("recall", help="Test or invoke scoped observation-level hybrid recall")
    p_rec.add_argument("query", help="Natural language task, error, or keywords to recall against")
    p_rec.add_argument("--cwd", help="Workspace directory path for scoped project/domain matching")
    p_rec.add_argument("--limit", type=int, default=5, help="Max recalled observations (default: 5)")
    p_rec.add_argument("--json", action="store_true", help="Output structured JSON")
    p_rec.add_argument("--explain", action="store_true", help="Print score breakdown and filtered candidates")
    p_rec.add_argument("--no-sync", action="store_true", help="Skip background mtime reindex check")

    # update (alias: upgrade)
    p_upd = sub.add_parser("update", aliases=["upgrade"], help="In-place upgrade via online Git repository or offline bundle")
    p_upd.add_argument("--bundle", help="Path to offline bundle .tar.gz or extracted directory")
    p_upd.add_argument("--repo-url", help="Override Git repository or local checkout path")
    p_upd.add_argument("--ref", help="Git branch, tag, or commit to update to")
    p_upd.add_argument("--upgrade-embed", action="store_true", help="(with --bundle) Force upgrading managed llama-server/model")
    p_upd.add_argument("--no-service", action="store_true", help="(with --bundle) Skip systemctl --user operations")
    p_upd.add_argument("--dry-run", action="store_true")

    # uninstall
    p_un = sub.add_parser("uninstall", help="Surgically remove agent integrations and runtime")
    p_un.add_argument("--purge-data", action="store_true", help="Also delete ~/.basic-memory and data_dir")
    p_un.add_argument("--remove-embed", action="store_true", help="Stop/delete local llama-embed.service and model")
    p_un.add_argument("--unlink-skills", action="store_true", help="Unlink custom user skills instead of materializing")
    p_un.add_argument("--no-service", action="store_true", help="Do not invoke systemctl --user")
    p_un.add_argument("--no-restore-omp", action="store_true", help="Do not restore previous omp settings")
    p_un.add_argument("--dry-run", action="store_true")

    # hook (hidden internal plumbing; `help` omitted intentionally)
    p_hook = sub.add_parser("hook")
    hook_sub = p_hook.add_subparsers(dest="hook_cmd", required=True)
    p_hs = hook_sub.add_parser("session-start")
    p_hs.add_argument("--harness", choices=["antigravity", "claude", "cursor", "plain"], default="plain")
    p_hp = hook_sub.add_parser("prompt-submit")
    p_hp.add_argument("--harness", choices=["antigravity", "claude", "plain"], default="plain")

    return parser


def main(argv: list[str] | None = None) -> int:
    parser = build_parser()
    args = parser.parse_args(argv)
    env = RuntimeEnv.from_system()

    try:
        if args.command == "status":
            return doctor.run_status(env=env, as_json=args.json)
        if args.command in ("doctor", "verify"):
            return _cmd_doctor(args, env)
        if args.command == "config":
            return _cmd_config(args, env)
        if args.command == "project":
            return _cmd_project(args, env)
        if args.command == "recall":
            return _cmd_recall(args, env)
        if args.command in ("update", "upgrade"):
            return update.run_update(
                env,
                bundle=args.bundle,
                repo_url=args.repo_url,
                ref=args.ref,
                upgrade_embed=args.upgrade_embed,
                no_service=args.no_service,
                dry_run=args.dry_run,
            )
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
        if args.command == "hook" and args.hook_cmd == "prompt-submit":
            return hook.run_prompt_submit(args.harness, env=env)
    except Exception as exc:
        print(f"Error: {exc}", file=sys.stderr)
        return 1
    return 0


if __name__ == "__main__":
    raise SystemExit(main())
