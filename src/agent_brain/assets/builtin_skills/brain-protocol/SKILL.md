---
name: brain-protocol
description: Writeback and boundary routing protocol for Basic Memory (`brain` project) and Skills. Use ONLY when persisting user corrections, project decisions/pitfalls, organizing memory, or deciding between memory notes vs skills—do NOT load at the start of ordinary coding tasks.
---

# Brain Protocol

## 1. Storage Boundaries (Never Duplicate)

| What | Where | How it loads |
| :--- | :--- | :--- |
| **Core machine & universal preferences (<= ~2000 chars)** | `core/profile.md` | SessionStart workspace baseline (always) |
| **Domain preferences & tech stack habits** | `domains/<domain>.md` (`match_files:` for workspace auto-attach) | SessionStart (when matched) + per-turn scoped hybrid recall |
| **Project-specific non-obvious pitfalls & ADRs** | `projects/<slug>/{pitfalls,decisions}.md` | Isolated per workspace; `pitfalls.md` at SessionStart, `decisions.md` via per-turn recall / `read_file` |
| **Cross-project deep runbooks** | `playbooks/<slug>.md` | Scoped hybrid recall / `bm_search` on demand (0 baseline cost) |
| **Project-specific repeatable workflows** | `<repo>/.agents/skills/<name>/SKILL.md` | Auto-discovered inside that repo only |
| **User-authored cross-project workflows (keep <= 30 total)** | `<data_dir>/skills/<name>/SKILL.md` | Symlinked to `~/.agents/skills/` via `agent-brain doctor --fix` |

## 2. Retrieval Rules (Zero Ceremony)

1. Rely on automatic Hook injection (`SessionStart` workspace baseline + `PreInvocation` / `UserPromptSubmit` scoped recall). Never run routine index lookups at task start.
2. When a recalled line points to `<data_dir>/memory/...` and full context is needed, call `read_file` directly on the Markdown path.
3. For deliberate cross-project exploration or link traversal, use `agent-brain recall "<query>"` or `basic-memory` MCP tools `bm_search` / `bm_context` (`project="brain"`).

## 3. Low-Noise Writeback Triggers

- **Do NOT store repo-derivable facts** (directory trees, existing module lists, `AGENTS.md` architecture).
- **User correction or explicit preference** -> Update `domains/<domain>.md` (or `core/profile.md` only if universal across all languages/tasks) using `bm_edit` / `edit_file` (replace stale observations instead of blindly appending).
- **Project ADR or hard-won pitfall** -> Update `projects/<slug>/{decisions,pitfalls}.md` (run `agent-brain project init` if the project folder does not exist yet).
- **Reusable multi-step workflow** -> Invoke `skill-distill` to route between project-local `.agents/skills/` and `<data_dir>/skills/`.
- **Hygiene request** ("整理记忆/复盘") -> Invoke `memory-reflect` or `memory-defrag`.
