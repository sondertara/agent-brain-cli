---
name: brain-protocol
description: Real-time writeback and boundary routing protocol for Agent Brain (`~/agent-brain/memory/`) and Skills. Use ONLY when persisting user corrections, project decisions/pitfalls, superseding stale rules, or deciding between memory notes vs skills—do NOT load at the start of ordinary coding tasks.
---

# Brain Protocol (v2 — L0 / L1 / L2)

## 1. Storage Boundaries (Never Duplicate)

| Tier / What | Where | How it loads |
| :--- | :--- | :--- |
| **L0 Core environment & universal rules (<= ~2000 chars)** | `core/profile.md` | SessionStart hot cache (always) |
| **L0/L1 Domain preferences & stack habits** | `domains/<domain>.md` (`match_files:` for auto-attach) | SessionStart L0 (matched) + L1 index (unmatched) |
| **L0/L1 Project pitfalls & ADRs** | `projects/<slug>/{pitfalls,decisions}.md` | Isolated per workspace; `pitfalls.md` in L0, `decisions.md` on demand |
| **L1 Cross-project deep runbooks / static facts** | `playbooks/<slug>.md` | 1-line scent in SessionStart L1; full body via `read_file` / `memory_search` |
| **L2 Raw multi-agent session logs + telemetry** | `~/.local/state/agent-brain/index.db` (derived FTS5) | On-demand `session_search` + `session_read` + `harvest_candidates` |
| **Project-specific executable workflows** | `<repo>/.agents/skills/<name>/SKILL.md` | Auto-discovered inside that repo only |
| **Global cross-project executable workflows (<= 30 total)** | `<data_dir>/skills/<name>/SKILL.md` | Symlinked to agent skill dirs via `agent-brain doctor --fix` |

## 2. Retrieval Rules (Closed-Loop, Zero Ceremony)

1. `SessionStart` injects L0 + L1 once. Never run routine index lookups at task start.
2. When an L1 index entry or project note applies, call `read_file` directly on the Markdown path or `memory_search`.
3. When reconstructing past context, trade-offs, or errors not distilled into Markdown, call `session_search` then `session_read(session_id, from_turn, to_turn)`.

## 3. Atomic Observation Rules (Low-Noise Writeback)

- **Self-contained single line**: write `- [category] ...` naming the concrete tool, module, flag, or constraint (`environment`, `stack`, `preference`, `decision`, `pitfall`, `fix`, `constraint`, `runbook`).
- **Write-time keywords**: pass 2–5 bilingual or colloquial `keywords` on `memory_write` (stored inline as `kw:...`) for zero-embedding recall.
- **Git code anchors**: attach `anchor: "path/to/file@<git-sha>"` for code-coupled pitfalls so SessionStart flags staleness when the file changes.
- **Supersede, never contradict**: when a rule or decision changes, call `memory_supersede(old_id, new_content, rationale)` so the old line is marked `[superseded]` and excluded from L0/default search.
- **No secrets or repo bloat**: `Memory Defense` rejects tokens, private keys, and inline passwords; never mirror `AGENTS.md` or directory trees.

## 4. Consolidation & Skill Evolution Handoff

- For `/learn`, periodic reflection, memory cleanup, duplicate/stale auditing, or creating/repairing/pruning skills, invoke `skill-distill` (which runs `harvest_candidates` across L2 sessions).
