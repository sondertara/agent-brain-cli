---
name: memory-defrag
description: Periodic maintenance skill for Basic Memory (`<data_dir>/memory/`) to merge duplicate observations, prune stale or repo-derivable facts, keep `core/profile.md` tiny, and split oversized domain/project cards.
---

# Memory Defrag

## 1. Audit & Triage

1. Check `core/profile.md` (universal cross-task baseline/preferences, ~2000 chars budget), `domains/*.md` (~1800 chars), and `projects/*/pitfalls.md` (~2800 chars) sizes.
2. Run `agent-brain status` / `basic-memory status --project brain` to review note counts and flag repo-derivable summaries or stale contradictions.

## 2. Cleanup Operations

- **Deduplicate & update in place**: merge repeated or overlapping `[category]` observations within `domains/*.md`, `decisions.md`, and `pitfalls.md`; replace contradicted facts instead of keeping both.
- **Prune repo bloat**: delete or trim notes that merely mirror repository directory layouts or `AGENTS.md` architecture docs.
- **Ensure self-contained lines**: rewrite observations with vague pronouns so each bullet can stand alone in scoped hybrid recall.
- **Enforce Skill boundary**: if a memory note grew into a multi-step procedure, extract it via `skill-distill` and keep only a concise observation referencing the skill.

## 3. Verify Index

After edits, run `agent-brain doctor --fix --reindex` and test with `agent-brain recall --explain "<sample query>"` to confirm crisp retrieval.
