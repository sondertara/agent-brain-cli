"""OpenCode (v1 & v2) integration adapter."""

from __future__ import annotations

import json
import os
import re
import subprocess
from pathlib import Path
from typing import Any, Literal

from ..config import AppConfig
from ..core.env import CheckResult, RuntimeEnv, read_jsonc_dict
from .base import AgentAdapter, IntegrationContext, VERIFY_SECTION

MANAGED_PLUGIN_PREFIX = "// Managed by agent-brain (opencode"
_VERSION_RE = re.compile(r"\bv?(\d+)\.\d+")


class OpenCodeAdapter(AgentAdapter):
    name = "opencode"
    label = "OpenCode"

    @staticmethod
    def _config_dir(env: RuntimeEnv) -> Path:
        return env.config_home / "opencode"

    @classmethod
    def _config_path(cls, env: RuntimeEnv) -> Path:
        cfg_dir = cls._config_dir(env)
        json_path = cfg_dir / "opencode.json"
        jsonc_path = cfg_dir / "opencode.jsonc"
        if json_path.is_file():
            return json_path
        if jsonc_path.is_file():
            return jsonc_path
        return json_path

    @classmethod
    def _all_config_paths(cls, env: RuntimeEnv) -> list[Path]:
        cfg_dir = cls._config_dir(env)
        return [cfg_dir / "opencode.json", cfg_dir / "opencode.jsonc"]

    @classmethod
    def _rule_path(cls, env: RuntimeEnv) -> Path:
        return cls._config_dir(env) / "AGENTS.md"

    @classmethod
    def _plugin_path(cls, env: RuntimeEnv) -> Path:
        return cls._config_dir(env) / "plugins" / "agent-brain.js"

    def is_detected(self, env: RuntimeEnv) -> bool:
        return (
            self._config_dir(env).is_dir()
            or (env.home / ".opencode").is_dir()
            or bool(env.which("opencode"))
        )

    def skill_dir(self, env: RuntimeEnv) -> Path:
        return self._config_dir(env) / "skills"

    @classmethod
    def detect_major_version(cls, env: RuntimeEnv) -> Literal["v1", "v2"]:
        oc_bin = env.which("opencode")
        if oc_bin:
            merged_env = dict(os.environ)
            merged_env.update(env.environ)
            merged_env["HOME"] = str(env.home)
            try:
                proc = subprocess.run(
                    [oc_bin, "--version"],
                    env=merged_env,
                    capture_output=True,
                    text=True,
                    timeout=3,
                )
                out = (proc.stdout or proc.stderr or "").strip()
                m = _VERSION_RE.search(out)
                if m:
                    return "v2" if int(m.group(1)) >= 2 else "v1"
            except Exception:
                pass

        try:
            data = read_jsonc_dict(cls._config_path(env))
        except Exception:
            data = {}
        mcp = data.get("mcp")
        if "providers" in data or "plugins" in data or (isinstance(mcp, dict) and isinstance(mcp.get("servers"), dict)):
            return "v2"
        if "provider" in data or "plugin" in data:
            return "v1"
        if isinstance(mcp, dict) and any(
            k != "servers" and isinstance(v, dict) and "type" in v for k, v in mcp.items()
        ):
            return "v1"
        return "v2"

    @staticmethod
    def _desired_mcp_entry(env: RuntimeEnv, version: Literal["v1", "v2"]) -> dict[str, Any]:
        entry: dict[str, Any] = {
            "type": "local",
            "command": [str(env.bm_bin), "mcp"],
            "environment": {"BASIC_MEMORY_NO_PROMOS": "1"},
        }
        if version == "v1":
            entry["enabled"] = True
        return entry

    def sync(self, ctx: IntegrationContext) -> dict[str, Any]:
        print(f"[{self.name}]")
        version = self.detect_major_version(ctx.env)
        self._sync_mcp(ctx, version)
        if ctx.cfg.agents.hooks:
            self._sync_plugin(ctx, version)
        self._sync_md_rule(ctx, self._rule_path(ctx.env))
        return {}

    def _sync_mcp(self, ctx: IntegrationContext, version: Literal["v1", "v2"]) -> None:
        path = self._config_path(ctx.env)
        data = read_jsonc_dict(path)
        mcp = data.setdefault("mcp", {})
        if not isinstance(mcp, dict):
            raise ValueError(f"mcp is not an object in {path}")
        desired = self._desired_mcp_entry(ctx.env, version)
        changed = False

        if version == "v2":
            if "basic-memory" in mcp:
                del mcp["basic-memory"]
                changed = True
            servers = mcp.setdefault("servers", {})
            if not isinstance(servers, dict):
                raise ValueError(f"mcp.servers is not an object in {path}")
            if servers.get("basic-memory") != desired:
                servers["basic-memory"] = desired
                changed = True
        else:
            if mcp.get("basic-memory") != desired:
                mcp["basic-memory"] = desired
                changed = True

        if changed:
            ctx.patcher.write_json(path, data)
            print(f"  [mcp] registered basic-memory ({version}) in {path}")
        else:
            print(f"  [mcp] already configured ({version}) in {path}")

    def _sync_plugin(self, ctx: IntegrationContext, version: Literal["v1", "v2"]) -> None:
        asset_name = "opencode_v2.js" if version == "v2" else "opencode_v1.js"
        template = (ctx.env.assets_dir / "plugins" / asset_name).read_text(encoding="utf-8")
        rendered = template.replace("__CLI_BIN__", json.dumps(str(ctx.env.cli_bin)))
        plugin_path = self._plugin_path(ctx.env)
        if plugin_path.is_file() and plugin_path.read_text(encoding="utf-8") == rendered:
            return
        ctx.patcher.write_text(plugin_path, rendered, backup=True)
        print(f"  [hook] configured OpenCode {version} plugin in {plugin_path}")

    def uninstall(self, ctx: IntegrationContext, *, no_restore_omp: bool = False) -> None:
        for path in self._all_config_paths(ctx.env):
            if not path.is_file():
                continue
            try:
                data = read_jsonc_dict(path)
            except Exception:
                continue
            mcp = data.get("mcp")
            if not isinstance(mcp, dict):
                continue
            changed = False
            if "basic-memory" in mcp:
                del mcp["basic-memory"]
                changed = True
            servers = mcp.get("servers")
            if isinstance(servers, dict) and "basic-memory" in servers:
                del servers["basic-memory"]
                changed = True
            if changed:
                ctx.patcher.write_json(path, data, backup=False)
                print(f"  [mcp] removed basic-memory from {path}")

        plugin_path = self._plugin_path(ctx.env)
        if plugin_path.is_file():
            try:
                txt = plugin_path.read_text(encoding="utf-8")
            except OSError:
                txt = ""
            if MANAGED_PLUGIN_PREFIX in txt:
                ctx.patcher.unlink(plugin_path)
                print(f"  [hook] removed OpenCode plugin {plugin_path}")

        self._remove_md_rule(ctx, self._rule_path(ctx.env))

    def verify(self, env: RuntimeEnv, cfg: AppConfig) -> list[CheckResult]:
        if not self.is_detected(env):
            return []
        version = self.detect_major_version(env)
        results: list[CheckResult] = []
        path = self._config_path(env)
        expected_cmd = [str(env.bm_bin), "mcp"]

        if not path.is_file():
            results.append(CheckResult("fail", VERIFY_SECTION, f"OpenCode ({version}) config missing ({path})"))
        else:
            try:
                data = read_jsonc_dict(path)
            except Exception as exc:
                results.append(CheckResult("fail", VERIFY_SECTION, f"OpenCode config invalid JSON/JSONC ({path}): {exc}"))
                data = {}
            mcp = data.get("mcp") or {}
            if version == "v2":
                servers = mcp.get("servers") if isinstance(mcp, dict) else {}
                bm = servers.get("basic-memory") if isinstance(servers, dict) else None
                stale_v1 = isinstance(mcp, dict) and "basic-memory" in mcp
                if isinstance(bm, dict) and bm.get("command") == expected_cmd and not stale_v1:
                    results.append(CheckResult("ok", VERIFY_SECTION, f"OpenCode (v2) MCP registered ({path})"))
                else:
                    results.append(CheckResult("fail", VERIFY_SECTION, f"OpenCode (v2) MCP invalid or stale v1 key in {path}"))
            else:
                bm = mcp.get("basic-memory") if isinstance(mcp, dict) else None
                if isinstance(bm, dict) and bm.get("command") == expected_cmd:
                    results.append(CheckResult("ok", VERIFY_SECTION, f"OpenCode (v1) MCP registered ({path})"))
                else:
                    results.append(CheckResult("fail", VERIFY_SECTION, f"OpenCode (v1) MCP invalid in {path}"))

        if cfg.agents.hooks:
            plugin_path = self._plugin_path(env)
            expected_marker = f"// Managed by agent-brain (opencode {version})"
            if plugin_path.is_file():
                txt = plugin_path.read_text(encoding="utf-8")
                if expected_marker in txt and str(env.cli_bin) in txt:
                    results.append(CheckResult("ok", VERIFY_SECTION, f"OpenCode ({version}) auto-recall plugin registered ({plugin_path})"))
                else:
                    results.append(CheckResult("fail", VERIFY_SECTION, f"OpenCode plugin stale or mismatched version in {plugin_path}"))
            else:
                results.append(CheckResult("fail", VERIFY_SECTION, f"OpenCode ({version}) plugin missing ({plugin_path})"))

        results.extend(self._verify_md_rule(cfg, self._rule_path(env)))
        return results
