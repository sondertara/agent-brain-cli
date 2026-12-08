"""Dual-source skill symlink synchronization and uninstall lifecycle management."""

from __future__ import annotations

import os
import shutil
from dataclasses import dataclass
from pathlib import Path
from typing import Any, Mapping

from ..core.env import CheckResult, RuntimeEnv
from .base import VERIFY_SECTION


@dataclass(frozen=True)
class SkillManager:
    """Manages builtin meta-skills vs user-authored custom skills across agent skill directories."""

    env: RuntimeEnv
    dry_run: bool = False

    def _sync_skill_source(self, src_skills: Path, target_dir: Path) -> list[str]:
        linked: list[str] = []
        if not src_skills.is_dir():
            return linked
        if not self.dry_run:
            target_dir.mkdir(parents=True, exist_ok=True)
        for skill_dir in sorted(src_skills.iterdir()):
            if not skill_dir.is_dir() or not (skill_dir / "SKILL.md").is_file():
                continue
            dst = target_dir / skill_dir.name
            if dst.is_symlink():
                if dst.resolve() == skill_dir.resolve():
                    linked.append(str(dst))
                    continue
                if not self.dry_run:
                    dst.unlink()
                    dst.symlink_to(skill_dir)
                print(f"  [skill] repointed {dst} -> {skill_dir}")
                linked.append(str(dst))
                continue
            if dst.exists():
                print(f"  [warn] skip existing non-symlink {dst}")
                continue
            if not self.dry_run:
                dst.symlink_to(skill_dir)
            print(f"  [skill] linked {dst} -> {skill_dir}")
            linked.append(str(dst))
        return linked

    def _prune_stale_symlinks(self, prev_links: list[str], current_links: set[str]) -> None:
        for p_str in prev_links:
            if p_str in current_links:
                continue
            p = Path(p_str)
            if p.is_symlink():
                if not self.dry_run:
                    p.unlink()
                print(f"  [skill] pruned stale symlink {p}")

    def sync(
        self,
        target_dirs: list[Path],
        user_skills_dir: Path,
        existing_state: Mapping[str, Any],
    ) -> tuple[list[str], list[str]]:
        builtin_links: list[str] = []
        user_skill_links: list[str] = []
        builtin_dir = self.env.builtin_skills_dir

        for t_dir in target_dirs:
            builtin_links.extend(self._sync_skill_source(builtin_dir, t_dir))
            user_skill_links.extend(self._sync_skill_source(user_skills_dir, t_dir))

        self._prune_stale_symlinks(list(existing_state.get("builtin_links") or []), set(builtin_links))
        self._prune_stale_symlinks(list(existing_state.get("user_skill_links") or []), set(user_skill_links))
        return sorted(set(builtin_links)), sorted(set(user_skill_links))

    def uninstall(
        self,
        all_skill_dirs: list[Path],
        user_skills_dir: Path,
        state: Mapping[str, Any],
        policy: str,
    ) -> None:
        builtin_root = self.env.builtin_skills_dir.resolve()
        user_skills_root = user_skills_dir.resolve()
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
                    if not self.dry_run:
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
                        if not self.dry_run:
                            entry.unlink()
                            shutil.copytree(resolved, entry)
                        print(f"  [skill] materialized custom skill {entry}")
                    else:
                        if not self.dry_run:
                            entry.unlink()
                        print(f"  [skill] unlinked custom skill {entry}")

    def verify(self, target_dirs: list[Path], user_skills_dir: Path) -> list[CheckResult]:
        results: list[CheckResult] = []
        builtin_dir = self.env.builtin_skills_dir
        builtin_names: list[str] = []
        if builtin_dir.is_dir():
            for sdir in sorted(builtin_dir.iterdir()):
                if not sdir.is_dir() or not (sdir / "SKILL.md").is_file():
                    continue
                builtin_names.append(sdir.name)
                txt = (sdir / "SKILL.md").read_text(encoding="utf-8")
                if not (txt.startswith("---\n") and "\nname:" in txt and "\ndescription:" in txt):
                    results.append(CheckResult("fail", VERIFY_SECTION, f"Invalid SKILL.md frontmatter: {sdir / 'SKILL.md'}"))
                for tdir in target_dirs:
                    if not (tdir / sdir.name).is_symlink():
                        results.append(CheckResult("fail", VERIFY_SECTION, f"Missing builtin skill symlink: {tdir / sdir.name}"))

        custom_names: list[str] = []
        if user_skills_dir.is_dir():
            for sdir in sorted(user_skills_dir.iterdir()):
                if sdir.is_dir() and (sdir / "SKILL.md").is_file():
                    custom_names.append(sdir.name)
                    for tdir in target_dirs:
                        if not (tdir / sdir.name).is_symlink():
                            results.append(CheckResult("fail", VERIFY_SECTION, f"Missing custom skill symlink: {tdir / sdir.name}"))

        targets_desc = ", ".join(str(t) for t in target_dirs) if target_dirs else "(no target skill dir)"
        results.append(
            CheckResult(
                "ok",
                VERIFY_SECTION,
                f"Verified {len(builtin_names)} builtin + {len(custom_names)} custom skill(s) across {targets_desc}",
            )
        )
        return results
