"""Single-source-of-truth TOML configuration (~/.config/agent-brain/config.toml)."""

from __future__ import annotations

import os
import tomllib
from dataclasses import dataclass, field
from pathlib import Path
from typing import Any

from .core.env import RuntimeEnv, VALID_AGENTS, write_text_atomic


VALID_PROVIDERS = ("openai", "fastembed", "litellm")
VALID_UNINSTALL_POLICIES = ("materialize", "unlink")


@dataclass
class StorageConfig:
    data_dir: str = "~/agent-brain"

    def resolved_data_dir(self, env: RuntimeEnv | None = None) -> Path:
        environ = env.environ if env is not None else os.environ
        raw = environ.get("AGENT_BRAIN_DATA_DIR") or self.data_dir
        if env is not None:
            return env.expand_path(raw).resolve()
        return Path(raw).expanduser().resolve()


@dataclass
class EmbeddingConfig:
    provider: str = "openai"
    api_base: str = "http://127.0.0.1:38080/v1"
    api_key: str = "local"
    api_key_env: str = ""
    model: str = "Qwen/Qwen3-Embedding-0.6B"
    dimensions: int = 1024
    query_prefix: str = "Instruct: Given a query, retrieve relevant memory passages that answer it\nQuery: "
    batch_size: int = 4
    concurrency: int = 1
    min_similarity: float = 0.35
    reranker_enabled: bool = False


@dataclass
class AgentsConfig:
    targets: str | list[str] = "auto"
    hooks: bool = True
    rules: bool = True
    disable_omp_builtin_memory: bool = True


@dataclass
class SkillsConfig:
    on_uninstall: str = "materialize"


@dataclass
class AppConfig:
    storage: StorageConfig = field(default_factory=StorageConfig)
    embedding: EmbeddingConfig = field(default_factory=EmbeddingConfig)
    agents: AgentsConfig = field(default_factory=AgentsConfig)
    skills: SkillsConfig = field(default_factory=SkillsConfig)


def validate_config(cfg: AppConfig) -> AppConfig:
    if cfg.embedding.provider not in VALID_PROVIDERS:
        raise ValueError(f"embedding.provider must be one of {VALID_PROVIDERS}, got {cfg.embedding.provider!r}")
    if cfg.embedding.dimensions <= 0:
        raise ValueError("embedding.dimensions must be > 0")
    if cfg.embedding.batch_size <= 0 or cfg.embedding.concurrency <= 0:
        raise ValueError("embedding.batch_size and embedding.concurrency must be > 0")
    if not (0.0 <= cfg.embedding.min_similarity <= 1.0):
        raise ValueError("embedding.min_similarity must be between 0.0 and 1.0")
    if cfg.skills.on_uninstall not in VALID_UNINSTALL_POLICIES:
        raise ValueError(f"skills.on_uninstall must be one of {VALID_UNINSTALL_POLICIES}, got {cfg.skills.on_uninstall!r}")
    if isinstance(cfg.agents.targets, list):
        bad = [a for a in cfg.agents.targets if a not in VALID_AGENTS]
        if bad:
            raise ValueError(f"Unknown agent(s) in agents.targets: {', '.join(bad)}")
    elif cfg.agents.targets != "auto":
        raise ValueError("agents.targets must be 'auto' or a list of valid agent names")
    return cfg


def load_config(path: Path | None = None, *, env: RuntimeEnv | None = None) -> AppConfig:
    cfg_path = path or (env.config_file if env is not None else RuntimeEnv.from_system().config_file)
    cfg = AppConfig()
    if not cfg_path.is_file():
        return cfg

    raw = tomllib.loads(cfg_path.read_text(encoding="utf-8"))
    if s := raw.get("storage"):
        if "data_dir" in s:
            cfg.storage.data_dir = str(s["data_dir"])
    if e := raw.get("embedding"):
        for k in ("provider", "api_base", "api_key", "api_key_env", "model", "query_prefix"):
            if k in e and e[k] is not None:
                setattr(cfg.embedding, k, str(e[k]))
        for k in ("dimensions", "batch_size", "concurrency"):
            if k in e and e[k] is not None:
                setattr(cfg.embedding, k, int(e[k]))
        if "min_similarity" in e and e["min_similarity"] is not None:
            cfg.embedding.min_similarity = float(e["min_similarity"])
        if "reranker_enabled" in e:
            cfg.embedding.reranker_enabled = bool(e["reranker_enabled"])
    if a := raw.get("agents"):
        if "targets" in a:
            t = a["targets"]
            if isinstance(t, list):
                cfg.agents.targets = [str(x).strip().lower() for x in t if str(x).strip()]
            else:
                cfg.agents.targets = str(t).strip().lower()
        for k in ("hooks", "rules", "disable_omp_builtin_memory"):
            if k in a:
                setattr(cfg.agents, k, bool(a[k]))
    if sk := raw.get("skills"):
        if "on_uninstall" in sk:
            cfg.skills.on_uninstall = str(sk["on_uninstall"]).strip().lower()

    return validate_config(cfg)


def _toml_str(val: str) -> str:
    escaped = (
        val.replace("\\", "\\\\")
        .replace('"', '\\"')
        .replace("\n", "\\n")
        .replace("\r", "\\r")
        .replace("\t", "\\t")
    )
    return f'"{escaped}"'


def _toml_val(val: Any) -> str:
    if isinstance(val, bool):
        return "true" if val else "false"
    if isinstance(val, (int, float)):
        return str(val)
    if isinstance(val, list):
        return "[" + ", ".join(_toml_str(str(x)) for x in val) + "]"
    return _toml_str(str(val))


def render_toml(cfg: AppConfig) -> str:
    validate_config(cfg)
    lines = [
        "# Agent Brain configuration (managed by `agent-brain config` & `agent-brain doctor --fix`)",
        "",
        "[storage]",
        f"data_dir = {_toml_str(cfg.storage.data_dir)}",
        "",
        "[embedding]",
        f"provider = {_toml_str(cfg.embedding.provider)}",
        f"api_base = {_toml_str(cfg.embedding.api_base)}",
        f"api_key = {_toml_str(cfg.embedding.api_key)}",
        f"api_key_env = {_toml_str(cfg.embedding.api_key_env)}",
        f"model = {_toml_str(cfg.embedding.model)}",
        f"dimensions = {cfg.embedding.dimensions}",
        f"query_prefix = {_toml_str(cfg.embedding.query_prefix)}",
        f"batch_size = {cfg.embedding.batch_size}",
        f"concurrency = {cfg.embedding.concurrency}",
        f"min_similarity = {cfg.embedding.min_similarity}",
        f"reranker_enabled = {_toml_val(cfg.embedding.reranker_enabled)}",
        "",
        "[agents]",
        f"targets = {_toml_val(cfg.agents.targets)}",
        f"hooks = {_toml_val(cfg.agents.hooks)}",
        f"rules = {_toml_val(cfg.agents.rules)}",
        f"disable_omp_builtin_memory = {_toml_val(cfg.agents.disable_omp_builtin_memory)}",
        "",
        "[skills]",
        f"on_uninstall = {_toml_str(cfg.skills.on_uninstall)}",
        "",
    ]
    rendered = "\n".join(lines)
    tomllib.loads(rendered)
    return rendered


def save_config(
    cfg: AppConfig,
    path: Path | None = None,
    *,
    env: RuntimeEnv | None = None,
    dry_run: bool = False,
) -> Path:
    cfg_path = path or (env.config_file if env is not None else RuntimeEnv.from_system().config_file)
    content = render_toml(cfg)
    if not dry_run:
        write_text_atomic(cfg_path, content, mode=0o600)
    return cfg_path


def _parse_bool(raw: str) -> bool:
    low = raw.strip().lower()
    if low in {"1", "true", "yes", "on"}:
        return True
    if low in {"0", "false", "no", "off"}:
        return False
    raise ValueError(f"Invalid boolean value: {raw!r}")


def set_config_values(cfg: AppConfig, assignments: list[str]) -> AppConfig:
    if not assignments:
        raise ValueError("Provide at least one key=value assignment")

    section_map: dict[str, Any] = {
        "storage": cfg.storage,
        "embedding": cfg.embedding,
        "agents": cfg.agents,
        "skills": cfg.skills,
    }

    for item in assignments:
        if "=" not in item:
            raise ValueError(f"Expected key=value, got {item!r}")
        key, raw_val = item.split("=", 1)
        key = key.strip()
        if "." not in key:
            raise ValueError(f"Expected <section>.<key>=<value>, got {item!r}")
        sec_name, field_name = key.split(".", 1)
        sec_obj = section_map.get(sec_name)
        if sec_obj is None or not hasattr(sec_obj, field_name):
            raise ValueError(f"Unknown config key: {key!r}")

        current = getattr(sec_obj, field_name)
        if key == "agents.targets":
            if raw_val.strip().lower() == "auto":
                coerced: Any = "auto"
            else:
                coerced = [x.strip().lower() for x in raw_val.strip("[]").split(",") if x.strip()]
        elif isinstance(current, bool):
            coerced = _parse_bool(raw_val)
        elif isinstance(current, int):
            coerced = int(raw_val)
        elif isinstance(current, float):
            coerced = float(raw_val)
        else:
            coerced = raw_val
        setattr(sec_obj, field_name, coerced)

    return validate_config(cfg)
