---
name: memory-defrag
description: Periodic maintenance skill for Agent Brain (`<data_dir>/memory/`) to merge duplicate observations, prune stale or repo-derivable facts, archive superseded entries, and keep L0/L1 crisp.
---

# Memory Defrag

## 1. Audit & Triage

1. Run `agent-brain status` and `agent-brain doctor` to inspect note counts, vault hygiene, and Git anchor staleness.
2. Check L0 budgets: `core/profile.md` (`<= 2000` chars), `domains/*.md` (`<= 1800` chars), `projects/*/pitfalls.md` (`<= 2800` chars).

## 2. Cleanup Operations

- **Deduplicate & supersede**: merge repeated observations; use `memory_supersede` to retire contradicted facts cleanly rather than keeping conflicting bullets active.
- **Verify stale anchors**: re-check any observation flagged `(⚠ modified since <sha>)` against current repo code; update or supersede it.
- **Prune repo bloat**: delete or trim notes that merely mirror repository layouts or `AGENTS.md`.
- **Keep frontmatter `title` & `tags` sharp**: SessionStart L1 index uses them directly as information scent.

## 3. Verify Index

After edits, run `agent-brain doctor --fix --reindex` and test with `agent-brain search --explain "<sample query>"` to confirm crisp retrieval.
