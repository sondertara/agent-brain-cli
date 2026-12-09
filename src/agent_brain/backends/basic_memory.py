"""Anti-corruption gateway for Basic Memory CLI, config sync, and embedding probes."""

from __future__ import annotations

import json
import os
import subprocess
import urllib.request
from dataclasses import dataclass
from pathlib import Path

from ..config import AppConfig, EmbeddingConfig, save_config
from ..core.env import CheckResult, RuntimeEnv, read_json_dict, write_json_atomic


def is_endpoint_reachable(api_base: str, timeout: float = 2.0) -> bool:
    if not api_base:
        return False
    url = api_base.rstrip("/") + "/models"
    req = urllib.request.Request(url, method="GET")
    try:
        with urllib.request.urlopen(req, timeout=timeout) as resp:
            return 200 <= resp.status < 500
    except Exception:
        return False


def probe_embedding_endpoint(cfg: EmbeddingConfig, env: RuntimeEnv) -> CheckResult:
    section = f"Embedding Service ({cfg.provider}: {cfg.api_base or 'local'})"
    if cfg.provider not in {"openai", "litellm"} or not cfg.api_base:
        return CheckResult("ok", section, f"embedding provider={cfg.provider} (no remote endpoint required)")

    url = cfg.api_base.rstrip("/") + "/embeddings"
    api_key = env.environ.get(cfg.api_key_env, "") if cfg.api_key_env else cfg.api_key
    body = json.dumps({"input": ["验证中文 embedding"], "model": cfg.model}).encode("utf-8")
    headers = {"Content-Type": "application/json"}
    if api_key:
        headers["Authorization"] = f"Bearer {api_key}"
    req = urllib.request.Request(url, data=body, headers=headers, method="POST")
    try:
        with urllib.request.urlopen(req, timeout=15) as resp:
            parsed = json.loads(resp.read().decode("utf-8"))
            dim = len(parsed["data"][0]["embedding"])
            if dim == cfg.dimensions:
                return CheckResult("ok", section, f"embedding endpoint returned {dim} dimensions")
            return CheckResult("fail", section, f"embedding dimensions={dim}, expected {cfg.dimensions}")
    except Exception as exc:
        return CheckResult("fail", section, f"embedding endpoint unreachable ({url}): {exc}")


@dataclass(frozen=True)
class BasicMemoryClient:
    """Encapsulates ~/.basic-memory/config.json updates and `basic-memory` subprocesses."""

    env: RuntimeEnv

    def _subprocess_env(self) -> dict[str, str]:
        sub_env = dict(os.environ)
        sub_env.update(self.env.environ)
        sub_env["HOME"] = str(self.env.home)
        sub_env["BASIC_MEMORY_NO_PROMOS"] = "1"
        return sub_env

    def sync_config_and_index(
        self,
        cfg: AppConfig,
        *,
        dry_run: bool = False,
        force_reindex: bool = False,
        fallback_fastembed: bool = False,
    ) -> bool:
        data_dir = cfg.storage.resolved_data_dir(self.env)
        mem_dir = data_dir / "memory"
        bm_cfg_path = self.env.bm_config_file
        bm_bin = self.env.bm_bin

        embed_up = True
        if cfg.embedding.provider in {"openai", "litellm"} and cfg.embedding.api_base:
            embed_up = is_endpoint_reachable(cfg.embedding.api_base)
            if not embed_up and fallback_fastembed:
                print(f"    [warn] {cfg.embedding.api_base} unreachable; switching embedding.provider to 'fastembed'")
                cfg.embedding.provider = "fastembed"
                cfg.embedding.model = "bge-small-en-v1.5"
                cfg.embedding.api_base = ""
                cfg.embedding.api_key = ""
                cfg.embedding.dimensions = 384
                cfg.embedding.query_prefix = ""
                save_config(cfg, env=self.env, dry_run=dry_run)
                embed_up = True
            elif not embed_up:
                print(f"    [warn] Embedding endpoint {cfg.embedding.api_base} is unreachable; vector reindex will be skipped.")

        if dry_run:
            print(f"[dry-run] sync {bm_cfg_path} (brain -> {mem_dir}) and reindex")
            return embed_up

        existing_bm = read_json_dict(bm_cfg_path)
        api_key = (
            self.env.environ.get(cfg.embedding.api_key_env, "")
            if cfg.embedding.api_key_env
            else cfg.embedding.api_key
        )

        patch: dict[str, object] = {
            "auto_update": False,
            "cloud_promo_opt_out": True,
            "default_project": "brain",
            "default_search_type": "hybrid",
            "reranker_enabled": cfg.embedding.reranker_enabled,
            "semantic_embedding_provider": cfg.embedding.provider,
            "semantic_embedding_model": cfg.embedding.model,
            "semantic_embedding_batch_size": cfg.embedding.batch_size,
            "semantic_embedding_sync_batch_size": cfg.embedding.batch_size,
            "semantic_embedding_request_concurrency": cfg.embedding.concurrency,
            "semantic_min_similarity": cfg.embedding.min_similarity,
        }
        if cfg.embedding.provider == "fastembed":
            patch["semantic_embedding_api_base"] = None
            patch["semantic_embedding_api_key"] = None
            patch["semantic_embedding_dimensions"] = None
            patch["semantic_embedding_query_prefix"] = None
        else:
            patch["semantic_embedding_api_base"] = cfg.embedding.api_base or None
            patch["semantic_embedding_api_key"] = api_key or None
            patch["semantic_embedding_dimensions"] = cfg.embedding.dimensions
            patch["semantic_embedding_query_prefix"] = cfg.embedding.query_prefix or None

        existing_bm.update(patch)
        write_json_atomic(bm_cfg_path, existing_bm, mode=0o600)

        if not bm_bin.is_file():
            raise FileNotFoundError(f"basic-memory binary not found at {bm_bin}")

        sub_env = self._subprocess_env()
        projects = existing_bm.get("projects") if isinstance(existing_bm.get("projects"), dict) else {}
        curr_path = projects.get("brain", {}).get("path") if isinstance(projects.get("brain"), dict) else None
        if curr_path != str(mem_dir):
            if "brain" in projects:
                subprocess.run(
                    [str(bm_bin), "project", "remove", "brain", "--local"],
                    env=sub_env,
                    stdout=subprocess.DEVNULL,
                    stderr=subprocess.DEVNULL,
                    check=False,
                )
            subprocess.run(
                [str(bm_bin), "project", "add", "brain", str(mem_dir), "--default", "--local"],
                env=sub_env,
                check=True,
            )
        else:
            subprocess.run(
                [str(bm_bin), "project", "default", "brain", "--local"],
                env=sub_env,
                stdout=subprocess.DEVNULL,
                stderr=subprocess.DEVNULL,
                check=False,
            )

        cmd = [str(bm_bin), "reindex", "--project", "brain"]
        if force_reindex:
            cmd.append("--full")
        if not embed_up:
            cmd.append("--search")
        subprocess.run(cmd, env=sub_env, check=True)
        return embed_up

    def reindex_search_quiet(self, *, dry_run: bool = False) -> None:
        bm = self.env.bm_bin
        if dry_run or not bm.is_file():
            return
        subprocess.run(
            [str(bm), "reindex", "--search", "--project", "brain"],
            env=self._subprocess_env(),
            stdout=subprocess.DEVNULL,
            stderr=subprocess.DEVNULL,
            check=False,
        )

    def verify(self, cfg: AppConfig, data_dir: Path) -> list[CheckResult]:
        section = "XDG Layout, Basic Memory & Semantic Retrieval"
        results: list[CheckResult] = []
        bm_cfg_path = self.env.bm_config_file
        if bm_cfg_path.is_file():
            bm_cfg = read_json_dict(bm_cfg_path)
            errs = []
            if bm_cfg.get("auto_update") is not False:
                errs.append("auto_update!=false")
            if bm_cfg.get("reranker_enabled") is not cfg.embedding.reranker_enabled:
                errs.append("reranker_enabled mismatch")
            if bm_cfg.get("projects", {}).get("brain", {}).get("path") != str(data_dir / "memory"):
                errs.append(f"brain path mismatch: {bm_cfg.get('projects', {}).get('brain', {}).get('path')}")
            if errs:
                results.append(CheckResult("fail", section, f"basic-memory config.json issue: {'; '.join(errs)}"))
            else:
                results.append(CheckResult("ok", section, f"basic-memory config.json verified (brain -> {data_dir / 'memory'})"))
        else:
            results.append(CheckResult("fail", section, f"missing {bm_cfg_path}"))

        bm_bin = self.env.bm_bin
        if bm_bin.is_file():
            sub_env = self._subprocess_env()
            st = subprocess.run([str(bm_bin), "status", "--project", "brain"], env=sub_env, capture_output=True)
            results.append(
                CheckResult("ok", section, "basic-memory status passed")
                if st.returncode == 0
                else CheckResult("fail", section, "basic-memory status failed")
            )
            doc = subprocess.run(
                [str(bm_bin), "doctor", "--skip-self-test", "--project", "brain"],
                env=sub_env,
                capture_output=True,
            )
            results.append(
                CheckResult("ok", section, "basic-memory doctor passed")
                if doc.returncode == 0
                else CheckResult("fail", section, "basic-memory doctor failed")
            )
            gr = subprocess.run(
                [str(bm_bin), "grep", "--semantic", "工作环境 技术栈 偏好", "--project", "brain", "--json"],
                env=sub_env,
                capture_output=True,
                text=True,
            )
            if gr.returncode == 0 and any(k in gr.stdout for k in ("core/", "domains/", "profile", "file_path", "permalink")):
                results.append(CheckResult("ok", section, "semantic search retrieved expected memory note"))
            else:
                results.append(CheckResult("fail", section, f"semantic search did not retrieve expected note ({gr.stdout[:180]})"))

        return results
