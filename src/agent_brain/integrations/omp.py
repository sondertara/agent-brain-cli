"""OMP (Oh-My-Pi) integration adapter."""

from __future__ import annotations

import json
import os
import subprocess
from pathlib import Path
from typing import Any

from ..config import AppConfig
from ..core.env import CheckResult, RuntimeEnv
from .base import AgentAdapter, IntegrationContext, VERIFY_SECTION

MANAGED_EXT_MARKER = "// Managed by agent-brain (omp extension)"


class OmpAdapter(AgentAdapter):
    name = "omp"
    label = "OMP"

    @staticmethod
    def _mcp_path(env: RuntimeEnv) -> Path:
        return env.home / ".omp" / "agent" / "mcp.json"

    @staticmethod
    def _config_path(env: RuntimeEnv) -> Path:
        return env.home / ".omp" / "agent" / "config.yml"

    @staticmethod
    def _rule_path(env: RuntimeEnv) -> Path:
        return env.home / ".omp" / "agent" / "AGENTS.md"

    @staticmethod
    def _extension_path(env: RuntimeEnv) -> Path:
        return env.home / ".omp" / "agent" / "extensions" / "agent-brain.js"

    @staticmethod
    def _sub_env(env: RuntimeEnv) -> dict[str, str]:
        merged = dict(os.environ)
        merged.update(env.environ)
        merged["HOME"] = str(env.home)
        return merged

    @classmethod
    def _omp_get(cls, env: RuntimeEnv, key: str) -> str | None:
        omp_bin = env.which("omp")
        if not omp_bin:
            return None
        proc = subprocess.run([omp_bin, "config", "get", key], env=cls._sub_env(env), capture_output=True, text=True)
        if proc.returncode != 0:
            return None
        lines = [ln.strip() for ln in proc.stdout.splitlines() if ln.strip()]
        return lines[-1] if lines else None

    @classmethod
    def _omp_set(cls, env: RuntimeEnv, key: str, val: str, *, dry_run: bool) -> None:
        if dry_run:
            print(f"[dry-run] omp config set {key} {val}")
            return
        omp_bin = env.which("omp")
        if not omp_bin:
            return
        subprocess.run([omp_bin, "config", "set", key, val], env=cls._sub_env(env), check=True)

    def is_detected(self, env: RuntimeEnv) -> bool:
        return (env.home / ".omp" / "agent").is_dir() or bool(env.which("omp"))

    def skill_dir(self, env: RuntimeEnv) -> Path:
        return env.home / ".agents" / "skills"

    def sync(self, ctx: IntegrationContext) -> dict[str, Any]:
        print(f"[{self.name}]")
        self._sync_json_mcp(ctx, self._mcp_path(ctx.env), include_type=True)
        omp_prev = dict(ctx.existing_state.get("omp_prev") or {})
        if ctx.cfg.agents.disable_omp_builtin_memory and ctx.env.which("omp"):
            ctx.patcher.backup_once(self._config_path(ctx.env))
            if not omp_prev:
                omp_prev = {
                    "memory.backend": self._omp_get(ctx.env, "memory.backend"),
                    "autolearn.enabled": self._omp_get(ctx.env, "autolearn.enabled"),
                }
            self._omp_set(ctx.env, "memory.backend", "off", dry_run=ctx.patcher.dry_run)
            self._omp_set(ctx.env, "autolearn.enabled", "false", dry_run=ctx.patcher.dry_run)
            print(f"  [omp] set memory.backend=off and autolearn.enabled=false (previous={omp_prev})")
        if ctx.cfg.agents.hooks:
            self._sync_extension(ctx)
        self._sync_md_rule(ctx, self._rule_path(ctx.env))
        return {"omp_prev": omp_prev}

    def _sync_extension(self, ctx: IntegrationContext) -> None:
        template = (ctx.env.assets_dir / "plugins" / "omp_extension.js").read_text(encoding="utf-8")
        rendered = template.replace("__CLI_BIN__", json.dumps(str(ctx.env.cli_bin)))
        ext_path = self._extension_path(ctx.env)
        if ext_path.is_file() and ext_path.read_text(encoding="utf-8") == rendered:
            return
        ctx.patcher.write_text(ext_path, rendered, backup=True)
        print(f"  [hook] configured OMP auto-recall extension in {ext_path}")

    def uninstall(self, ctx: IntegrationContext, *, no_restore_omp: bool = False) -> None:
        self._remove_json_mcp(ctx, self._mcp_path(ctx.env))
        if not no_restore_omp and ctx.env.which("omp"):
            prev = ctx.existing_state.get("omp_prev") or {}
            for key in ("memory.backend", "autolearn.enabled"):
                val = prev.get(key)
                if val is not None:
                    self._omp_set(ctx.env, key, str(val), dry_run=ctx.patcher.dry_run)
                    print(f"  [omp] restored {key}={val}")
        ext_path = self._extension_path(ctx.env)
        if ext_path.is_file():
            try:
                txt = ext_path.read_text(encoding="utf-8")
            except OSError:
                txt = ""
            if MANAGED_EXT_MARKER in txt:
                ctx.patcher.unlink(ext_path)
                print(f"  [hook] removed OMP extension {ext_path}")
        self._remove_md_rule(ctx, self._rule_path(ctx.env))

    def verify(self, env: RuntimeEnv, cfg: AppConfig) -> list[CheckResult]:
        if not self.is_detected(env):
            return []
        results = [self._verify_json_mcp(env, self._mcp_path(env))]
        if cfg.agents.disable_omp_builtin_memory and env.which("omp"):
            mb = self._omp_get(env, "memory.backend") or ""
            ae = self._omp_get(env, "autolearn.enabled") or ""
            if mb == "off" and ae == "false":
                results.append(CheckResult("ok", VERIFY_SECTION, "OMP built-in memory/autolearn disabled (memory.backend=off, autolearn.enabled=false)"))
            else:
                results.append(CheckResult("warn", VERIFY_SECTION, f"OMP settings: memory.backend={mb}, autolearn.enabled={ae}"))
        if cfg.agents.hooks:
            ext_path = self._extension_path(env)
            if ext_path.is_file():
                txt = ext_path.read_text(encoding="utf-8")
                if MANAGED_EXT_MARKER in txt and str(env.cli_bin) in txt:
                    results.append(CheckResult("ok", VERIFY_SECTION, f"OMP auto-recall extension registered ({ext_path})"))
                else:
                    results.append(CheckResult("fail", VERIFY_SECTION, f"OMP extension invalid or stale in {ext_path}"))
            else:
                results.append(CheckResult("fail", VERIFY_SECTION, f"OMP auto-recall extension missing ({ext_path})"))
        results.extend(self._verify_md_rule(cfg, self._rule_path(env)))
        return results
