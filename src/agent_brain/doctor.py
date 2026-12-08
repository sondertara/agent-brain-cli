"""Fast status summary and full end-to-end health doctor."""

from __future__ import annotations

import json
import os
import shutil
import subprocess
import time
import urllib.request
from pathlib import Path

from . import paths
from .config import load_config
from .hook import build_brief, format_output
from .project import list_projects


def run_status(*, as_json: bool = False) -> int:
    cfg = load_config()
    data_dir = cfg.storage.resolved_data_dir()
    state = paths.read_json_dict(paths.state_file())
    projects = list_projects(cfg)

    mem_dir = data_dir / "memory"
    note_count = sum(1 for _ in mem_dir.rglob("*.md")) if mem_dir.is_dir() else 0
    user_skills_dir = data_dir / "skills"
    custom_skills = (
        sorted(d.name for d in user_skills_dir.iterdir() if d.is_dir() and (d / "SKILL.md").is_file())
        if user_skills_dir.is_dir()
        else []
    )
    builtin_dir = paths.builtin_skills_dir()
    builtin_skills = (
        sorted(d.name for d in builtin_dir.iterdir() if d.is_dir() and (d / "SKILL.md").is_file())
        if builtin_dir.is_dir()
        else []
    )

    summary = {
        "config_file": str(paths.config_file()),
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


def run_doctor() -> int:
    cfg = load_config()
    data_dir = cfg.storage.resolved_data_dir()
    home = paths.home_dir()
    fail = 0

    def ok(msg: str) -> None:
        print(f"  [ok]   {msg}")

    def warn(msg: str) -> None:
        print(f"  [warn] {msg}")

    def bad(msg: str) -> None:
        nonlocal fail
        print(f"  [fail] {msg}")
        fail = 1

    print(f"== 1. Embedding Service ({cfg.embedding.provider}: {cfg.embedding.api_base or 'local'})")
    if cfg.embedding.provider in {"openai", "litellm"} and cfg.embedding.api_base:
        if shutil.which("systemctl"):
            res = subprocess.run(["systemctl", "--user", "is-active", "llama-embed.service"], capture_output=True, text=True)
            if res.returncode == 0:
                mem = subprocess.run(["systemctl", "--user", "show", "-p", "MemoryCurrent", "--value", "llama-embed.service"], capture_output=True, text=True)
                val = mem.stdout.strip()
                if val.isdigit() and int(val) > 0:
                    ok(f"llama-embed.service active ({int(val) // 1024 // 1024} MB)")
                else:
                    ok("llama-embed.service active")
            else:
                warn("llama-embed.service inactive in systemd --user (checking endpoint directly)")

        url = cfg.embedding.api_base.rstrip("/") + "/embeddings"
        api_key = os.environ.get(cfg.embedding.api_key_env) if cfg.embedding.api_key_env else cfg.embedding.api_key
        body = json.dumps({"input": ["验证中文 embedding"], "model": cfg.embedding.model}).encode("utf-8")
        headers = {"Content-Type": "application/json"}
        if api_key:
            headers["Authorization"] = f"Bearer {api_key}"
        req = urllib.request.Request(url, data=body, headers=headers, method="POST")
        try:
            with urllib.request.urlopen(req, timeout=15) as resp:
                parsed = json.loads(resp.read().decode("utf-8"))
                dim = len(parsed["data"][0]["embedding"])
                if dim == cfg.embedding.dimensions:
                    ok(f"embedding endpoint returned {dim} dimensions")
                else:
                    bad(f"embedding dimensions={dim}, expected {cfg.embedding.dimensions}")
        except Exception as exc:
            bad(f"embedding endpoint unreachable ({url}): {exc}")
    else:
        ok(f"embedding provider={cfg.embedding.provider} (no remote endpoint required)")

    print("== 2. XDG Layout, Basic Memory & Semantic Retrieval")
    bm_bin = paths.bm_bin()
    cli_bin = paths.cli_bin()
    if bm_bin.is_file() and os.access(bm_bin, os.X_OK):
        ver = subprocess.run([str(bm_bin), "--version"], capture_output=True, text=True).stdout.strip().splitlines()[0]
        ok(f"basic-memory binary present: {bm_bin} ({ver})")
    else:
        bad(f"basic-memory binary missing: {bm_bin}")

    if cli_bin.is_file() and os.access(cli_bin, os.X_OK):
        ok(f"agent-brain CLI present: {cli_bin}")
    else:
        bad(f"agent-brain CLI missing: {cli_bin}")

    if (paths.app_data_dir() / "venv").is_dir() and paths.config_file().is_file() and paths.state_file().is_file():
        ok(f"XDG layout verified (data={paths.app_data_dir()}, config={paths.config_file()}, state={paths.state_file()})")
    else:
        bad(f"incomplete XDG layout under {paths.app_data_dir()} / {paths.config_file()} / {paths.state_file()}")

    bm_cfg_path = paths.bm_config_file()
    if bm_cfg_path.is_file():
        bm_cfg = paths.read_json_dict(bm_cfg_path)
        errs = []
        if bm_cfg.get("auto_update") is not False:
            errs.append("auto_update!=false")
        if bm_cfg.get("reranker_enabled") is not cfg.embedding.reranker_enabled:
            errs.append("reranker_enabled mismatch")
        if bm_cfg.get("projects", {}).get("brain", {}).get("path") != str(data_dir / "memory"):
            errs.append(f"brain path mismatch: {bm_cfg.get('projects', {}).get('brain', {}).get('path')}")
        if errs:
            bad(f"basic-memory config.json issue: {'; '.join(errs)}")
        else:
            ok(f"basic-memory config.json verified (brain -> {data_dir / 'memory'})")
    else:
        bad(f"missing {bm_cfg_path}")

    if bm_bin.is_file():
        env = dict(os.environ, BASIC_MEMORY_NO_PROMOS="1")
        st = subprocess.run([str(bm_bin), "status", "--project", "brain"], env=env, capture_output=True)
        ok("basic-memory status passed") if st.returncode == 0 else bad("basic-memory status failed")
        doc = subprocess.run([str(bm_bin), "doctor", "--skip-self-test", "--project", "brain"], env=env, capture_output=True)
        ok("basic-memory doctor passed") if doc.returncode == 0 else bad("basic-memory doctor failed")
        gr = subprocess.run([str(bm_bin), "grep", "--semantic", "工程原则与回答风格", "--project", "brain", "--json"], env=env, capture_output=True, text=True)
        if any(k in gr.stdout for k in ("preferences", "Global Memory Index", "User Preferences")):
            ok("semantic search retrieved expected memory note")
        else:
            bad(f"semantic search did not retrieve expected note ({gr.stdout[:180]})")

    print("== 3. SessionStart Hook")
    for harness in ("antigravity", "claude"):
        t0 = time.perf_counter()
        out = format_output(harness, build_brief({"cwd": str(data_dir), "workspacePaths": [str(data_dir)]}))
        ms = (time.perf_counter() - t0) * 1000
        try:
            parsed = json.loads(out)
            if "Global Memory Index" in json.dumps(parsed, ensure_ascii=False):
                ok(f"session-start hook ({harness}) valid JSON with L0 index ({ms:.1f} ms)")
            else:
                bad(f"session-start hook ({harness}) omitted L0 index")
        except Exception as exc:
            bad(f"session-start hook ({harness}) invalid JSON: {exc}")

    print("== 4. Multi-Agent MCP, Hooks, Rules & Skills")
    mcp_targets = [
        ("Antigravity", home / ".gemini/config/mcp_config.json", (home / ".gemini/config").is_dir()),
        ("Claude Code", home / ".claude.json", (home / ".claude").is_dir() or (home / ".claude.json").is_file()),
        ("Cursor", home / ".cursor/mcp.json", (home / ".cursor").is_dir()),
        ("OMP", home / ".omp/agent/mcp.json", (home / ".omp/agent").is_dir()),
    ]
    for label, path, present in mcp_targets:
        if not present:
            continue
        if not path.is_file():
            bad(f"{label} MCP config missing ({path})")
            continue
        d = paths.read_json_dict(path)
        bm = (d.get("mcpServers") or {}).get("basic-memory") or {}
        if bm.get("command") == str(bm_bin) and "toolTimeout" not in bm:
            ok(f"{label} MCP registered ({path})")
        else:
            bad(f"{label} MCP invalid in {path}: {bm}")

    if (home / ".gemini/config").is_dir():
        hp = home / ".gemini/config/hooks.json"
        if hp.is_file() and "agent-brain-session-start" in hp.read_text(encoding="utf-8"):
            ok("Antigravity SessionStart hook registered")
        else:
            bad("Antigravity SessionStart hook missing")
        gp = home / ".gemini/GEMINI.md"
        if gp.is_file() and "<!-- >>> agent-brain >>> -->" in gp.read_text(encoding="utf-8"):
            ok("Antigravity global rule block present")
        else:
            bad("Antigravity global rule block missing")

    if shutil.which("omp"):
        mb = subprocess.run(["omp", "config", "get", "memory.backend"], capture_output=True, text=True).stdout.strip().splitlines()[-1:] or [""]
        ae = subprocess.run(["omp", "config", "get", "autolearn.enabled"], capture_output=True, text=True).stdout.strip().splitlines()[-1:] or [""]
        if mb[0] == "off" and ae[0] == "false":
            ok("OMP built-in memory/autolearn disabled (memory.backend=off, autolearn.enabled=false)")
        else:
            warn(f"OMP settings: memory.backend={mb[0]}, autolearn.enabled={ae[0]}")

    builtin_count = 0
    for sdir in sorted(paths.builtin_skills_dir().iterdir()) if paths.builtin_skills_dir().is_dir() else []:
        if not sdir.is_dir() or not (sdir / "SKILL.md").is_file():
            continue
        builtin_count += 1
        txt = (sdir / "SKILL.md").read_text(encoding="utf-8")
        if not (txt.startswith("---\n") and "\nname:" in txt and "\ndescription:" in txt):
            bad(f"Invalid SKILL.md frontmatter: {sdir / 'SKILL.md'}")
        if not (home / ".agents/skills" / sdir.name).is_symlink():
            bad(f"Missing builtin skill symlink: {home / '.agents/skills' / sdir.name}")
    custom_count = 0
    user_skills_dir = data_dir / "skills"
    if user_skills_dir.is_dir():
        for sdir in sorted(user_skills_dir.iterdir()):
            if sdir.is_dir() and (sdir / "SKILL.md").is_file():
                custom_count += 1
                if not (home / ".agents/skills" / sdir.name).is_symlink():
                    bad(f"Missing custom skill symlink: {home / '.agents/skills' / sdir.name}")
    ok(f"Verified {builtin_count} builtin + {custom_count} custom skill(s) in {home / '.agents/skills'}")

    print("== 5. Pure Data Vault Hygiene")
    if (data_dir / ".git").is_dir() and shutil.which("git"):
        st = subprocess.run(["git", "-C", str(data_dir), "status", "--porcelain"], capture_output=True, text=True).stdout
        bad_lines = [ln for ln in st.splitlines() if any(ext in ln for ext in (".env", ".db", ".sqlite", ".tar.gz", ".key", ".pem"))]
        if bad_lines:
            bad(f"Sensitive or runtime files in {data_dir}: {bad_lines}")
        else:
            ok(f"Data vault git status clean of secrets/DBs ({data_dir})")
    else:
        ok(f"Data vault present at {data_dir}")

    tool_artifacts = [x for x in ("install.sh", "uninstall.sh", "verify.sh", "hooks", "scripts") if (data_dir / x).exists()]
    if tool_artifacts:
        warn(f"Legacy tool scripts still inside data vault {data_dir}: {', '.join(tool_artifacts)}")
    else:
        ok("Data vault contains pure memory/skills assets (zero tool scripts)")

    print()
    print("Result: ALL CHECKS PASSED" if fail == 0 else "Result: SOME CHECKS FAILED")
    return fail
