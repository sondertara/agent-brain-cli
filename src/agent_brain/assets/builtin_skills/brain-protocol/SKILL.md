---
name: brain-protocol
description: Progressive L0->L1->L2 memory retrieval and writeback protocol via Basic Memory MCP (`brain` project), plus strict boundary routing between semantic memory, project-local `.agents/skills/`, and curated global skills. Use when starting a project task, when corrected by the user, or after solving a non-trivial workflow.
---

# Brain Protocol

## 1. Storage Boundaries (Never Duplicate)

| What | Where | How it loads |
| :--- | :--- | :--- |
| **User profile, preferences, project architecture, ADRs, pitfalls** | `basic-memory` (`brain` project: `global/*`, `projects/<slug>/*`) | L0 via SessionStart + semantic/hybrid MCP search on demand |
| **One-off / rare troubleshooting runbooks** | `basic-memory` (`playbooks/<slug>.md`) | Semantic search on demand (0 baseline prompt cost) |
| **Project-specific repeatable workflows** | `<repo>/.agents/skills/<name>/SKILL.md` | Auto-discovered inside that repo only |
| **User-authored cross-project workflows (keep <= 30 total)** | `<data_dir>/skills/<name>/SKILL.md` | Symlinked to `~/.agents/skills/` via `agent-brain doctor --fix` |

## 2. Progressive Retrieval (L0 -> L1 -> L2)

1. **L0 (Index first)**: Rely on the SessionStart L0 brief or read `global/index.md` / `projects/<slug>/index.md`. Never dump entire folders.
2. **L1 (Targeted note)**: Read only the relevant note (`global/preferences.md`, `projects/<slug>/pitfalls.md`, etc.) or run a narrow `search_notes` query.
3. **L2 (Graph / deep context)**: Follow `[[wikilink]]` relations or call `build_context` only when L1 lacks required details.

## 3. Low-Noise Writeback Triggers

- **User correction or explicit preference** -> Update `global/preferences.md` or `global/user-profile.md` (1–2 concise observation bullets; deduplicate/replace stale entries instead of appending blindly).
- **Project milestone, ADR, or hard-won pitfall** -> Update `projects/<slug>/decisions.md` or `pitfalls.md` (lazily create the project folder from `projects/_template` or run `agent-brain project init` if needed, and keep a 1-line pointer in `global/index.md`).
- **Reusable multi-step workflow** -> Invoke `skill-distill` to decide between `discard`, `improve`, `merge`, or `create` (project-local vs global).
- **Hygiene request** ("整理记忆/复盘") -> Invoke `memory-reflect` or `memory-defrag`.
