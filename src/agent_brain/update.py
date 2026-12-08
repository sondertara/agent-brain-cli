"""Self-update workflow for online Git/local checkouts and offline air-gapped bundles."""

from __future__ import annotations

import os
import shutil
import subprocess
import tarfile
import tempfile
from pathlib import Path

from . import __version__
from .core.env import RuntimeEnv, read_json_dict


_IGNORE_DIRS = {".git", "dist", "build", "__pycache__", ".venv"}


def _subprocess_env(env: RuntimeEnv) -> dict[str, str]:
    sub = dict(os.environ)
    sub.update(env.environ)
    sub["HOME"] = str(env.home)
    if env.data_home != env.home / ".local" / "share":
        sub["XDG_DATA_HOME"] = str(env.data_home)
    if env.config_home != env.home / ".config":
        sub["XDG_CONFIG_HOME"] = str(env.config_home)
    if env.state_home != env.home / ".local" / "state":
        sub["XDG_STATE_HOME"] = str(env.state_home)
    return sub


def _find_uv(env: RuntimeEnv) -> str | None:
    local_uv = env.app_data_dir / "bin" / "uv"
    if local_uv.is_file() and os.access(local_uv, os.X_OK):
        return str(local_uv)
    if found := env.which("uv"):
        return found
    bin_uv = env.bin_dir / "uv"
    if bin_uv.is_file() and os.access(bin_uv, os.X_OK):
        return str(bin_uv)
    return None


def _locate_bundle_installer(root: Path) -> Path:
    candidates = [root / "install.sh", root / "agent-brain-bundle" / "install.sh"]
    for cand in candidates:
        if cand.is_file():
            return cand
    for child in sorted(root.iterdir()):
        if child.is_dir() and (child / "install.sh").is_file():
            return child / "install.sh"
    raise FileNotFoundError(f"Could not locate install.sh inside bundle: {root}")


def _copy_clean_source(src: Path, dst: Path) -> None:
    def _ignore(_cur: str, names: list[str]) -> set[str]:
        return {n for n in names if n in _IGNORE_DIRS or n.endswith(".egg-info")}

    shutil.copytree(src, dst, ignore=_ignore, dirs_exist_ok=True)


def _refresh_symlink(target: Path, link_path: Path) -> None:
    link_path.parent.mkdir(parents=True, exist_ok=True)
    if link_path.is_symlink() or link_path.exists():
        link_path.unlink()
    link_path.symlink_to(target)


def _update_from_bundle(
    env: RuntimeEnv,
    bundle: str,
    *,
    upgrade_embed: bool,
    no_service: bool,
    dry_run: bool,
) -> int:
    bundle_path = env.expand_path(bundle)
    if not bundle_path.exists():
        raise FileNotFoundError(f"Bundle not found: {bundle_path}")

    sub_env = _subprocess_env(env)
    with tempfile.TemporaryDirectory(prefix="agent-brain-bundle-upd.") as tmp:
        if bundle_path.is_dir():
            installer = _locate_bundle_installer(bundle_path)
        else:
            print(f"==> Extracting offline bundle {bundle_path}")
            extract_dir = Path(tmp) / "extracted"
            extract_dir.mkdir(parents=True, exist_ok=True)
            with tarfile.open(bundle_path, "r:*") as tf:
                tf.extractall(extract_dir, filter="data")
            installer = _locate_bundle_installer(extract_dir)

        bash_bin = env.which("bash") or "/bin/bash"
        cmd = [bash_bin, str(installer)]
        if upgrade_embed:
            cmd.append("--upgrade-embed")
        if no_service:
            cmd.append("--no-service")
        if dry_run:
            cmd.append("--dry-run")

        print(f"==> Running offline bundle installer: {' '.join(cmd)}")
        subprocess.run(cmd, env=sub_env, check=True)
    return 0


def _ensure_python312_venv(uv_bin: str, venv_dir: Path, sub_env: dict[str, str]) -> Path:
    venv_py = venv_dir / "bin" / "python"
    if venv_py.is_file() and os.access(venv_py, os.X_OK):
        probe = subprocess.run(
            [str(venv_py), "-c", "import sys; raise SystemExit(0 if sys.version_info >= (3, 12) else 1)"],
            env=sub_env,
            capture_output=True,
        )
        if probe.returncode == 0:
            return venv_py
        shutil.rmtree(venv_dir, ignore_errors=True)

    venv_dir.parent.mkdir(parents=True, exist_ok=True)
    subprocess.run([uv_bin, "venv", "--python", "3.12", str(venv_dir)], env=sub_env, check=True)
    return venv_py


def _update_online(
    env: RuntimeEnv,
    *,
    repo_url: str | None,
    ref: str | None,
    dry_run: bool,
) -> int:
    state = read_json_dict(env.state_file)
    source_url = (
        repo_url
        or env.environ.get("AGENT_BRAIN_REPO_URL")
        or str(state.get("repo_url") or "")
    ).strip()
    if not source_url:
        raise ValueError(
            "No repository URL recorded for online update. Pass --repo-url <git-url> or --bundle <tar.gz>."
        )

    uv_bin = _find_uv(env)
    if not uv_bin:
        raise FileNotFoundError("uv executable not found; install uv or pass an offline --bundle.")

    local_candidate = env.expand_path(source_url)
    is_local_dir = local_candidate.is_dir() and (local_candidate / "pyproject.toml").is_file()
    git_bin = env.which("git")
    if not is_local_dir and not git_bin:
        raise FileNotFoundError("git executable not found for online update.")
    if is_local_dir and ref and not git_bin:
        raise FileNotFoundError("git executable is required when updating to a specific --ref.")

    if dry_run:
        target_desc = f"{source_url}" + (f"@{ref}" if ref else "")
        print(f"[dry-run] update agent-brain from {target_desc} into {env.app_data_dir / 'venv'}")
        print(f"[dry-run] {env.cli_bin} doctor --fix --no-check --repo-url {source_url}")
        return 0

    sub_env = _subprocess_env(env)
    old_ver = __version__
    with tempfile.TemporaryDirectory(prefix="agent-brain-upd.") as tmp:
        tmp_root = Path(tmp)
        build_src = tmp_root / "pkg-src"
        if is_local_dir and not ref:
            print(f"==> Staging local source from {local_candidate}")
            _copy_clean_source(local_candidate, build_src)
        else:
            clone_src = str(local_candidate) if is_local_dir else source_url
            stage_clone = tmp_root / "clone"
            print(f"==> Fetching source from {clone_src}" + (f" ({ref})" if ref else ""))
            assert git_bin is not None
            if ref:
                shallow = subprocess.run(
                    [git_bin, "clone", "--depth", "1", "--branch", ref, clone_src, str(stage_clone)],
                    env=sub_env,
                    capture_output=True,
                    text=True,
                )
                if shallow.returncode != 0:
                    if stage_clone.exists():
                        shutil.rmtree(stage_clone)
                    subprocess.run([git_bin, "clone", clone_src, str(stage_clone)], env=sub_env, check=True)
                    subprocess.run([git_bin, "-C", str(stage_clone), "checkout", ref], env=sub_env, check=True)
            else:
                subprocess.run(
                    [git_bin, "clone", "--depth", "1", clone_src, str(stage_clone)],
                    env=sub_env,
                    check=True,
                )
            _copy_clean_source(stage_clone, build_src)

        venv_dir = env.app_data_dir / "venv"
        venv_py = _ensure_python312_venv(uv_bin, venv_dir, sub_env)
        print(f"==> Upgrading agent-brain inside {venv_dir}")
        subprocess.run(
            [
                uv_bin,
                "pip",
                "install",
                "--python",
                str(venv_py),
                "--upgrade",
                "--reinstall-package",
                "agent-brain",
                str(build_src),
            ],
            env=sub_env,
            check=True,
        )

        _refresh_symlink(venv_dir / "bin" / "agent-brain", env.cli_bin)
        _refresh_symlink(venv_dir / "bin" / "basic-memory", env.bm_bin)
        _refresh_symlink(venv_dir / "bin" / "bm", env.bm_alias_bin)

        print("==> Reconciling assets, Basic Memory, and agent integrations")
        subprocess.run(
            [
                str(env.cli_bin),
                "doctor",
                "--fix",
                "--no-check",
                "--repo-url",
                source_url,
            ],
            env=sub_env,
            check=True,
        )

        ver_proc = subprocess.run([str(env.cli_bin), "--version"], env=sub_env, capture_output=True, text=True)
        new_ver = ver_proc.stdout.strip() or f"agent-brain {old_ver}"
        print(f"\nUpdate complete ({old_ver} -> {new_ver}). Run 'agent-brain doctor' to verify.")
    return 0


def run_update(
    env: RuntimeEnv,
    *,
    bundle: str | None = None,
    repo_url: str | None = None,
    ref: str | None = None,
    upgrade_embed: bool = False,
    no_service: bool = False,
    dry_run: bool = False,
) -> int:
    if bundle:
        return _update_from_bundle(
            env,
            bundle,
            upgrade_embed=upgrade_embed,
            no_service=no_service,
            dry_run=dry_run,
        )
    return _update_online(env, repo_url=repo_url, ref=ref, dry_run=dry_run)
