"""XDG path resolution and atomic file helpers (stdlib only)."""

from __future__ import annotations

import json
import os
import tempfile
from pathlib import Path
from typing import Any


def home_dir() -> Path:
    return Path.home()


def data_home() -> Path:
    return Path(os.environ.get("XDG_DATA_HOME") or (home_dir() / ".local" / "share")).expanduser()


def config_home() -> Path:
    return Path(os.environ.get("XDG_CONFIG_HOME") or (home_dir() / ".config")).expanduser()


def state_home() -> Path:
    return Path(os.environ.get("XDG_STATE_HOME") or (home_dir() / ".local" / "state")).expanduser()


def bin_dir() -> Path:
    return home_dir() / ".local" / "bin"


def app_data_dir() -> Path:
    return data_home() / "agent-brain"


def builtin_skills_dir() -> Path:
    return app_data_dir() / "builtin-skills"


def config_dir() -> Path:
    return config_home() / "agent-brain"


def config_file() -> Path:
    return config_dir() / "config.toml"


def env_file() -> Path:
    return config_dir() / "env"


def state_dir() -> Path:
    return state_home() / "agent-brain"


def state_file() -> Path:
    return state_dir() / "state.json"


def projects_file() -> Path:
    return state_dir() / "projects.json"


def backups_dir() -> Path:
    return state_dir() / "backups"


def bm_bin() -> Path:
    return bin_dir() / "basic-memory"


def cli_bin() -> Path:
    return bin_dir() / "agent-brain"


def bm_config_file() -> Path:
    return home_dir() / ".basic-memory" / "config.json"


def templates_dir() -> Path:
    return Path(__file__).resolve().parent / "templates"


def write_text_atomic(path: Path, content: str, *, mode: int | None = None) -> None:
    path.parent.mkdir(parents=True, exist_ok=True)
    fd, tmp_name = tempfile.mkstemp(prefix=f".{path.name}.", dir=str(path.parent))
    try:
        with os.fdopen(fd, "w", encoding="utf-8") as fh:
            fh.write(content)
        if mode is not None:
            os.chmod(tmp_name, mode)
        os.replace(tmp_name, path)
    except Exception:
        try:
            os.unlink(tmp_name)
        except OSError:
            pass
        raise


def write_json_atomic(path: Path, data: Any, *, mode: int | None = None) -> None:
    write_text_atomic(path, json.dumps(data, indent=2, ensure_ascii=False) + "\n", mode=mode)


def read_json_dict(path: Path) -> dict[str, Any]:
    if not path.is_file():
        return {}
    raw = path.read_text(encoding="utf-8").strip()
    if not raw:
        return {}
    data = json.loads(raw)
    if not isinstance(data, dict):
        raise ValueError(f"Expected JSON object in {path}")
    return data
