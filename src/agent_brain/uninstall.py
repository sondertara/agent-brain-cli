"""Surgical uninstaller preserving user memory vault and custom skills by default."""

from __future__ import annotations

import os
import pwd
import re
import shutil
import subprocess
from pathlib import Path

from . import agents, paths
from .config import load_config


def _clean_shell_rc(dry_run: bool) -> None:
    home = paths.home_dir()
    pattern = re.compile(r"\n?# >>> agent-brain >>>.*?# <<< agent-brain <<<\n?", re.DOTALL)
    for rc in (home / ".bashrc", home / ".profile", home / ".zshrc"):
        if not rc.is_file():
            continue
        text = rc.read_text(encoding="utf-8")
        if "# >>> agent-brain >>>" not in text:
            continue
        if dry_run:
            print(f"[dry-run] clean {rc}")
            continue
        updated = pattern.sub("\n", text).strip("\n")
        paths.write_text_atomic(rc, updated + ("\n" if updated else ""))
        print(f"  [rc] cleaned {rc}")


def _real_user_home() -> Path:
    try:
        return Path(pwd.getpwuid(os.getuid()).pw_dir).resolve()
    except Exception:
        return paths.home_dir().resolve()


def run_uninstall(
    *,
    purge_data: bool = False,
    remove_embed: bool = False,
    unlink_skills: bool = False,
    no_service: bool = False,
    no_restore_omp: bool = False,
    dry_run: bool = False,
) -> int:
    cfg = load_config()
    policy = "unlink" if unlink_skills else cfg.skills.on_uninstall

    state = agents.uninstall_all(
        cfg,
        skill_policy=policy,
        no_restore_omp=no_restore_omp,
        dry_run=dry_run,
    )
    data_dir = Path(state["data_dir"]).expanduser() if state.get("data_dir") else cfg.storage.resolved_data_dir()

    print("==> Removing shell rc hooks")
    _clean_shell_rc(dry_run=dry_run)

    print("==> Removing CLI symlinks")
    for link in (paths.cli_bin(), paths.bm_bin(), paths.bin_dir() / "bm"):
        if link.is_symlink() or link.exists():
            if dry_run:
                print(f"[dry-run] rm -f {link}")
            else:
                link.unlink()

    if remove_embed:
        print("==> Removing local llama.cpp embedding service & model")
        same_home = paths.home_dir().resolve() == _real_user_home()
        if not no_service and same_home and shutil.which("systemctl"):
            if not dry_run:
                subprocess.run(["systemctl", "--user", "disable", "--now", "llama-embed.service"], stdout=subprocess.DEVNULL, stderr=subprocess.DEVNULL, check=False)
        svc = paths.config_home() / "systemd" / "user" / "llama-embed.service"
        if svc.exists():
            if not dry_run:
                svc.unlink()
        if not no_service and same_home and shutil.which("systemctl"):
            if not dry_run:
                subprocess.run(["systemctl", "--user", "daemon-reload"], stdout=subprocess.DEVNULL, stderr=subprocess.DEVNULL, check=False)
        for p in (paths.data_home() / "llama.cpp", paths.data_home() / "models" / "qwen3-embed"):
            if p.exists() and not dry_run:
                shutil.rmtree(p)

    print("==> Cleaning XDG config, state & runtime directories")
    for d in (paths.config_dir(), paths.state_dir(), paths.home_dir() / ".local" / "opt" / "agent-brain"):
        if d.exists():
            if dry_run:
                print(f"[dry-run] rm -rf {d}")
            else:
                shutil.rmtree(d)

    if purge_data:
        for d in (paths.home_dir() / ".basic-memory", data_dir):
            if d.exists():
                if dry_run:
                    print(f"[dry-run] rm -rf {d}")
                else:
                    shutil.rmtree(d)
        print(f"    Purged ~/.basic-memory and {data_dir}")
    else:
        print(f"    Preserved data vault {data_dir} (and ~/.basic-memory). Pass --purge-data to remove them.")

    app_dir = paths.app_data_dir()
    if app_dir.exists():
        if dry_run:
            print(f"[dry-run] rm -rf {app_dir}")
        else:
            shutil.rmtree(app_dir)

    print("Uninstall complete.")
    return 0
