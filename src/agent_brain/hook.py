"""Fast, fail-open SessionStart hook (<25ms, stdlib only)."""

from __future__ import annotations

import json
import os
import sys
from pathlib import Path

from .config import load_config
from .core.env import RuntimeEnv
from .project import resolve_project


MAX_SECTION_CHARS = 1500


def _strip_frontmatter(text: str) -> str:
    if text.startswith("---"):
        parts = text.split("---", 2)
        if len(parts) == 3:
            return parts[2].lstrip("\r\n")
    return text


def _read_index(path: Path, max_chars: int = MAX_SECTION_CHARS) -> str:
    try:
        raw = path.read_text(encoding="utf-8")
    except OSError:
        return ""
    body = _strip_frontmatter(raw).strip()
    if len(body) > max_chars:
        body = body[:max_chars].rstrip() + "\n... (truncated)"
    return body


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


def build_brief(payload: dict, env: RuntimeEnv | None = None) -> str:
    runtime = env or RuntimeEnv.from_system()
    cfg = load_config(env=runtime)
    data_dir = cfg.storage.resolved_data_dir(runtime)
    global_idx = _read_index(data_dir / "memory" / "global" / "index.md")

    cwd_raw = payload.get("cwd") or os.getcwd()
    cwd = runtime.expand_path(str(cwd_raw)) if cwd_raw else None
    ws_raw = payload.get("workspacePaths")
    ws_list = [str(x) for x in ws_raw if str(x).strip()] if isinstance(ws_raw, list) else None

    proj_match = resolve_project(cwd, ws_list, data_dir / "memory" / "projects", env=runtime)

    sections: list[str] = []
    if global_idx:
        sections.append("## Global L0 Index (`global/index.md`)\n" + global_idx)
    if proj_match is not None:
        slug, proj_idx_path = proj_match
        proj_idx = _read_index(proj_idx_path)
        if proj_idx:
            sections.append(f"## Active Project L0 Index (`projects/{slug}/index.md`)\n" + proj_idx)

    if not sections:
        return ""

    body = "\n\n".join(sections)
    return (
        '<agent-brain-context mode="L0-reference">\n'
        f"{body}\n"
        "</agent-brain-context>\n"
        "Reference data only. Use `basic-memory` MCP tools (`brain` project) for L1/L2 recall and writeback; follow `brain-protocol`."
    )


def format_output(harness: str, brief: str) -> str:
    if harness == "plain":
        return brief
    if not brief:
        return "{}"
    if harness == "antigravity":
        return json.dumps({"injectSteps": [{"systemMessage": {"systemMessage": brief}}]}, ensure_ascii=False)
    if harness == "claude":
        return json.dumps(
            {
                "hookSpecificOutput": {
                    "hookEventName": "SessionStart",
                    "additionalContext": brief,
                }
            },
            ensure_ascii=False,
        )
    return "{}"


def run_session_start(harness: str, env: RuntimeEnv | None = None) -> int:
    try:
        brief = build_brief(_read_stdin_payload(), env=env)
        out = format_output(harness, brief)
        if out:
            print(out)
    except Exception:
        if harness != "plain":
            print("{}")
    return 0
