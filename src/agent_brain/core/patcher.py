"""Idempotent, dry-run-aware file patcher with single-shot original backups."""

from __future__ import annotations

import os
import re
import shutil
from dataclasses import dataclass
from pathlib import Path
from typing import Any, Mapping

from .env import RuntimeEnv, read_json_dict, write_json_atomic, write_text_atomic


MD_BEGIN = "<!-- >>> agent-brain >>> -->"
MD_END = "<!-- <<< agent-brain <<< -->"
TOML_BEGIN = "# >>> agent-brain >>>"
TOML_END = "# <<< agent-brain <<<"
SH_BEGIN = "# >>> agent-brain >>>"
SH_END = "# <<< agent-brain <<<"


@dataclass
class FilePatcher:
    """Encapsulates atomic mutations, single-shot `.orig` backups, and dry-run logging."""

    env: RuntimeEnv
    dry_run: bool = False

    def backup_once(self, path: Path) -> Path | None:
        if self.dry_run or not path.exists():
            return None
        rel = path.relative_to(self.env.home) if path.is_relative_to(self.env.home) else Path(path.name)
        dst = self.env.backups_dir / f"{str(rel).replace(os.sep, '__')}.orig"
        if not dst.exists():
            dst.parent.mkdir(parents=True, exist_ok=True)
            shutil.copy2(path, dst)
        return dst

    def write_text(
        self,
        path: Path,
        content: str,
        *,
        backup: bool = True,
        mode: int | None = None,
    ) -> None:
        if backup:
            self.backup_once(path)
        if not self.dry_run:
            write_text_atomic(path, content, mode=mode)

    def write_json(
        self,
        path: Path,
        data: Mapping[str, Any],
        *,
        backup: bool = True,
        mode: int | None = None,
    ) -> None:
        if backup:
            self.backup_once(path)
        if not self.dry_run:
            write_json_atomic(path, dict(data), mode=mode)

    def unlink(self, path: Path) -> bool:
        if not (path.is_symlink() or path.exists()):
            return False
        if not self.dry_run:
            path.unlink()
        return True

    def upsert_marked_block(self, path: Path, begin: str, end: str, body: str) -> bool:
        block = f"{begin}\n{body.rstrip()}\n{end}\n"
        existing = path.read_text(encoding="utf-8") if path.exists() else ""
        pattern = re.compile(rf"{re.escape(begin)}.*?{re.escape(end)}\n?", re.DOTALL)
        if pattern.search(existing):
            updated = pattern.sub(block, existing, count=1)
        else:
            sep = "" if (not existing or existing.endswith("\n\n")) else ("\n" if existing.endswith("\n") else "\n\n")
            updated = f"{existing}{sep}{block}"
        if updated == existing and path.exists():
            return False
        self.write_text(path, updated, backup=True)
        return True

    def remove_marked_block(
        self,
        path: Path,
        begin: str,
        end: str,
        *,
        remove_if_empty: bool = False,
    ) -> bool:
        if not path.is_file():
            return False
        existing = path.read_text(encoding="utf-8")
        pattern = re.compile(rf"\n?{re.escape(begin)}.*?{re.escape(end)}\n?", re.DOTALL)
        if not pattern.search(existing):
            return False
        updated = pattern.sub("\n", existing).strip("\n")
        if not updated and remove_if_empty:
            self.unlink(path)
            return True
        if not self.dry_run:
            write_text_atomic(path, updated + ("\n" if updated else ""))
        return True

    def upsert_mcp_server(self, path: Path, server_name: str, entry: dict[str, Any]) -> bool:
        data = read_json_dict(path)
        servers = data.setdefault("mcpServers", {})
        if not isinstance(servers, dict):
            raise ValueError(f"mcpServers is not an object in {path}")
        if servers.get(server_name) == entry:
            return False
        self.backup_once(path)
        servers[server_name] = entry
        if not self.dry_run:
            write_json_atomic(path, data)
        return True

    def remove_mcp_server(self, path: Path, server_name: str) -> bool:
        if not path.is_file():
            return False
        data = read_json_dict(path)
        servers = data.get("mcpServers")
        if not isinstance(servers, dict) or server_name not in servers:
            return False
        del servers[server_name]
        if not self.dry_run:
            write_json_atomic(path, data)
        return True
