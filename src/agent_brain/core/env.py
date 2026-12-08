"""Runtime environment dependency injection, XDG paths, and atomic I/O helpers."""

from __future__ import annotations

import json
import os
import shutil
import tempfile
from dataclasses import dataclass, field
from pathlib import Path
from typing import Any, Literal, Mapping


VALID_AGENTS = ("antigravity", "claude", "cursor", "omp", "codex")


@dataclass(frozen=True)
class CheckResult:
    """Structured health check record returned by subsystems and rendered by doctor."""

    status: Literal["ok", "warn", "fail"]
    section: str
    message: str

    def to_dict(self) -> dict[str, str]:
        return {"status": self.status, "section": self.section, "message": self.message}


@dataclass(frozen=True)
class RuntimeEnv:
    """Immutable XDG/home/environ context enabling hermetic sandbox testing."""

    home: Path
    data_home: Path
    config_home: Path
    state_home: Path
    environ: Mapping[str, str] = field(default_factory=dict)

    @classmethod
    def from_system(cls) -> RuntimeEnv:
        home = Path.home()
        env = dict(os.environ)
        data_home = Path(env.get("XDG_DATA_HOME") or (home / ".local" / "share")).expanduser()
        config_home = Path(env.get("XDG_CONFIG_HOME") or (home / ".config")).expanduser()
        state_home = Path(env.get("XDG_STATE_HOME") or (home / ".local" / "state")).expanduser()
        return cls(
            home=home,
            data_home=data_home,
            config_home=config_home,
            state_home=state_home,
            environ=env,
        )

    @classmethod
    def for_root(cls, root: Path, environ: Mapping[str, str] | None = None) -> RuntimeEnv:
        root_resolved = root.expanduser().resolve()
        isolated_env = (
            dict(environ)
            if environ is not None
            else {"PATH": str(root_resolved / ".local" / "bin")}
        )
        return cls(
            home=root_resolved,
            data_home=root_resolved / ".local" / "share",
            config_home=root_resolved / ".config",
            state_home=root_resolved / ".local" / "state",
            environ=isolated_env,
        )

    @property
    def bin_dir(self) -> Path:
        return self.home / ".local" / "bin"

    @property
    def app_data_dir(self) -> Path:
        return self.data_home / "agent-brain"

    @property
    def builtin_skills_dir(self) -> Path:
        return self.app_data_dir / "builtin-skills"

    @property
    def config_dir(self) -> Path:
        return self.config_home / "agent-brain"

    @property
    def config_file(self) -> Path:
        return self.config_dir / "config.toml"

    @property
    def env_file(self) -> Path:
        return self.config_dir / "env"

    @property
    def state_dir(self) -> Path:
        return self.state_home / "agent-brain"

    @property
    def state_file(self) -> Path:
        return self.state_dir / "state.json"

    @property
    def projects_file(self) -> Path:
        return self.state_dir / "projects.json"

    @property
    def backups_dir(self) -> Path:
        return self.state_dir / "backups"

    @property
    def bm_bin(self) -> Path:
        return self.bin_dir / "basic-memory"

    @property
    def bm_alias_bin(self) -> Path:
        return self.bin_dir / "bm"

    @property
    def cli_bin(self) -> Path:
        return self.bin_dir / "agent-brain"

    @property
    def bm_config_file(self) -> Path:
        if bm_dir := self.environ.get("BASIC_MEMORY_CONFIG_DIR"):
            return self.expand_path(bm_dir) / "config.json"
        if self.environ.get("XDG_CONFIG_HOME"):
            return self.config_home / "basic-memory" / "config.json"
        return self.home / ".basic-memory" / "config.json"

    @property
    def assets_dir(self) -> Path:
        return Path(__file__).resolve().parent.parent / "assets"

    def which(self, cmd: str) -> str | None:
        if "PATH" in self.environ:
            return shutil.which(cmd, path=self.environ.get("PATH"))
        return shutil.which(cmd)

    def expand_path(self, raw: str) -> Path:
        if raw == "~":
            return self.home
        if raw.startswith("~/"):
            return self.home / raw[2:]
        return Path(raw).expanduser()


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
