---
name: memory-defrag
description: Periodic maintenance skill for Basic Memory (`<data_dir>/memory/`) to merge duplicate observations, prune stale facts, split oversized L1 files into L2 notes, and keep L0 indexes lean.
---

# Memory Defrag

## 1. Audit & Triage

1. Inspect `global/index.md`, `global/*.md`, and active `projects/*/index.md` sizes and structure.
2. Run `basic-memory status` / `basic-memory orphans` (via MCP or CLI) to detect unlinked notes, duplicate titles, or oversized files.

## 2. Cleanup Operations

- **Deduplicate**: merge repeated or overlapping `[category]` observations within `preferences.md`, `decisions.md`, and `pitfalls.md`.
- **Resolve contradictions**: when newer decisions supersede older ones, mark or replace the stale observation rather than keeping conflicting rules active.
- **Split bloat**: move deep details out of L0/L1 files (> ~150 lines) into targeted L2 notes linked via `[[wikilink]]`.
- **Fix orphans**: ensure every valid project/playbook note is reachable from its L0 `index.md`.
- **Enforce Skill boundary**: if a memory note grew into a reusable procedure, extract it via `skill-distill` and replace the note body with a 1-line reference.

## 3. Verify Index

After edits, trigger `agent-brain doctor --fix --reindex` (or `basic-memory reindex --project brain`) if needed and confirm L0 indexes remain under ~300 tokens.
