---
name: brain-protocol
description: Writeback and boundary routing protocol for Agent Brain (`~/agent-brain/memory/`) and Skills. Use ONLY when persisting user corrections, project decisions/pitfalls, superseding stale rules, or deciding between memory notes vs skills—do NOT load at the start of ordinary coding tasks.
---

# Brain Protocol (v2 — L0 / L1 / L2)

## 1. Storage Boundaries (Never Duplicate)

| Tier / What | Where | How it loads |
| :--- | :--- | :--- |
| **L0 Core environment & universal rules (<= ~2000 chars)** | `core/profile.md` | SessionStart hot cache (always) |
| **L0/L1 Domain preferences & tech stack habits** | `domains/<domain>.md` (`match_files:` for auto-attach) | SessionStart L0 (matched) + L1 index (unmatched) |
| **L0/L1 Project pitfalls & ADRs** | `projects/<slug>/{pitfalls,decisions}.md` | Isolated per workspace; `pitfalls.md` in L0, `decisions.md` via `read_file` / `memory_search` |
| **L1 Cross-project deep runbooks** | `playbooks/<slug>.md` | 1-line scent in SessionStart L1; full body via `read_file` / `memory_search` |
| **L2 Raw multi-agent session logs** | `~/.local/state/agent-brain/index.db` (derived FTS5) | On-demand closed-loop `session_search` + `session_read` |
| **Project-specific repeatable workflows** | `<repo>/.agents/skills/<name>/SKILL.md` | Auto-discovered inside that repo only |
| **User-authored cross-project workflows (keep <= 30 total)** | `<data_dir>/skills/<name>/SKILL.md` | Symlinked to agent skill dirs via `agent-brain doctor --fix` |

## 2. Retrieval Rules (Closed-Loop, Zero Ceremony)

1. `SessionStart` injects L0 + L1 once. Never run routine index lookups at task start.
2. When an L1 index entry or project note applies, call `read_file` directly on the Markdown path or `memory_search`.
3. When reconstructing past context, trade-offs, or errors not distilled into Markdown, call `session_search` then `session_read(session_id, from_turn, to_turn)`.

## 3. Low-Noise Writeback & Supersession

- **Never store secrets/PII** (enforced by `Memory Defense`) and **never duplicate repo-derivable docs** (`AGENTS.md`, directory trees).
- **New fact / pitfall / ADR**: call `memory_write` (attach `anchor: "path/to/file@<git-sha>"` for code-coupled pitfalls so Git staleness checks work).
- **Correction or changed decision**: call `memory_supersede(old_id, new_content, rationale)` so the old observation is marked `[superseded]` instead of conflicting with the new rule.
- **Reusable multi-step workflow**: invoke `skill-distill`.
- **Hygiene request ("整理记忆/复盘")**: invoke `memory-reflect` or `memory-defrag`.
