"""Two-stage fail-open Hooks: deterministic workspace baseline (SessionStart) + scoped recall (PreInvocation/UserPromptSubmit)."""

from __future__ import annotations

import json
import os
import re
import sys
import time
from pathlib import Path

from .config import load_config
from .core.env import RuntimeEnv, read_json_dict, write_json_atomic
from .project import resolve_project
from .recall import (
    format_recall_block,
    make_obs_id,
    match_domain_files,
    parse_frontmatter,
    recall_observations,
    strip_relations_section,
)

MAX_CORE_CHARS = 2000
MAX_DOMAIN_CHARS = 1800
MAX_PROJECT_PITFALLS_CHARS = 2800
_OBS_LINE_RE = re.compile(r"^\s*-\s*\[([^\]]+)\]\s*(.+?)\s*$")
_SESSION_TTL_SECONDS = 7 * 86400


def _read_stdin_payload() -> dict:
    if sys.stdin.isatty():
        return {}
    try:
        raw = sys.stdin.read().strip()
        if not raw:
            return {}
        data = json.loads(raw)
        return data if isinstance(data, dict) else {}
    except Exception:
        return {}


def _read_clean_body(path: Path, max_chars: int) -> tuple[str, bool]:
    """Read Markdown body (without frontmatter or Relations); returns `(text, was_truncated)`."""
    try:
        raw = path.read_text(encoding="utf-8")
    except OSError:
        return "", False
    _, body = parse_frontmatter(raw)
    clean = strip_relations_section(body)
    if not clean:
        return "", False
    if len(clean) <= max_chars:
        return clean, False
    cut = clean[:max_chars]
    nl = cut.rfind("\n")
    if nl >= max_chars // 2:
        cut = cut[:nl]
    return cut.rstrip() + "\n... (truncated; use `read_file` for full note)", True


def _collect_obs_ids(rel_path: str, rendered_body: str) -> list[str]:
    ids: list[str] = []
    for line in rendered_body.splitlines():
        m = _OBS_LINE_RE.match(line)
        if m:
            ids.append(make_obs_id(rel_path, m.group(1).strip(), m.group(2).strip()))
    return ids


def _session_state_path(payload: dict, env: RuntimeEnv) -> Path | None:
    artifact_dir = payload.get("artifactDirectoryPath")
    if isinstance(artifact_dir, str) and artifact_dir.strip():
        return env.expand_path(artifact_dir.strip()) / "scratch" / ".agent_brain_seen.json"
    conv_id = payload.get("conversationId") or payload.get("conversation_id") or payload.get("session_id")
    if isinstance(conv_id, str) and conv_id.strip():
        safe = re.sub(r"[^A-Za-z0-9_.-]+", "_", conv_id.strip())[:80]
        if safe:
            return env.sessions_dir / f"{safe}.json"
    return None


def _prune_old_sessions(sessions_dir: Path) -> None:
    if not sessions_dir.is_dir():
        return
    cutoff = time.time() - _SESSION_TTL_SECONDS
    try:
        for entry in sessions_dir.iterdir():
            if entry.suffix == ".json" and entry.is_file():
                try:
                    if entry.stat().st_mtime < cutoff:
                        entry.unlink()
                except OSError:
                    pass
    except OSError:
        pass


def _load_seen(path: Path | None) -> tuple[set[str], set[str]]:
    if path is None or not path.is_file():
        return set(), set()
    try:
        data = read_json_dict(path)
    except Exception:
        return set(), set()
    files = {str(x) for x in data.get("files", []) if str(x).strip()}
    obs_ids = {str(x) for x in data.get("obs_ids", []) if str(x).strip()}
    return files, obs_ids


def _save_seen(path: Path | None, files: set[str], obs_ids: set[str], *, env: RuntimeEnv) -> None:
    if path is None:
        return
    try:
        if path.parent == env.sessions_dir:
            _prune_old_sessions(env.sessions_dir)
        write_json_atomic(path, {"files": sorted(files), "obs_ids": sorted(obs_ids)})
    except OSError:
        pass


def _extract_starts(payload: dict, env: RuntimeEnv) -> tuple[Path | None, list[str] | None, list[Path]]:
    ws_raw = payload.get("workspacePaths") or payload.get("workspace_roots")
    ws_list = [str(x) for x in ws_raw if str(x).strip()] if isinstance(ws_raw, list) else None
    cwd_raw = payload.get("cwd") or (ws_list[0] if ws_list else None) or os.getcwd()
    cwd = env.expand_path(str(cwd_raw)) if cwd_raw else None
    starts: list[Path] = []
    if cwd is not None:
        starts.append(cwd)
    for ws in ws_list or []:
        p = env.expand_path(ws)
        if p not in starts:
            starts.append(p)
    return cwd, ws_list, starts


def build_session_start_brief(payload: dict, env: RuntimeEnv | None = None) -> str:
    """Stage 1: inject tiny core baseline, file-matched domains, and active project pitfalls only."""
    runtime = env or RuntimeEnv.from_system()
    cfg = load_config(env=runtime)
    data_dir = cfg.storage.resolved_data_dir(runtime)
    mem_dir = data_dir / "memory"

    cwd, ws_list, starts = _extract_starts(payload, runtime)
    sections: list[str] = []
    seen_files: set[str] = set()
    seen_obs_ids: set[str] = set()

    core_path = mem_dir / "core" / "profile.md"
    core_body, _ = _read_clean_body(core_path, MAX_CORE_CHARS)
    if core_body:
        sections.append(f"## Core Environment (`{core_path}`)\n{core_body}")
        seen_files.add("core/profile.md")

    for rel_path, domain_path in match_domain_files(data_dir, starts):
        d_body, truncated = _read_clean_body(domain_path, MAX_DOMAIN_CHARS)
        if not d_body:
            continue
        sections.append(f"## Domain Preferences (`{domain_path}`)\n{d_body}")
        seen_obs_ids.update(_collect_obs_ids(rel_path, d_body))
        if not truncated:
            seen_files.add(rel_path)

    proj_match = resolve_project(cwd, ws_list, mem_dir / "projects", env=runtime)
    if proj_match is not None:
        slug, proj_dir = proj_match
        pitfalls_path = proj_dir / "pitfalls.md"
        pit_body, truncated = _read_clean_body(pitfalls_path, MAX_PROJECT_PITFALLS_CHARS)
        proj_notes = sorted(p for p in proj_dir.glob("*.md"))
        note_list = ", ".join(f"`{p}`" for p in proj_notes)
        header = f"## Active Project: `{slug}`"
        if note_list:
            header += f"\nNotes (use `read_file` if needed): {note_list}"
        if pit_body:
            sections.append(f"{header}\n\n{pit_body}")
            seen_obs_ids.update(_collect_obs_ids(f"projects/{slug}/pitfalls.md", pit_body))
            if not truncated:
                seen_files.add(f"projects/{slug}/pitfalls.md")
        elif note_list:
            sections.append(header)

    if not sections:
        return ""

    state_path = _session_state_path(payload, runtime)
    _save_seen(state_path, seen_files, seen_obs_ids, env=runtime)

    body = "\n\n".join(sections)
    return (
        '<agent-brain-context mode="workspace-baseline">\n'
        f"{body}\n"
        "</agent-brain-context>\n"
        "Workspace baseline loaded. Additional domain preferences, playbooks, and cross-project pitfalls are recalled automatically per turn when relevant; focus on repo code and docs first."
    )


def build_prompt_recall_brief(payload: dict, env: RuntimeEnv | None = None) -> str:
    """Stage 2: incremental scoped observation recall before the first model call of a turn."""
    inv_num = payload.get("invocationNum")
    if inv_num is not None and inv_num != 0:
        return ""

    query = str(payload.get("lastUserInput") or payload.get("prompt") or "").strip()
    if not query:
        return ""

    runtime = env or RuntimeEnv.from_system()
    cfg = load_config(env=runtime)
    data_dir = cfg.storage.resolved_data_dir(runtime)
    cwd, ws_list, _ = _extract_starts(payload, runtime)

    state_path = _session_state_path(payload, runtime)
    seen_files, seen_obs_ids = _load_seen(state_path)

    result = recall_observations(
        query,
        cwd=cwd,
        workspace_paths=ws_list,
        exclude_files=seen_files,
        exclude_ids=seen_obs_ids,
        limit=3,
        env=runtime,
        cfg=cfg,
    )
    if not result.hits:
        return ""

    for hit in result.hits:
        seen_obs_ids.add(hit.obs_id)
    _save_seen(state_path, seen_files, seen_obs_ids, env=runtime)

    return format_recall_block(result, data_dir)


def format_output(harness: str, brief: str, *, event: str = "SessionStart") -> str:
    if harness == "plain":
        return brief
    if not brief:
        return "{}"
    if harness == "cursor":
        return json.dumps({"additional_context": brief}, ensure_ascii=False)
    if harness == "antigravity":
        return json.dumps({"injectSteps": [{"systemMessage": {"systemMessage": brief}}]}, ensure_ascii=False)
    if harness == "claude":
        return json.dumps(
            {
                "hookSpecificOutput": {
                    "hookEventName": event,
                    "additionalContext": brief,
                }
            },
            ensure_ascii=False,
        )
    return "{}"


def run_session_start(harness: str, env: RuntimeEnv | None = None) -> int:
    try:
        brief = build_session_start_brief(_read_stdin_payload(), env=env)
        out = format_output(harness, brief, event="SessionStart")
        if out:
            print(out)
    except Exception:
        if harness != "plain":
            print("{}")
    return 0


def run_prompt_submit(harness: str, env: RuntimeEnv | None = None) -> int:
    try:
        brief = build_prompt_recall_brief(_read_stdin_payload(), env=env)
        event = "PreInvocation" if harness == "antigravity" else "UserPromptSubmit"
        out = format_output(harness, brief, event=event)
        if out:
            print(out)
    except Exception:
        if harness != "plain":
            print("{}")
    return 0
