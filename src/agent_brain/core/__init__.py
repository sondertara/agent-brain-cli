"""Core infrastructure primitives (stdlib only)."""

from .env import CheckResult, RuntimeEnv, VALID_AGENTS, read_json_dict, write_json_atomic, write_text_atomic
from .patcher import FilePatcher, MD_BEGIN, MD_END, SH_BEGIN, SH_END, TOML_BEGIN, TOML_END

__all__ = [
    "CheckResult",
    "FilePatcher",
    "MD_BEGIN",
    "MD_END",
    "RuntimeEnv",
    "SH_BEGIN",
    "SH_END",
    "TOML_BEGIN",
    "TOML_END",
    "VALID_AGENTS",
    "read_json_dict",
    "write_json_atomic",
    "write_text_atomic",
]
