"""Surgical uninstaller preserving user memory vault and custom skills by default."""

from __future__ import annotations

import os
import pwd
import shutil
import subprocess
from pathlib import Path

from . import integrations
from .config import load_config
from .core.env import RuntimeEnv
from .core.patcher import FilePatcher, SH_BEGIN, SH_END


def _clean_shell_rc(env: RuntimeEnv, *, dry_run: bool) -> None:
    patcher = FilePatcher(env, dry_run=dry_run)
    for rc in (env.home / ".bashrc", env.home / ".profile", env.home / ".zshrc"):
        if rc.is_file() and patcher.remove_marked_block(rc, SH_BEGIN, SH_END, remove_if_empty=False):
            if dry_run:
                print(f"[dry-run] clean {rc}")
            else:
                print(f"  [rc] cleaned {rc}")


def _real_user_home(env: RuntimeEnv) -> Path:
    try:
        return Path(pwd.getpwuid(os.getuid()).pw_dir).resolve()
    except Exception:
        return env.home.resolve()


def run_uninstall(
    *,
    env: RuntimeEnv | None = None,
    purge_data: bool = False,
    remove_embed: bool = False,
    unlink_skills: bool = False,
    no_service: bool = False,
    no_restore_omp: bool = False,
    dry_run: bool = False,
) -> int:
    runtime = env or RuntimeEnv.from_system()
    cfg = load_config(env=runtime)
    policy = "unlink" if unlink_skills else cfg.skills.on_uninstall

    state = integrations.uninstall_all(
        cfg,
        env=runtime,
        skill_policy=policy,
        no_restore_omp=no_restore_omp,
        dry_run=dry_run,
    )
    data_dir = runtime.expand_path(state["data_dir"]) if state.get("data_dir") else cfg.storage.resolved_data_dir(runtime)

    print("==> Removing shell rc hooks")
    _clean_shell_rc(runtime, dry_run=dry_run)

    print("==> Removing CLI symlinks")
    for link in (runtime.cli_bin, runtime.bm_bin, runtime.bm_alias_bin):
        if link.is_symlink() or link.exists():
            if dry_run:
                print(f"[dry-run] rm -f {link}")
            else:
                link.unlink()

    if remove_embed:
        print("==> Removing local llama.cpp embedding service & model")
        same_home = runtime.home.resolve() == _real_user_home(runtime)
        systemctl = runtime.which("systemctl")
        if not no_service and same_home and systemctl and not dry_run:
            subprocess.run([systemctl, "--user", "disable", "--now", "llama-embed.service"], stdout=subprocess.DEVNULL, stderr=subprocess.DEVNULL, check=False)
        svc = runtime.config_home / "systemd" / "user" / "llama-embed.service"
        if svc.exists() and not dry_run:
            svc.unlink()
        if not no_service and same_home and systemctl and not dry_run:
            subprocess.run([systemctl, "--user", "daemon-reload"], stdout=subprocess.DEVNULL, stderr=subprocess.DEVNULL, check=False)
        for p in (runtime.data_home / "llama.cpp", runtime.data_home / "models" / "qwen3-embed"):
            if p.exists() and not dry_run:
                shutil.rmtree(p)

    print("==> Cleaning XDG config, state & runtime directories")
    for d in (runtime.config_dir, runtime.state_dir, runtime.home / ".local" / "opt" / "agent-brain"):
        if d.exists():
            if dry_run:
                print(f"[dry-run] rm -rf {d}")
            else:
                shutil.rmtree(d)

    if purge_data:
        for d in (runtime.home / ".basic-memory", data_dir):
            if d.exists():
                if dry_run:
                    print(f"[dry-run] rm -rf {d}")
                else:
                    shutil.rmtree(d)
        print(f"    Purged ~/.basic-memory and {data_dir}")
    else:
        print(f"    Preserved data vault {data_dir} (and ~/.basic-memory). Pass --purge-data to remove them.")

    app_dir = runtime.app_data_dir
    if app_dir.exists():
        if dry_run:
            print(f"[dry-run] rm -rf {app_dir}")
        else:
            shutil.rmtree(app_dir)

    print("Uninstall complete.")
    return 0
