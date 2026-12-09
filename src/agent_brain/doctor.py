"""Fast status summary and full end-to-end health doctor."""

from __future__ import annotations

import json
import os
import subprocess
import time

from . import integrations
from .backends.basic_memory import BasicMemoryClient, probe_embedding_endpoint
from .config import load_config
from .core.env import CheckResult, RuntimeEnv, read_json_dict
from .hook import build_prompt_recall_brief, build_session_start_brief, format_output
from .project import list_projects
from .recall import recall_observations


def run_status(env: RuntimeEnv | None = None, *, as_json: bool = False) -> int:
    runtime = env or RuntimeEnv.from_system()
    cfg = load_config(env=runtime)
    data_dir = cfg.storage.resolved_data_dir(runtime)
    state = read_json_dict(runtime.state_file)
    projects = list_projects(cfg, env=runtime)

    mem_dir = data_dir / "memory"
    note_count = sum(1 for _ in mem_dir.rglob("*.md")) if mem_dir.is_dir() else 0
    user_skills_dir = data_dir / "skills"
    custom_skills = (
        sorted(d.name for d in user_skills_dir.iterdir() if d.is_dir() and (d / "SKILL.md").is_file())
        if user_skills_dir.is_dir()
        else []
    )
    builtin_dir = runtime.builtin_skills_dir
    builtin_skills = (
        sorted(d.name for d in builtin_dir.iterdir() if d.is_dir() and (d / "SKILL.md").is_file())
        if builtin_dir.is_dir()
        else []
    )

    summary = {
        "config_file": str(runtime.config_file),
        "data_dir": str(data_dir),
        "embedding": {
            "provider": cfg.embedding.provider,
            "model": cfg.embedding.model,
            "api_base": cfg.embedding.api_base,
            "dimensions": cfg.embedding.dimensions,
        },
        "skills": {
            "builtin": builtin_skills,
            "custom": custom_skills,
            "on_uninstall": cfg.skills.on_uninstall,
        },
        "notes_count": note_count,
        "projects": projects,
        "agents": state.get("agents", []),
    }
    if as_json:
        print(json.dumps(summary, indent=2, ensure_ascii=False))
        return 0

    print(f"Config   : {summary['config_file']}")
    print(f"Data Dir : {summary['data_dir']} ({note_count} markdown files)")
    print(f"Embedding: {cfg.embedding.provider} | {cfg.embedding.model} ({cfg.embedding.dimensions}d) @ {cfg.embedding.api_base or 'local'}")
    print(f"Skills   : {len(builtin_skills)} builtin, {len(custom_skills)} custom (on_uninstall={cfg.skills.on_uninstall})")
    print(f"Agents   : {', '.join(summary['agents']) if summary['agents'] else '(not synced)'}")
    print(f"Projects : {len(projects)} registered")
    for p in projects:
        print(f"  - {p['slug']}: {', '.join(p['bound_paths']) or '(no bound local path)'}")
    return 0


def collect_doctor_checks(env: RuntimeEnv | None = None) -> list[CheckResult]:
    runtime = env or RuntimeEnv.from_system()
    cfg = load_config(env=runtime)
    data_dir = cfg.storage.resolved_data_dir(runtime)
    results: list[CheckResult] = []

    # 1. Embedding Service
    sec_embed = f"Embedding Service ({cfg.embedding.provider}: {cfg.embedding.api_base or 'local'})"
    if cfg.embedding.provider in {"openai", "litellm"} and cfg.embedding.api_base:
        systemctl = runtime.which("systemctl")
        if systemctl:
            res = subprocess.run([systemctl, "--user", "is-active", "llama-embed.service"], capture_output=True, text=True)
            if res.returncode == 0:
                mem = subprocess.run(
                    [systemctl, "--user", "show", "-p", "MemoryCurrent", "--value", "llama-embed.service"],
                    capture_output=True,
                    text=True,
                )
                val = mem.stdout.strip()
                if val.isdigit() and int(val) > 0:
                    results.append(CheckResult("ok", sec_embed, f"llama-embed.service active ({int(val) // 1024 // 1024} MB)"))
                else:
                    results.append(CheckResult("ok", sec_embed, "llama-embed.service active"))
            else:
                results.append(CheckResult("warn", sec_embed, "llama-embed.service inactive in systemd --user (checking endpoint directly)"))
    results.append(probe_embedding_endpoint(cfg.embedding, runtime))

    # 2. XDG Layout, Basic Memory & Semantic Retrieval
    sec_xdg = "XDG Layout, Basic Memory & Semantic Retrieval"
    bm_bin = runtime.bm_bin
    cli_bin = runtime.cli_bin
    if bm_bin.is_file() and os.access(bm_bin, os.X_OK):
        ver = subprocess.run([str(bm_bin), "--version"], capture_output=True, text=True).stdout.strip().splitlines()[0]
        results.append(CheckResult("ok", sec_xdg, f"basic-memory binary present: {bm_bin} ({ver})"))
    else:
        results.append(CheckResult("fail", sec_xdg, f"basic-memory binary missing: {bm_bin}"))

    if cli_bin.is_file() and os.access(cli_bin, os.X_OK):
        results.append(CheckResult("ok", sec_xdg, f"agent-brain CLI present: {cli_bin}"))
    else:
        results.append(CheckResult("fail", sec_xdg, f"agent-brain CLI missing: {cli_bin}"))

    if (runtime.app_data_dir / "venv").is_dir() and runtime.config_file.is_file() and runtime.state_file.is_file():
        results.append(
            CheckResult(
                "ok",
                sec_xdg,
                f"XDG layout verified (data={runtime.app_data_dir}, config={runtime.config_file}, state={runtime.state_file})",
            )
        )
    else:
        results.append(
            CheckResult(
                "fail",
                sec_xdg,
                f"incomplete XDG layout under {runtime.app_data_dir} / {runtime.config_file} / {runtime.state_file}",
            )
        )

    results.extend(BasicMemoryClient(runtime).verify(cfg, data_dir))

    # 3. Two-Stage Hooks & Scoped Hybrid Recall
    sec_hook = "Hooks & Scoped Hybrid Recall"
    for harness in ("antigravity", "claude", "cursor"):
        t0 = time.perf_counter()
        sample_payload = (
            {"workspace_roots": [str(runtime.home)], "conversation_id": "doctor-probe"}
            if harness == "cursor"
            else {"cwd": str(runtime.home), "workspacePaths": []}
        )
        out = format_output(
            harness,
            build_session_start_brief(sample_payload, env=runtime),
            event="SessionStart",
        )
        ms = (time.perf_counter() - t0) * 1000
        try:
            parsed = json.loads(out)
            dumped = json.dumps(parsed, ensure_ascii=False)
            if "workspace-baseline" in dumped and "Active Projects" not in dumped:
                results.append(CheckResult("ok", sec_hook, f"session-start ({harness}) valid baseline without project leak ({ms:.1f} ms)"))
            else:
                results.append(CheckResult("fail", sec_hook, f"session-start ({harness}) invalid baseline output"))
        except Exception as exc:
            results.append(CheckResult("fail", sec_hook, f"session-start ({harness}) invalid JSON: {exc}"))

    trivial_out = format_output(
        "antigravity",
        build_prompt_recall_brief({"invocationNum": 0, "lastUserInput": "push下吧"}, env=runtime),
        event="PreInvocation",
    )
    followup_out = format_output(
        "antigravity",
        build_prompt_recall_brief({"invocationNum": 1, "lastUserInput": "glibc 2.31 offline packaging"}, env=runtime),
        event="PreInvocation",
    )
    if trivial_out == "{}" and followup_out == "{}":
        results.append(CheckResult("ok", sec_hook, "prompt-submit skips trivial prompts and invocationNum>0"))
    else:
        results.append(CheckResult("fail", sec_hook, f"prompt-submit noise filter failed ({trivial_out}, {followup_out})"))

    probe_res = recall_observations(
        "Linux 桌面 KDE Wayland 与离线打包 glibc 基线",
        cwd=runtime.home,
        allow_sync=False,
        env=runtime,
        cfg=cfg,
    )
    mode = "hybrid vector+lexical" if probe_res.used_vector else "lexical fallback"
    results.append(
        CheckResult(
            "ok" if probe_res.hits else "warn",
            sec_hook,
            f"recall probe ({mode}): {len(probe_res.hits)} hit(s) across {probe_res.candidates_considered} observations ({probe_res.elapsed_ms:.1f} ms)",
        )
    )

    # 4. Multi-Agent MCP, Hooks, Rules & Skills
    results.extend(integrations.verify_all(cfg, runtime))

    # 5. Pure Data Vault Hygiene
    sec_vault = "Pure Data Vault Hygiene"
    git_bin = runtime.which("git")
    if (data_dir / ".git").is_dir() and git_bin:
        st = subprocess.run([git_bin, "-C", str(data_dir), "status", "--porcelain"], capture_output=True, text=True).stdout
        bad_lines = [ln for ln in st.splitlines() if any(ext in ln for ext in (".env", ".db", ".sqlite", ".tar.gz", ".key", ".pem"))]
        if bad_lines:
            results.append(CheckResult("fail", sec_vault, f"Sensitive or runtime files in {data_dir}: {bad_lines}"))
        else:
            results.append(CheckResult("ok", sec_vault, f"Data vault git status clean of secrets/DBs ({data_dir})"))
    else:
        results.append(CheckResult("ok", sec_vault, f"Data vault present at {data_dir}"))

    tool_artifacts = [x for x in ("install.sh", "uninstall.sh", "verify.sh", "hooks", "scripts") if (data_dir / x).exists()]
    if tool_artifacts:
        results.append(CheckResult("warn", sec_vault, f"Legacy tool scripts still inside data vault {data_dir}: {', '.join(tool_artifacts)}"))
    else:
        results.append(CheckResult("ok", sec_vault, "Data vault contains pure memory/skills assets (zero tool scripts)"))

    return results


def run_doctor(env: RuntimeEnv | None = None, *, as_json: bool = False) -> int:
    results = collect_doctor_checks(env)
    passed = not any(r.status == "fail" for r in results)

    if as_json:
        print(json.dumps({"passed": passed, "checks": [r.to_dict() for r in results]}, indent=2, ensure_ascii=False))
        return 0 if passed else 1

    grouped: dict[str, list[CheckResult]] = {}
    for item in results:
        grouped.setdefault(item.section, []).append(item)

    tag_map = {"ok": "[ok]  ", "warn": "[warn]", "fail": "[fail]"}
    for idx, (section, items) in enumerate(grouped.items(), start=1):
        print(f"== {idx}. {section}")
        for item in items:
            print(f"  {tag_map[item.status]} {item.message}")

    print()
    print("Result: ALL CHECKS PASSED" if passed else "Result: SOME CHECKS FAILED")
    return 0 if passed else 1
