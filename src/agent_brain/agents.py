"""Idempotent, non-destructive multi-agent MCP, hook, rule, and skill integrator."""

from __future__ import annotations

import json
import os
import re
import shutil
import subprocess
from pathlib import Path
from typing import Any

from . import paths
from .config import AppConfig, VALID_AGENTS


MD_BEGIN = "<!-- >>> agent-brain >>> -->"
MD_END = "<!-- <<< agent-brain <<< -->"
TOML_BEGIN = "# >>> agent-brain >>>"
TOML_END = "# <<< agent-brain <<<"


def _backup_file(path: Path, backup_dir: Path, home: Path, *, dry_run: bool) -> None:
    if dry_run or not path.exists():
        return
    rel = path.relative_to(home) if path.is_relative_to(home) else Path(path.name)
    dst = backup_dir / f"{str(rel).replace(os.sep, '__')}.orig"
    if not dst.exists():
        dst.parent.mkdir(parents=True, exist_ok=True)
        shutil.copy2(path, dst)


def _upsert_marked_block(path: Path, begin: str, end: str, body: str, backup_dir: Path, home: Path, *, dry_run: bool) -> None:
    block = f"{begin}\n{body.rstrip()}\n{end}\n"
    existing = path.read_text(encoding="utf-8") if path.exists() else ""
    pattern = re.compile(rf"{re.escape(begin)}.*?{re.escape(end)}\n?", re.DOTALL)
    if pattern.search(existing):
        updated = pattern.sub(block, existing, count=1)
    else:
        sep = "" if (not existing or existing.endswith("\n\n")) else ("\n" if existing.endswith("\n") else "\n\n")
        updated = f"{existing}{sep}{block}"
    if updated == existing and path.exists():
        return
    _backup_file(path, backup_dir, home, dry_run=dry_run)
    if not dry_run:
        paths.write_text_atomic(path, updated)
    print(f"  [rule] updated {path}")


def _remove_marked_block(path: Path, begin: str, end: str, *, dry_run: bool, remove_if_empty: bool = False) -> None:
    if not path.is_file():
        return
    existing = path.read_text(encoding="utf-8")
    pattern = re.compile(rf"\n?{re.escape(begin)}.*?{re.escape(end)}\n?", re.DOTALL)
    if not pattern.search(existing):
        return
    updated = pattern.sub("\n", existing).strip("\n")
    if not updated and remove_if_empty:
        if not dry_run:
            path.unlink()
        print(f"  [rule] removed empty {path}")
        return
    if not dry_run:
        paths.write_text_atomic(path, updated + ("\n" if updated else ""))
    print(f"  [rule] removed agent-brain block from {path}")


def detect_agents(targets: str | list[str], *, for_uninstall: bool = False) -> list[str]:
    if isinstance(targets, list):
        return targets
    if targets != "auto":
        return [a.strip().lower() for a in targets.split(",") if a.strip() and a.strip().lower() in VALID_AGENTS]
    if for_uninstall:
        return list(VALID_AGENTS)

    home = paths.home_dir()
    detected: list[str] = []
    if (home / ".gemini" / "config").is_dir():
        detected.append("antigravity")
    if (home / ".claude").is_dir() or shutil.which("claude"):
        detected.append("claude")
    if (home / ".cursor").is_dir() or shutil.which("cursor"):
        detected.append("cursor")
    if (home / ".omp" / "agent").is_dir() or shutil.which("omp"):
        detected.append("omp")
    if shutil.which("codex") or (home / ".codex" / "config.toml").is_file():
        detected.append("codex")
    return detected


def _bm_mcp_entry(bm_bin: str, *, include_type: bool = False) -> dict[str, Any]:
    entry: dict[str, Any] = {
        "command": bm_bin,
        "args": ["mcp"],
        "env": {"BASIC_MEMORY_NO_PROMOS": "1"},
    }
    if include_type:
        return {"type": "stdio", **entry}
    return entry


def _configure_mcp_json(path: Path, bm_bin: str, backup_dir: Path, home: Path, *, dry_run: bool, include_type: bool = False) -> None:
    data = paths.read_json_dict(path)
    servers = data.setdefault("mcpServers", {})
    if not isinstance(servers, dict):
        raise ValueError(f"mcpServers is not an object in {path}")
    desired = _bm_mcp_entry(bm_bin, include_type=include_type)
    if servers.get("basic-memory") != desired:
        _backup_file(path, backup_dir, home, dry_run=dry_run)
        servers["basic-memory"] = desired
        if not dry_run:
            paths.write_json_atomic(path, data)
        print(f"  [mcp] registered basic-memory in {path}")
    else:
        print(f"  [mcp] already configured in {path}")


def _unconfigure_mcp_json(path: Path, *, dry_run: bool) -> None:
    if not path.is_file():
        return
    data = paths.read_json_dict(path)
    servers = data.get("mcpServers")
    if isinstance(servers, dict) and "basic-memory" in servers:
        del servers["basic-memory"]
        if not dry_run:
            paths.write_json_atomic(path, data)
        print(f"  [mcp] removed basic-memory from {path}")


def _is_claude_session_hook(item: Any) -> bool:
    s = json.dumps(item)
    return ("hook session-start" in s or "hooks/session-start.py" in s) and "--harness claude" in s


def _configure_antigravity_hook(path: Path, cli_bin: str, backup_dir: Path, home: Path, *, dry_run: bool) -> None:
    data = paths.read_json_dict(path)
    hooks = data.setdefault("hooks", {})
    if not isinstance(hooks, dict):
        raise ValueError(f"hooks is not an object in {path}")
    desired = {
        "enabled": True,
        "SessionStart": [
            {
                "type": "command",
                "command": f'"{cli_bin}" hook session-start --harness antigravity',
                "timeout": 5,
            }
        ],
    }
    if hooks.get("agent-brain-session-start") != desired:
        _backup_file(path, backup_dir, home, dry_run=dry_run)
        hooks["agent-brain-session-start"] = desired
        if not dry_run:
            paths.write_json_atomic(path, data)
        print(f"  [hook] configured SessionStart in {path}")


def _unconfigure_antigravity_hook(path: Path, *, dry_run: bool) -> None:
    if not path.is_file():
        return
    data = paths.read_json_dict(path)
    hooks = data.get("hooks")
    if not isinstance(hooks, dict) or "agent-brain-session-start" not in hooks:
        return
    del hooks["agent-brain-session-start"]
    if not hooks and len(data) == 1:
        if not dry_run:
            path.unlink()
        print(f"  [hook] removed empty {path}")
        return
    if not dry_run:
        paths.write_json_atomic(path, data)
    print(f"  [hook] removed agent-brain-session-start from {path}")


def _configure_claude_hook(path: Path, cli_bin: str, backup_dir: Path, home: Path, *, dry_run: bool) -> None:
    data = paths.read_json_dict(path)
    hooks = data.setdefault("hooks", {})
    if not isinstance(hooks, dict):
        raise ValueError(f"hooks is not an object in {path}")
    session_start = hooks.setdefault("SessionStart", [])
    if not isinstance(session_start, list):
        raise ValueError(f"hooks.SessionStart is not a list in {path}")

    desired_entry = {
        "hooks": [
            {
                "type": "command",
                "command": f'"{cli_bin}" hook session-start --harness claude',
                "timeout": 5,
            }
        ]
    }
    filtered = [item for item in session_start if not _is_claude_session_hook(item)]
    filtered.append(desired_entry)
    if filtered != session_start:
        _backup_file(path, backup_dir, home, dry_run=dry_run)
        hooks["SessionStart"] = filtered
        if not dry_run:
            paths.write_json_atomic(path, data)
        print(f"  [hook] configured SessionStart in {path}")


def _unconfigure_claude_hook(path: Path, *, dry_run: bool) -> None:
    if not path.is_file():
        return
    data = paths.read_json_dict(path)
    hooks = data.get("hooks")
    if not isinstance(hooks, dict):
        return
    session_start = hooks.get("SessionStart")
    if not isinstance(session_start, list):
        return
    filtered = [item for item in session_start if not _is_claude_session_hook(item)]
    if len(filtered) == len(session_start):
        return
    if filtered:
        hooks["SessionStart"] = filtered
    else:
        del hooks["SessionStart"]
    if not hooks:
        del data["hooks"]
    if not dry_run:
        paths.write_json_atomic(path, data)
    print(f"  [hook] removed SessionStart entry from {path}")


def _omp_get(key: str) -> str | None:
    if not shutil.which("omp"):
        return None
    proc = subprocess.run(["omp", "config", "get", key], capture_output=True, text=True)
    if proc.returncode != 0:
        return None
    lines = [ln.strip() for ln in proc.stdout.splitlines() if ln.strip()]
    return lines[-1] if lines else None


def _omp_set(key: str, val: str, *, dry_run: bool) -> None:
    if dry_run:
        print(f"[dry-run] omp config set {key} {val}")
        return
    subprocess.run(["omp", "config", "set", key, val], check=True)


def _sync_skill_dir(src_skills: Path, target_dir: Path, *, dry_run: bool) -> list[str]:
    linked: list[str] = []
    if not src_skills.is_dir():
        return linked
    if not dry_run:
        target_dir.mkdir(parents=True, exist_ok=True)
    for skill_dir in sorted(src_skills.iterdir()):
        if not skill_dir.is_dir() or not (skill_dir / "SKILL.md").is_file():
            continue
        dst = target_dir / skill_dir.name
        if dst.is_symlink():
            if dst.resolve() == skill_dir.resolve():
                linked.append(str(dst))
                continue
            # If pointing to another agent-brain managed dir (e.g. migration from old ~/agent-brain/skills), repoint cleanly
            if not dry_run:
                dst.unlink()
                dst.symlink_to(skill_dir)
            print(f"  [skill] repointed {dst} -> {skill_dir}")
            linked.append(str(dst))
            continue
        if dst.exists():
            print(f"  [warn] skip existing non-symlink {dst}")
            continue
        if not dry_run:
            dst.symlink_to(skill_dir)
        print(f"  [skill] linked {dst} -> {skill_dir}")
        linked.append(str(dst))
    return linked


def _prune_stale_symlinks(prev_links: list[str], current_links: set[str], *, dry_run: bool) -> None:
    for p_str in prev_links:
        if p_str in current_links:
            continue
        p = Path(p_str)
        if p.is_symlink():
            if not dry_run:
                p.unlink()
            print(f"  [skill] pruned stale symlink {p}")


def _agent_skill_targets(agents: list[str]) -> list[Path]:
    home = paths.home_dir()
    targets: list[Path] = []
    if "antigravity" in agents or "omp" in agents:
        targets.append(home / ".agents" / "skills")
    if "claude" in agents:
        targets.append(home / ".claude" / "skills")
    if "cursor" in agents:
        targets.append(home / ".cursor" / "skills")
    if "codex" in agents:
        targets.append(home / ".codex" / "skills")
    # deduplicate preserving order
    seen: set[Path] = set()
    uniq: list[Path] = []
    for t in targets:
        if t not in seen:
            seen.add(t)
            uniq.append(t)
    return uniq


def install_all(
    cfg: AppConfig,
    *,
    agents_override: str | None = None,
    installed_embed_service: bool | None = None,
    dry_run: bool = False,
) -> dict[str, Any]:
    home = paths.home_dir()
    backup_dir = paths.backups_dir()
    state_path = paths.state_file()
    existing_state = paths.read_json_dict(state_path)

    bm_bin = str(paths.bm_bin())
    cli_bin = str(paths.cli_bin())
    data_dir = cfg.storage.resolved_data_dir()
    builtin_skills = paths.builtin_skills_dir()
    user_skills = data_dir / "skills"
    rule_fragment = (paths.templates_dir() / "global_rule.md").read_text(encoding="utf-8")

    targets = agents_override if agents_override is not None else cfg.agents.targets
    agents = detect_agents(targets, for_uninstall=False)
    print(f"==> Integrating agents: {', '.join(agents) if agents else '(none detected)'}")

    omp_prev = dict(existing_state.get("omp_prev") or {})

    if "antigravity" in agents:
        print("[antigravity]")
        _configure_mcp_json(home / ".gemini" / "config" / "mcp_config.json", bm_bin, backup_dir, home, dry_run=dry_run)
        if cfg.agents.hooks:
            _configure_antigravity_hook(home / ".gemini" / "config" / "hooks.json", cli_bin, backup_dir, home, dry_run=dry_run)
        if cfg.agents.rules:
            _upsert_marked_block(home / ".gemini" / "GEMINI.md", MD_BEGIN, MD_END, rule_fragment, backup_dir, home, dry_run=dry_run)

    if "claude" in agents:
        print("[claude]")
        _configure_mcp_json(home / ".claude.json", bm_bin, backup_dir, home, dry_run=dry_run)
        if cfg.agents.hooks:
            _configure_claude_hook(home / ".claude" / "settings.json", cli_bin, backup_dir, home, dry_run=dry_run)
        if cfg.agents.rules:
            _upsert_marked_block(home / ".claude" / "CLAUDE.md", MD_BEGIN, MD_END, rule_fragment, backup_dir, home, dry_run=dry_run)

    if "cursor" in agents:
        print("[cursor]")
        _configure_mcp_json(home / ".cursor" / "mcp.json", bm_bin, backup_dir, home, dry_run=dry_run)

    if "omp" in agents:
        print("[omp]")
        _configure_mcp_json(home / ".omp" / "agent" / "mcp.json", bm_bin, backup_dir, home, dry_run=dry_run, include_type=True)
        if cfg.agents.disable_omp_builtin_memory and shutil.which("omp"):
            _backup_file(home / ".omp" / "agent" / "config.yml", backup_dir, home, dry_run=dry_run)
            if not omp_prev:
                omp_prev = {
                    "memory.backend": _omp_get("memory.backend"),
                    "autolearn.enabled": _omp_get("autolearn.enabled"),
                }
            _omp_set("memory.backend", "off", dry_run=dry_run)
            _omp_set("autolearn.enabled", "false", dry_run=dry_run)
            print(f"  [omp] set memory.backend=off and autolearn.enabled=false (previous={omp_prev})")

    if "codex" in agents:
        print("[codex]")
        body = (
            "[mcp_servers.basic-memory]\n"
            f'command = "{bm_bin}"\n'
            'args = ["mcp"]\n\n'
            "[mcp_servers.basic-memory.env]\n"
            'BASIC_MEMORY_NO_PROMOS = "1"'
        )
        _upsert_marked_block(home / ".codex" / "config.toml", TOML_BEGIN, TOML_END, body, backup_dir, home, dry_run=dry_run)

    builtin_links: list[str] = []
    user_skill_links: list[str] = []
    for t_dir in _agent_skill_targets(agents):
        builtin_links.extend(_sync_skill_dir(builtin_skills, t_dir, dry_run=dry_run))
        user_skill_links.extend(_sync_skill_dir(user_skills, t_dir, dry_run=dry_run))

    _prune_stale_symlinks(
        list(existing_state.get("builtin_links") or []),
        set(builtin_links),
        dry_run=dry_run,
    )
    _prune_stale_symlinks(
        list(existing_state.get("user_skill_links") or []),
        set(user_skill_links),
        dry_run=dry_run,
    )

    installed_embed = bool(existing_state.get("installed_embed_service", False))
    if installed_embed_service is True:
        installed_embed = True

    new_state: dict[str, Any] = {
        "data_dir": str(data_dir),
        "bm_bin": bm_bin,
        "cli_bin": cli_bin,
        "agents": sorted(set(existing_state.get("agents", [])) | set(agents)),
        "builtin_links": sorted(set(builtin_links)),
        "user_skill_links": sorted(set(user_skill_links)),
        "omp_prev": omp_prev,
        "installed_embed_service": installed_embed,
    }
    if not dry_run:
        paths.write_json_atomic(state_path, new_state, mode=0o600)
    return new_state


def _handle_skill_uninstall(
    state: dict[str, Any],
    data_dir: Path,
    policy: str,
    *,
    dry_run: bool,
) -> None:
    builtin_root = paths.builtin_skills_dir().resolve()
    user_skills_root = (data_dir / "skills").resolve()
    home = paths.home_dir()
    all_skill_dirs = [
        home / ".agents" / "skills",
        home / ".claude" / "skills",
        home / ".cursor" / "skills",
        home / ".codex" / "skills",
    ]

    tracked_builtin = set(state.get("builtin_links") or [])
    tracked_user = set(state.get("user_skill_links") or [])

    for sdir in all_skill_dirs:
        if not sdir.is_dir():
            continue
        for entry in sorted(sdir.iterdir()):
            if not entry.is_symlink():
                continue
            entry_str = str(entry)
            try:
                resolved = entry.resolve()
            except OSError:
                resolved = Path(os.readlink(entry))
            raw_target = Path(os.readlink(entry))

            is_builtin = (
                entry_str in tracked_builtin
                or resolved.is_relative_to(builtin_root)
                or str(raw_target).startswith(str(builtin_root))
            )
            if is_builtin:
                if not dry_run:
                    entry.unlink()
                print(f"  [skill] unlinked builtin {entry}")
                continue

            is_user_skill = (
                entry_str in tracked_user
                or resolved.is_relative_to(user_skills_root)
                or str(raw_target).startswith(str(user_skills_root))
            )
            if is_user_skill:
                if policy == "materialize" and resolved.is_dir() and (resolved / "SKILL.md").is_file():
                    if not dry_run:
                        entry.unlink()
                        shutil.copytree(resolved, entry)
                    print(f"  [skill] materialized custom skill {entry}")
                else:
                    if not dry_run:
                        entry.unlink()
                    print(f"  [skill] unlinked custom skill {entry}")


def uninstall_all(
    cfg: AppConfig,
    *,
    skill_policy: str | None = None,
    no_restore_omp: bool = False,
    dry_run: bool = False,
) -> dict[str, Any]:
    home = paths.home_dir()
    state = paths.read_json_dict(paths.state_file())
    data_dir = Path(state["data_dir"]).expanduser() if state.get("data_dir") else cfg.storage.resolved_data_dir()
    policy = skill_policy or cfg.skills.on_uninstall
    agents = sorted(set(state.get("agents") or []) | set(VALID_AGENTS))

    print(f"==> Uninstalling agent-brain integrations ({', '.join(agents)})")

    if "antigravity" in agents:
        _unconfigure_mcp_json(home / ".gemini" / "config" / "mcp_config.json", dry_run=dry_run)
        _unconfigure_antigravity_hook(home / ".gemini" / "config" / "hooks.json", dry_run=dry_run)
        _remove_marked_block(home / ".gemini" / "GEMINI.md", MD_BEGIN, MD_END, dry_run=dry_run, remove_if_empty=True)

    if "claude" in agents:
        _unconfigure_mcp_json(home / ".claude.json", dry_run=dry_run)
        _unconfigure_claude_hook(home / ".claude" / "settings.json", dry_run=dry_run)
        _remove_marked_block(home / ".claude" / "CLAUDE.md", MD_BEGIN, MD_END, dry_run=dry_run, remove_if_empty=True)

    if "cursor" in agents:
        _unconfigure_mcp_json(home / ".cursor" / "mcp.json", dry_run=dry_run)

    if "omp" in agents:
        _unconfigure_mcp_json(home / ".omp" / "agent" / "mcp.json", dry_run=dry_run)
        if not no_restore_omp and shutil.which("omp"):
            prev = state.get("omp_prev") or {}
            for key in ("memory.backend", "autolearn.enabled"):
                val = prev.get(key)
                if val is not None:
                    _omp_set(key, str(val), dry_run=dry_run)
                    print(f"  [omp] restored {key}={val}")

    if "codex" in agents:
        _remove_marked_block(home / ".codex" / "config.toml", TOML_BEGIN, TOML_END, dry_run=dry_run, remove_if_empty=True)

    _handle_skill_uninstall(state, data_dir, policy, dry_run=dry_run)
    return state
